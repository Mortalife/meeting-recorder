//go:build windows

package audio

import "github.com/gen2brain/malgo"

// On Windows, WASAPI exposes loopback as a first-class device type; the
// endpoint to capture is named by its *playback* device id.
func deviceTypeFor(src Source) malgo.DeviceType {
	if src == SourceSystem {
		return malgo.Loopback
	}
	return malgo.Capture
}

func (e *Engine) systemDevices() ([]Device, error) {
	return e.devicesOfType(malgo.Playback, nil)
}

func (e *Engine) micDevices() ([]Device, error) {
	return e.devicesOfType(malgo.Capture, nil)
}
