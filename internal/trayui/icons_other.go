//go:build !windows

package trayui

func icons() (idle, recording []byte) { return idlePNG, recordingPNG }
