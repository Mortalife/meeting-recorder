package audio

import (
	"errors"
	"fmt"
	"math"
	"unsafe"

	"github.com/gen2brain/malgo"
)

// Source distinguishes the two things a meeting recorder listens to.
type Source int

const (
	// SourceMic is the local microphone: what you say.
	SourceMic Source = iota
	// SourceSystem is the computer's output loopback: what everyone else says.
	SourceSystem
)

// String names the source as it appears in transcripts and the tray menu.
func (s Source) String() string {
	if s == SourceMic {
		return "Microphone"
	}
	return "System audio"
}

// Device is a capture endpoint the user can choose.
type Device struct {
	Name      string
	IsDefault bool

	id    malgo.DeviceID
	hasID bool
}

// Engine owns the miniaudio context shared by every stream.
type Engine struct {
	ctx *malgo.AllocatedContext
}

// NewEngine initialises the platform audio backend.
func NewEngine() (*Engine, error) {
	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, fmt.Errorf("initialise audio backend: %w", err)
	}
	return &Engine{ctx: ctx}, nil
}

// Close releases the audio backend. Streams must be closed first.
func (e *Engine) Close() error {
	if e.ctx == nil {
		return nil
	}
	err := e.ctx.Uninit()
	e.ctx.Free()
	e.ctx = nil
	if err != nil {
		return fmt.Errorf("shut down audio backend: %w", err)
	}
	return nil
}

// Devices lists the endpoints usable for the given source.
func (e *Engine) Devices(src Source) ([]Device, error) {
	if src == SourceSystem {
		return e.systemDevices()
	}
	return e.micDevices()
}

func (e *Engine) devicesOfType(kind malgo.DeviceType, keep func(malgo.DeviceInfo) bool) ([]Device, error) {
	infos, err := e.ctx.Devices(kind)
	if err != nil {
		return nil, fmt.Errorf("enumerate audio devices: %w", err)
	}
	out := make([]Device, 0, len(infos))
	for _, info := range infos {
		if keep != nil && !keep(info) {
			continue
		}
		out = append(out, Device{
			Name:      info.Name(),
			IsDefault: info.IsDefault != 0,
			id:        info.ID,
			hasID:     true,
		})
	}
	return out, nil
}

// Stream is a running capture. Samples arrive as 16 kHz mono float32.
type Stream struct {
	device *malgo.Device
}

// Open starts capturing from dev (nil selects the system default) and calls
// sink with each buffer of samples.
//
// sink runs on the audio thread: it must not block, allocate heavily, or panic.
// The slice it receives is reused between callbacks and is only valid for the
// duration of the call, so a consumer that keeps the samples must copy them.
func (e *Engine) Open(src Source, dev *Device, sink func([]float32)) (*Stream, error) {
	if sink == nil {
		return nil, errors.New("audio: sink is required")
	}

	cfg := malgo.DefaultDeviceConfig(deviceTypeFor(src))
	cfg.SampleRate = SampleRate
	cfg.Capture.Format = malgo.FormatF32
	cfg.Capture.Channels = 1
	// Ask for ~40 ms periods: small enough that stop latency stays invisible,
	// large enough to keep callback overhead negligible.
	cfg.PeriodSizeInMilliseconds = 40
	cfg.Alsa.NoMMap = 1
	if dev != nil && dev.hasID {
		cfg.Capture.DeviceID = dev.id.Pointer()
	}

	s := &Stream{}
	// Reused across callbacks; the audio thread is the only writer.
	var scratch []float32
	onData := func(_, input []byte, frames uint32) {
		n := int(frames)
		if n == 0 || len(input) < n*4 {
			return
		}
		if cap(scratch) < n {
			scratch = make([]float32, n)
		}
		scratch = scratch[:n]
		bytesToFloat32(input[:n*4], scratch)
		sink(scratch)
	}

	device, err := malgo.InitDevice(e.ctx.Context, cfg, malgo.DeviceCallbacks{Data: onData})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", src, err)
	}
	if err := device.Start(); err != nil {
		device.Uninit()
		return nil, fmt.Errorf("start %s: %w", src, err)
	}
	s.device = device
	return s, nil
}

// Close stops the capture and releases the device.
func (s *Stream) Close() error {
	if s == nil || s.device == nil {
		return nil
	}
	dev := s.device
	s.device = nil
	// Stop can legitimately fail if the device already vanished (unplugged
	// headset); uninit still has to run.
	stopErr := dev.Stop()
	dev.Uninit()
	if stopErr != nil && !errors.Is(stopErr, malgo.ErrDeviceNotStarted) {
		return fmt.Errorf("stop capture: %w", stopErr)
	}
	return nil
}

// SampleRate is the rate every stream is resampled to by miniaudio.
const SampleRate = 16000

func bytesToFloat32(src []byte, dst []float32) {
	// The backend hands us native-endian float32; reinterpreting avoids a
	// per-sample decode on the realtime thread.
	if isLittleEndian {
		copy(dst, unsafe.Slice((*float32)(unsafe.Pointer(&src[0])), len(dst)))
		return
	}
	for i := range dst {
		off := i * 4
		bits := uint32(src[off+3]) | uint32(src[off+2])<<8 | uint32(src[off+1])<<16 | uint32(src[off])<<24
		dst[i] = math.Float32frombits(bits)
	}
}

var isLittleEndian = func() bool {
	x := uint16(1)
	return *(*byte)(unsafe.Pointer(&x)) == 1
}()
