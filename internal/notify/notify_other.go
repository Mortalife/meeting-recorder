//go:build !linux && !windows

package notify

import (
	"fmt"
	"os/exec"
	"strconv"
)

type platform struct{}

func (platform) init() {}

// send uses osascript where it exists (macOS); elsewhere it does nothing.
func (n *Notifier) send(msg Notification) error {
	path, err := exec.LookPath("osascript")
	if err != nil {
		return nil
	}
	script := fmt.Sprintf("display notification %s with title %s", strconv.Quote(msg.Body), strconv.Quote(msg.Title))
	cmd := exec.Command(path, "-e", script)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("send notification: %w", err)
	}
	go cmd.Wait()
	return nil
}
