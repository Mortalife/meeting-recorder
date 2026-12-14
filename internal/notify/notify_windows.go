package notify

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
)

// powershellAppID is the AppUserModelID PowerShell registers for itself. A
// toast from an unregistered ID is silently dropped by Windows 10 and later,
// and registering our own would need a Start menu shortcut this
// single-executable app does not install.
const powershellAppID = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`

// createNoWindow stops the console host flashing up for the script.
const createNoWindow = 0x08000000

type platform struct{}

func (platform) init() {}

func (n *Notifier) send(msg Notification) error {
	// OnOpen is not offered: a toast's click can only activate a registered
	// app or protocol, neither of which exists. The message tells the user
	// where to look instead.
	image := ""
	if n.iconPath != "" {
		image = fmt.Sprintf(`<image placement="appLogoOverride" src="%s"/>`, xmlEscape("file:///"+strings.ReplaceAll(n.iconPath, `\`, "/")))
	}
	toast := fmt.Sprintf(`<toast><visual><binding template="ToastGeneric"><text>%s</text><text>%s</text>%s</binding></visual></toast>`,
		xmlEscape(msg.Title), xmlEscape(msg.Body), image)

	script := strings.Join([]string{
		`[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null`,
		`[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] > $null`,
		`$xml = New-Object Windows.Data.Xml.Dom.XmlDocument`,
		`$xml.LoadXml(` + psQuote(toast) + `)`,
		`$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)`,
		`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier(` + psQuote(powershellAppID) + `).Show($toast)`,
	}, "\n")

	// -EncodedCommand rather than -Command: the script carries a meeting's
	// headline, and base64 is the one form no character in it can escape.
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive",
		"-WindowStyle", "Hidden", "-EncodedCommand", encode(script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("send notification: %w", err)
	}
	go cmd.Wait()
	return nil
}

// encode is PowerShell's -EncodedCommand format: base64 of UTF-16LE.
func encode(script string) string {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[i*2:], u)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// psQuote makes a PowerShell single-quoted string, in which only the quote
// itself is special.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")

func xmlEscape(s string) string { return xmlEscaper.Replace(s) }
