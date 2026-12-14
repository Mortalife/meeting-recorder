package trayui

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// launchWindow re-executes this binary in one of its window modes and returns
// once the window has been asked to open. The caller waits on the command.
//
// A child process rather than a window in this one: the tray and the Fyne
// windows are built on toolkits that each expect to own the main thread, and
// neither dialog is worth restructuring the tray's event loop around.
func launchWindow(mode string, extra ...string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate this program: %w", err)
	}

	cmd := exec.Command(exe, append([]string{mode}, extra...)...)
	// The window reports its own problems in dialogs; anything it prints is
	// for whoever is watching the tray's log.
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("open %s window: %w", strings.TrimPrefix(mode, "-"), err)
	}
	return cmd, nil
}
