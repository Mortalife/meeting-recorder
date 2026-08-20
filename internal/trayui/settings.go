package trayui

import (
	"fmt"
	"os"
	"os/exec"
)

// launchSettingsWindow re-executes this binary in settings mode and returns
// once the window has been asked to open. The caller waits on the command.
//
// A child process rather than a window in this one: the tray and the settings
// window are built on toolkits that each expect to own the main thread, and a
// settings dialog is not worth restructuring the tray's event loop around.
func launchSettingsWindow() (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate this program: %w", err)
	}

	cmd := exec.Command(exe, "-settings")
	// The window reports its own problems in dialogs; anything it prints is
	// for whoever is watching the tray's log.
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("open settings window: %w", err)
	}
	return cmd, nil
}
