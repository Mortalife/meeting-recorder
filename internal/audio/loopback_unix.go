//go:build !windows

package audio

import (
	"strings"

	"github.com/gen2brain/malgo"
)

// PulseAudio and PipeWire have no loopback device type. Instead each output
// sink has a paired ".monitor" capture source carrying what it plays, so
// system audio is captured as an ordinary recording device.
func deviceTypeFor(Source) malgo.DeviceType { return malgo.Capture }

func (e *Engine) systemDevices() ([]Device, error) {
	return e.devicesOfType(malgo.Capture, func(info malgo.DeviceInfo) bool {
		return isMonitorDevice(info.Name())
	})
}

// Monitors are hidden from the microphone list so the two sources cannot be
// pointed at the same stream by accident.
func (e *Engine) micDevices() ([]Device, error) {
	return e.devicesOfType(malgo.Capture, func(info malgo.DeviceInfo) bool {
		return !isMonitorDevice(info.Name())
	})
}

func isMonitorDevice(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, ".monitor") || strings.Contains(lower, "monitor of")
}
