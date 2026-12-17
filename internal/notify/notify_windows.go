package notify

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"git.sr.ht/~jackmordaunt/go-toast/v2/wintoast"
	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows/registry"
)

const (
	// appID is the AppUserModelID toasts are sent under. Windows drops toasts
	// from an ID it does not know, so register() describes it in the
	// registry -- the route Windows offers unpackaged apps, needing neither a
	// Start menu shortcut nor an installer.
	appID = "MeetingRecorder"

	// activatorCLSID names the COM class Windows calls when a toast is
	// clicked. It is ours alone; never reuse it for anything else.
	activatorCLSID = "{13FC81D8-82E8-4586-90EE-98F9DB41B7A6}"

	openPrefix = "open:"
)

// platform owns one OS thread for every WinRT call. COM state is per
// thread, and a goroutine wanders between threads; pinning the work to one
// thread that joined the multithreaded apartment keeps that state put, and
// lets click callbacks arrive without a message loop to pump them.
type platform struct {
	once  sync.Once
	err   error
	queue chan push

	mu      sync.Mutex
	nextID  uint64
	actions map[uint64]func()
}

type push struct {
	xml  string
	done chan error
}

func (p *platform) init() { p.actions = map[uint64]func(){} }

// start registers the app and the click handler on first use, so an app
// that never notifies never touches the registry.
func (n *Notifier) start() error {
	n.once.Do(func() {
		if n.err = register(n.appName, n.iconPath); n.err != nil {
			return
		}
		wintoast.GUID_ImplNotificationActivationCallback = ole.NewGUID(activatorCLSID)
		wintoast.SetActivationCallback(func(_, args string, _ []wintoast.UserData) {
			n.activate(args)
		})
		n.queue = make(chan push)
		go n.pushLoop()
	})
	return n.err
}

func (n *Notifier) pushLoop() {
	runtime.LockOSThread()
	for p := range n.queue {
		// No PowerShell fallback: if WinRT refuses, the caller hears why.
		p.done <- wintoast.Push(appID, p.xml)
	}
}

func (n *Notifier) send(msg Notification) error {
	if err := n.start(); err != nil {
		return err
	}

	// The click arguments carry an ID, never the action itself: Windows
	// hands them back as text, and may do so after this toast is long gone.
	launch := ""
	actions := ""
	if msg.OnOpen != nil {
		n.mu.Lock()
		n.nextID++
		id := n.nextID
		n.actions[id] = msg.OnOpen
		n.mu.Unlock()

		arg := xmlEscape(openPrefix + strconv.FormatUint(id, 10))
		launch = fmt.Sprintf(` launch="%s" activationType="foreground"`, arg)
		actions = fmt.Sprintf(`<actions><action content="Open" arguments="%s" activationType="foreground"/></actions>`, arg)
	}
	image := ""
	if n.iconPath != "" {
		image = fmt.Sprintf(`<image placement="appLogoOverride" src="%s"/>`, xmlEscape(fileURI(n.iconPath)))
	}
	xml := fmt.Sprintf(`<toast%s><visual><binding template="ToastGeneric"><text>%s</text><text>%s</text>%s</binding></visual>%s</toast>`,
		launch, xmlEscape(msg.Title), xmlEscape(msg.Body), image, actions)

	done := make(chan error, 1)
	n.queue <- push{xml: xml, done: done}
	if err := <-done; err != nil {
		return fmt.Errorf("send notification: %w", err)
	}
	return nil
}

// activate runs on a COM thread when the user clicks a toast or its button.
// A toast clicked after the app has restarted carries an ID this process
// never issued, and is ignored.
func (n *Notifier) activate(args string) {
	id, err := strconv.ParseUint(strings.TrimPrefix(args, openPrefix), 10, 64)
	if err != nil || !strings.HasPrefix(args, openPrefix) {
		return
	}
	n.mu.Lock()
	fn := n.actions[id]
	delete(n.actions, id)
	n.mu.Unlock()
	if fn != nil {
		go fn()
	}
}

// register describes the app to Windows under HKCU, which needs no admin
// rights. Every value is rewritten each run, so a moved icon or a renamed
// app is picked up rather than left stale.
func register(displayName, iconPath string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER,
		`Software\Classes\AppUserModelId\`+appID, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("register notifications: %w", err)
	}
	defer key.Close()

	values := map[string]string{
		"DisplayName": displayName,
		// CustomActivator is the COM class a click is delivered to.
		"CustomActivator": activatorCLSID,
	}
	if iconPath != "" {
		values["IconUri"] = iconPath
	}
	for name, value := range values {
		if err := key.SetStringValue(name, value); err != nil {
			return fmt.Errorf("register notifications: %s: %w", name, err)
		}
	}
	if iconPath == "" {
		key.DeleteValue("IconUri")
	}
	return nil
}

func fileURI(path string) string {
	return "file:///" + strings.ReplaceAll(path, `\`, "/")
}

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")

func xmlEscape(s string) string { return xmlEscaper.Replace(s) }
