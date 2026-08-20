package trayui

import (
	"fmt"
	"os/exec"
	"runtime"
)

// openInFileManager reveals a path in the desktop's file browser.
func openInFileManager(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	// Detach: explorer.exe in particular returns a non-zero exit code even on
	// success, and we do not want a zombie either way.
	go cmd.Wait()
	return nil
}
