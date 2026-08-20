package audio

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"os"
)

// WAVWriter streams samples to disk so a multi-hour meeting never has to be
// held in memory. The RIFF sizes are patched in on Close.
type WAVWriter struct {
	file    *os.File
	buf     *bufio.Writer
	samples int
	rate    int
	scratch []byte
}

// CreateWAV opens path for streaming 16-bit mono PCM.
func CreateWAV(path string, sampleRate int) (*WAVWriter, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("create wav: %w", err)
	}
	w := &WAVWriter{
		file:    f,
		buf:     bufio.NewWriterSize(f, 64*1024),
		rate:    sampleRate,
		scratch: make([]byte, 0, 8192),
	}
	// Reserve the header; the real sizes are only known at Close.
	if err := writeWAVHeader(w.buf, 0, sampleRate); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return w, nil
}

// Write appends samples. The caller may reuse the slice afterwards.
func (w *WAVWriter) Write(samples []float32) error {
	if w == nil || w.file == nil {
		return nil
	}
	w.scratch = w.scratch[:0]
	for _, s := range samples {
		w.scratch = binary.LittleEndian.AppendUint16(w.scratch, uint16(clampToInt16(s)))
	}
	if _, err := w.buf.Write(w.scratch); err != nil {
		return fmt.Errorf("write wav samples: %w", err)
	}
	w.samples += len(samples)
	return nil
}

// Close flushes the audio and patches the RIFF and data chunk sizes.
func (w *WAVWriter) Close() error {
	if w == nil || w.file == nil {
		return nil
	}
	f := w.file
	w.file = nil

	if err := w.buf.Flush(); err != nil {
		f.Close()
		return fmt.Errorf("flush wav: %w", err)
	}

	dataBytes := uint32(w.samples * bitsPerSample / 8)
	var sizes [4]byte
	binary.LittleEndian.PutUint32(sizes[:], 36+dataBytes)
	if _, err := f.WriteAt(sizes[:], 4); err != nil {
		f.Close()
		return fmt.Errorf("patch wav riff size: %w", err)
	}
	binary.LittleEndian.PutUint32(sizes[:], dataBytes)
	if _, err := f.WriteAt(sizes[:], 40); err != nil {
		f.Close()
		return fmt.Errorf("patch wav data size: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close wav: %w", err)
	}
	return nil
}
