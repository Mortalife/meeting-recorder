package notify

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	busName   = "org.freedesktop.Notifications"
	busPath   = "/org/freedesktop/Notifications"
	busIface  = "org.freedesktop.Notifications"
	openKey   = "default"
	openLabel = "Open"

	// callTimeout bounds one Notify call. With no notification daemon
	// running, the bus tries to start one and waits two minutes for it by
	// default; a notification that late is worthless.
	callTimeout = 10 * time.Second
)

// platform holds a private session bus connection. Private, not the shared
// one: systray uses the shared connection for the tray icon, and signal
// subscriptions on it would be delivered to both of us.
type platform struct {
	once sync.Once
	conn *dbus.Conn
	err  error

	mu      sync.Mutex
	actions map[uint32]func()
}

func (p *platform) init() { p.actions = map[uint32]func(){} }

// connect opens the bus on first use, so an app that never notifies never
// connects, and a desktop with no notification daemon costs one failed dial.
func (p *platform) connect() (*dbus.Conn, error) {
	p.once.Do(func() {
		conn, err := dbus.ConnectSessionBus()
		if err != nil {
			p.err = fmt.Errorf("connect to session bus: %w", err)
			return
		}
		if err := conn.AddMatchSignal(
			dbus.WithMatchInterface(busIface),
			dbus.WithMatchObjectPath(busPath),
		); err != nil {
			conn.Close()
			p.err = fmt.Errorf("watch notifications: %w", err)
			return
		}
		signals := make(chan *dbus.Signal, 16)
		conn.Signal(signals)
		go p.watch(signals)
		p.conn = conn
	})
	return p.conn, p.err
}

// watch dispatches clicks on notifications this process sent.
func (p *platform) watch(signals <-chan *dbus.Signal) {
	for sig := range signals {
		if len(sig.Body) < 1 {
			continue
		}
		id, ok := sig.Body[0].(uint32)
		if !ok {
			continue
		}
		p.mu.Lock()
		fn := p.actions[id]
		delete(p.actions, id)
		p.mu.Unlock()

		// NotificationClosed only forgets the action; ActionInvoked runs it.
		if sig.Name == busIface+".ActionInvoked" && fn != nil {
			go fn()
		}
	}
}

func (n *Notifier) send(msg Notification) error {
	conn, err := n.connect()
	if err != nil {
		return err
	}

	var actions []string
	if msg.OnOpen != nil {
		// "default" is what most daemons fire for a click on the body itself,
		// so the action works whether or not a button is drawn.
		actions = []string{openKey, openLabel}
	}
	hints := map[string]dbus.Variant{}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	call := conn.Object(busName, busPath).CallWithContext(ctx, busIface+".Notify", 0,
		n.appName, uint32(0), n.iconPath, msg.Title, msg.Body, actions, hints, int32(-1))
	if call.Err != nil {
		return fmt.Errorf("send notification: %w", call.Err)
	}

	var id uint32
	if err := call.Store(&id); err != nil {
		return fmt.Errorf("send notification: %w", err)
	}
	if msg.OnOpen != nil {
		n.mu.Lock()
		n.actions[id] = msg.OnOpen
		n.mu.Unlock()
	}
	return nil
}
