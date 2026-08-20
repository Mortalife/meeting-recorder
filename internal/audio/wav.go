// Package audio handles capture, resampling and on-disk WAV storage.
package audio

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// WAV files are written as 16-bit PCM: half the size of float32 and readable
// by every tool a user might open a meeting recording with.
const (
	wavHeaderSize = 44
	bitsPerSample = 16
)

// WriteWAV creates a 16-bit mono PCM WAV file from float32 samples in [-1, 1].
func WriteWAV(path string, samples []float32, sampleRate int) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create wav: %w", err)
	}
	defer f.Close()

	w := bufio.NewWriter(f)
	if err := writeWAVHeader(w, len(samples), sampleRate); err != nil {
		return err
	}
	buf := make([]byte, 2)
	for _, s := range samples {
		binary.LittleEndian.PutUint16(buf, uint16(clampToInt16(s)))
		if _, err := w.Write(buf); err != nil {
			return fmt.Errorf("write wav samples: %w", err)
		}
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("flush wav: %w", err)
	}
	return f.Close()
}

func writeWAVHeader(w io.Writer, sampleCount, sampleRate int) error {
	dataBytes := sampleCount * bitsPerSample / 8
	byteRate := sampleRate * bitsPerSample / 8

	var h [wavHeaderSize]byte
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+dataBytes))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16) // fmt chunk size
	binary.LittleEndian.PutUint16(h[20:], 1)  // PCM
	binary.LittleEndian.PutUint16(h[22:], 1)  // mono
	binary.LittleEndian.PutUint32(h[24:], uint32(sampleRate))
	binary.LittleEndian.PutUint32(h[28:], uint32(byteRate))
	binary.LittleEndian.PutUint16(h[32:], bitsPerSample/8) // block align
	binary.LittleEndian.PutUint16(h[34:], bitsPerSample)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(dataBytes))

	if _, err := w.Write(h[:]); err != nil {
		return fmt.Errorf("write wav header: %w", err)
	}
	return nil
}

func clampToInt16(s float32) int16 {
	v := int32(s * 32767)
	switch {
	case v > 32767:
		return 32767
	case v < -32768:
		return -32768
	}
	return int16(v)
}

// ReadWAV loads a PCM WAV file and returns mono float32 samples together with
// its sample rate. Multi-channel files are downmixed by averaging.
func ReadWAV(path string) ([]float32, int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("read wav: %w", err)
	}
	if len(raw) < 12 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, 0, errors.New("not a RIFF/WAVE file")
	}

	var (
		channels, bits int
		sampleRate     int
		data           []byte
		haveFmt        bool
		isFloat        bool
	)
	// Walk the chunk list rather than assuming a canonical 44-byte header;
	// recorders routinely insert LIST/fact chunks before the data.
	for pos := 12; pos+8 <= len(raw); {
		id := string(raw[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		body := pos + 8
		if size < 0 || body+size > len(raw) {
			size = len(raw) - body
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return nil, 0, errors.New("truncated fmt chunk")
			}
			format := binary.LittleEndian.Uint16(raw[body:])
			channels = int(binary.LittleEndian.Uint16(raw[body+2:]))
			sampleRate = int(binary.LittleEndian.Uint32(raw[body+4:]))
			bits = int(binary.LittleEndian.Uint16(raw[body+14:]))
			if format != 1 && format != 0xFFFE && format != 3 {
				return nil, 0, fmt.Errorf("unsupported wav format %d", format)
			}
			isFloat = format == 3
			if isFloat && bits != 32 {
				return nil, 0, fmt.Errorf("unsupported float wav width %d", bits)
			}
			haveFmt = true
		case "data":
			data = raw[body : body+size]
		}
		pos = body + size
		if size%2 == 1 {
			pos++ // chunks are word-aligned
		}
	}
	if !haveFmt || data == nil {
		return nil, 0, errors.New("wav is missing fmt or data chunk")
	}
	if channels < 1 {
		return nil, 0, errors.New("wav declares zero channels")
	}

	frames, err := decodeSamples(data, bits, channels, isFloat)
	if err != nil {
		return nil, 0, err
	}
	return frames, sampleRate, nil
}

func decodeSamples(data []byte, bits, channels int, isFloat bool) ([]float32, error) {
	width := bits / 8
	if width == 0 {
		return nil, fmt.Errorf("unsupported wav bit depth %d", bits)
	}
	frameCount := len(data) / (width * channels)
	out := make([]float32, frameCount)

	for i := range frameCount {
		var sum float32
		for c := range channels {
			off := (i*channels + c) * width
			switch bits {
			case 16:
				sum += float32(int16(binary.LittleEndian.Uint16(data[off:]))) / 32768
			case 32:
				if isFloat {
					sum += math.Float32frombits(binary.LittleEndian.Uint32(data[off:]))
					continue
				}
				sum += float32(int32(binary.LittleEndian.Uint32(data[off:]))) / 2147483648
			case 8:
				sum += (float32(data[off]) - 128) / 128
			default:
				return nil, fmt.Errorf("unsupported wav bit depth %d", bits)
			}
		}
		out[i] = sum / float32(channels)
	}
	return out, nil
}
