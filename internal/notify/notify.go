// Package notify shows desktop notifications from the tray process.
//
// The tray is built on systray, not Fyne, so it cannot borrow Fyne's
// notifications; and the one notification worth sending -- "your meeting is
// ready", or "it is not" -- is worth a click that opens the meeting, which
// Fyne's do not offer. Each platform gets its native route:
// org.freedesktop.Notifications over D-Bus on Linux, WinRT toasts under the
// app's own registered ID on Windows, osascript on macOS.
package notify

// Notification is one message to the user.
type Notification struct {
	Title string
	Body  string
	// OnOpen, if set, is offered as an "Open" action where the desktop
	// supports actions. It is called from a background goroutine.
	OnOpen func()
}

// Notifier sends notifications. The zero value is not usable; call New.
type Notifier struct {
	appName  string
	iconPath string
	platform
}

// New prepares a notifier. iconPath is a PNG on disk for the desktop to show
// beside the message; it may be empty.
func New(appName, iconPath string) *Notifier {
	n := &Notifier{appName: appName, iconPath: iconPath}
	n.platform.init()
	return n
}

// Send shows a notification. It can block for a few seconds when the desktop
// is slow to answer -- or has no notification service at all -- so a caller
// with an event loop to keep moving should call it from a goroutine.
func (n *Notifier) Send(msg Notification) error {
	if n == nil {
		return nil
	}
	return n.send(msg)
}
