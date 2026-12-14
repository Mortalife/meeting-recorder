// Package trayui presents the recorder as a system tray icon.
package trayui

import (
	"context"
	"fmt"
	"log"
	"time"

	"fyne.io/systray"

	"meeting-recorder/internal/app"
	"meeting-recorder/internal/audio"
	"meeting-recorder/internal/notify"
	"meeting-recorder/internal/paths"
	"meeting-recorder/internal/recorder"
	"meeting-recorder/internal/settings"
)

// deviceMenuLimit caps how many endpoints appear in a device submenu. systray
// menus are built once, and a machine with dozens of virtual sinks would make
// the menu unusable.
const deviceMenuLimit = 12

// Tray renders the app as a tray icon and menu.
type Tray struct {
	app *app.App

	status   *systray.MenuItem
	toggle   *systray.MenuItem
	lastLine *systray.MenuItem
	openDir  *systray.MenuItem
	meetings *systray.MenuItem
	settings *systray.MenuItem
	// lastMeeting reports how the most recent meeting's processing ended
	// and opens it. It is the notification's permanent twin: a notification
	// missed while away from the desk is gone, and this is not.
	lastMeeting *systray.MenuItem

	saveAudio *systray.MenuItem
	useMic    *systray.MenuItem
	useSystem *systray.MenuItem
	diarise   *systray.MenuItem

	micDevices    []deviceItem
	systemDevices []deviceItem

	idleIcon      []byte
	recordingIcon []byte

	lastResultDir string

	notifier *notify.Notifier
	// processed carries the end of post-meeting processing into the loop,
	// and open carries a click on a notification there: every menu change
	// happens on the loop's goroutine.
	processed chan app.Processed
	open      chan string

	// settingsDone reports that the settings window process has exited, which
	// is when its changes become visible to us. nil means no window is open,
	// which is also what stops a second one being launched.
	settingsDone chan error
	// meetingsDone is the same for the meetings window. It has its own
	// channel so the two can be open at once: a question about the last
	// meeting and a change of model are unrelated, and neither should block
	// the other.
	meetingsDone chan error
}

// deviceItem pairs a menu entry with the device it selects. An empty name
// means "system default".
type deviceItem struct {
	item *systray.MenuItem
	name string
}

// Run shows the tray icon and blocks until the user quits.
func Run(a *app.App) {
	t := &Tray{
		app:       a,
		notifier:  notify.New("Meeting Recorder", iconFile()),
		processed: make(chan app.Processed, 4),
		open:      make(chan string, 4),
	}
	t.idleIcon, t.recordingIcon = icons()
	systray.Run(t.onReady, func() {})
}

func (t *Tray) onReady() {
	systray.SetIcon(t.idleIcon)
	systray.SetTitle("")
	systray.SetTooltip("Meeting Recorder")

	t.status = systray.AddMenuItem("Starting…", "Current state")
	t.status.Disable()
	t.lastLine = systray.AddMenuItem("", "Most recent transcript line")
	t.lastLine.Disable()
	t.lastLine.Hide()

	systray.AddSeparator()
	t.toggle = systray.AddMenuItem("Start recording", "Begin capturing and transcribing")
	t.toggle.Disable() // enabled once the model is ready
	t.openDir = systray.AddMenuItem("Open recordings folder", "Show saved transcripts")
	t.meetings = systray.AddMenuItem("Meetings…", "Browse recorded meetings: summaries, transcripts and questions")
	t.lastMeeting = systray.AddMenuItem("", "Open the meeting that just finished")
	t.lastMeeting.Hide()
	t.settings = systray.AddMenuItem("Settings…", "Recording options and AI summaries")

	systray.AddSeparator()
	current := t.app.Settings()
	t.useMic = systray.AddMenuItemCheckbox("Record microphone", "Capture what you say", current.UseMic)
	t.useSystem = systray.AddMenuItemCheckbox("Record system audio", "Capture what everyone else says", current.UseSystem)
	t.saveAudio = systray.AddMenuItemCheckbox("Keep audio files", "Save a WAV alongside each transcript", current.SaveAudio)
	t.diarise = systray.AddMenuItemCheckbox("Identify speakers",
		"Label who said what in the call audio (downloads a second model)", current.Diarise)

	t.micDevices = t.buildDeviceMenu("Microphone device", audio.SourceMic, current.MicDevice)
	t.systemDevices = t.buildDeviceMenu("System audio device", audio.SourceSystem, current.SystemDevice)

	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit", "Stop recording and exit")

	// Callbacks arrive on background goroutines; the tray is only touched from
	// the loop below, via these handlers.
	t.app.OnStatus(t.render)
	t.app.OnLine(t.showLine)
	t.app.OnNotice(func(msg string) { log.Println("notice:", msg) })
	t.app.OnProcessed(func(p app.Processed) { t.processed <- p })

	go func() {
		if err := t.app.Prepare(context.Background()); err != nil {
			log.Println("prepare:", err)
		}
	}()

	go t.loop(quit)
}

// buildDeviceMenu adds a submenu listing the endpoints for one source.
func (t *Tray) buildDeviceMenu(title string, src audio.Source, selected string) []deviceItem {
	parent := systray.AddMenuItem(title, "Choose which endpoint to capture")

	defaultItem := parent.AddSubMenuItemCheckbox("System default", "Follow the OS default device", selected == "")
	items := []deviceItem{{item: defaultItem, name: ""}}

	devices, err := t.app.Devices(src)
	if err != nil {
		log.Printf("list %s devices: %v", src, err)
		return items
	}
	if len(devices) > deviceMenuLimit {
		devices = devices[:deviceMenuLimit]
	}
	for _, d := range devices {
		item := parent.AddSubMenuItemCheckbox(d.Name, d.Name, d.Name == selected)
		items = append(items, deviceItem{item: item, name: d.Name})
	}
	return items
}

// loop is the single owner of every menu interaction.
func (t *Tray) loop(quit *systray.MenuItem) {
	// A ticker keeps the elapsed time in the menu moving while recording.
	tick := time.NewTicker(time.Second)
	defer tick.Stop()

	micClicks := deviceChannels(t.micDevices)
	systemClicks := deviceChannels(t.systemDevices)

	for {
		select {
		case <-t.toggle.ClickedCh:
			t.onToggle()

		case <-t.openDir.ClickedCh:
			t.onOpenDir()

		case <-t.meetings.ClickedCh:
			t.onMeetings("")

		case <-t.lastMeeting.ClickedCh:
			t.onMeetings(t.lastResultDir)

		case dir := <-t.open:
			t.onMeetings(dir)

		case p := <-t.processed:
			t.onProcessed(p)

		case err := <-t.meetingsDone:
			t.onMeetingsClosed(err)

		case <-t.settings.ClickedCh:
			t.onSettings()

		case err := <-t.settingsDone:
			t.onSettingsClosed(err)

		case <-t.useMic.ClickedCh:
			t.toggleSetting(t.useMic, func(s *settings.Settings) { s.UseMic = !s.UseMic })

		case <-t.useSystem.ClickedCh:
			t.toggleSetting(t.useSystem, func(s *settings.Settings) { s.UseSystem = !s.UseSystem })

		case <-t.saveAudio.ClickedCh:
			t.toggleSetting(t.saveAudio, func(s *settings.Settings) { s.SaveAudio = !s.SaveAudio })

		case <-t.diarise.ClickedCh:
			t.onDiariseToggle()

		case idx := <-micClicks:
			t.selectDevice(t.micDevices, idx, func(s *settings.Settings, name string) { s.MicDevice = name })

		case idx := <-systemClicks:
			t.selectDevice(t.systemDevices, idx, func(s *settings.Settings, name string) { s.SystemDevice = name })

		case <-tick.C:
			if t.app.Recording() {
				t.render(t.app.Status())
			}

		case <-quit.ClickedCh:
			t.app.Close()
			systray.Quit()
			return
		}
	}
}

// deviceChannels multiplexes a submenu's click channels into one, carrying the
// index of whichever entry was clicked.
func deviceChannels(items []deviceItem) <-chan int {
	out := make(chan int)
	for i, d := range items {
		go func(idx int, ch <-chan struct{}) {
			for range ch {
				out <- idx
			}
		}(i, d.item.ClickedCh)
	}
	return out
}

func (t *Tray) onToggle() {
	if t.app.Recording() {
		res, err := t.app.Stop()
		if err != nil {
			log.Println("stop:", err)
		}
		if res.TranscriptPath != "" {
			t.lastResultDir = res.Dir
			log.Printf("saved %d lines to %s", res.Lines, res.TranscriptPath)
			label := "Last meeting: saved — open"
			if t.app.SummaryEnabled() {
				label = "Last meeting: summarising…"
			}
			t.lastMeeting.SetTitle(label)
			t.lastMeeting.Show()
		}
		// In the background: the transcript is already written, and the tray
		// must not freeze for however long the endpoint takes. It reports
		// back through processed, whatever the outcome -- including a
		// recording that failed to save, which the user must hear about.
		t.app.ProcessInBackground(res, err)
		return
	}

	if err := t.app.Start(defaultTitle()); err != nil {
		log.Println("start:", err)
		t.status.SetTitle("Could not start: " + err.Error())
	}
}

func (t *Tray) onOpenDir() {
	dir := t.lastResultDir
	if dir == "" {
		if s := t.app.Settings(); s.OutputDir != "" {
			dir = s.OutputDir
		}
	}
	if dir == "" {
		var err error
		if dir, err = paths.RecordingsDir(); err != nil {
			log.Println("open folder:", err)
			return
		}
	}
	if err := openInFileManager(dir); err != nil {
		log.Println("open folder:", err)
	}
}

// onSettings opens the settings window, unless one is already open -- in which
// case the two would race to write the same file, and the loser's edits would
// vanish without explanation.
func (t *Tray) onSettings() {
	if t.settingsDone != nil {
		return
	}
	cmd, err := launchWindow("-settings")
	if err != nil {
		log.Println("settings:", err)
		return
	}

	done := make(chan error, 1)
	t.settingsDone = done
	t.settings.Disable()
	go func() { done <- cmd.Wait() }()
}

// onMeetings opens the meetings window, on dir if one is given. Only one at a
// time, for the same reason as the settings window: two of them could ask the
// same question twice, or summarise the same meeting twice, and the second
// would overwrite the first. A request while one is open is dropped -- the
// open window refreshes itself, so the meeting is already in its list.
func (t *Tray) onMeetings(dir string) {
	if t.meetingsDone != nil {
		return
	}
	var extra []string
	if dir != "" {
		extra = []string{"-meeting", dir}
	}
	cmd, err := launchWindow("-meetings", extra...)
	if err != nil {
		log.Println("meetings:", err)
		return
	}

	done := make(chan error, 1)
	t.meetingsDone = done
	t.meetings.Disable()
	go func() { done <- cmd.Wait() }()
}

// onMeetingsClosed re-enables the menu entry. Nothing is reloaded: the
// meetings window writes only to meetings' own folders, never to the settings.
func (t *Tray) onMeetingsClosed(err error) {
	t.meetingsDone = nil
	t.meetings.Enable()
	if err != nil {
		log.Println("meetings window:", err)
	}
}

// onProcessed tells the user that a meeting is ready, or that it is not.
func (t *Tray) onProcessed(p app.Processed) {
	msg := describeProcessed(p)
	if p.Result.TranscriptPath != "" {
		// Only for the meeting the menu entry currently names: a slow
		// summary finishing after the next meeting stopped must not
		// relabel the newer one.
		if p.Result.Dir == t.lastResultDir {
			t.lastMeeting.SetTitle(msg.menu)
			t.lastMeeting.Show()
		}
		dir := p.Result.Dir
		msg.note.OnOpen = func() { t.open <- dir }
	}
	if p.SummaryErr != nil {
		log.Println("summary:", p.SummaryErr)
	} else if p.Summarised {
		log.Println("wrote summary to", p.Summary.Path)
	}

	if !t.app.Settings().Notify {
		return
	}
	// Off the loop: a desktop with no notification service can take seconds
	// to say so, and the menu must not freeze meanwhile.
	go func() {
		if err := t.notifier.Send(msg.note); err != nil {
			log.Println("notify:", err)
		}
	}()
}

// onSettingsClosed adopts whatever the window wrote and brings the menu back
// into line with it.
func (t *Tray) onSettingsClosed(err error) {
	t.settingsDone = nil
	t.settings.Enable()

	// A non-zero exit is worth logging but changes nothing: the window saves
	// before it closes, so anything it managed to write is still valid.
	if err != nil {
		log.Println("settings window:", err)
	}

	current := t.app.ReloadSettings()
	setChecked(t.useMic, current.UseMic)
	setChecked(t.useSystem, current.UseSystem)
	setChecked(t.saveAudio, current.SaveAudio)
	setChecked(t.diarise, current.Diarise)

	// Switching diarisation on in the window has to fetch the model, exactly
	// as ticking it in the menu does.
	if current.Diarise {
		go t.app.EnsureDiariser(context.Background())
	}
}

func setChecked(item *systray.MenuItem, want bool) {
	if want == item.Checked() {
		return
	}
	if want {
		item.Check()
	} else {
		item.Uncheck()
	}
}

func (t *Tray) toggleSetting(item *systray.MenuItem, mutate func(*settings.Settings)) {
	t.app.UpdateSettings(mutate)
	if item.Checked() {
		item.Uncheck()
	} else {
		item.Check()
	}
}

// onDiariseToggle flips speaker identification, kicking off the model download
// the first time it is switched on. The download runs in the background so the
// menu stays responsive and recording remains possible meanwhile.
func (t *Tray) onDiariseToggle() {
	t.toggleSetting(t.diarise, func(s *settings.Settings) { s.Diarise = !s.Diarise })
	if t.diarise.Checked() {
		go t.app.EnsureDiariser(context.Background())
	}
}

func (t *Tray) selectDevice(items []deviceItem, idx int, assign func(*settings.Settings, string)) {
	if idx < 0 || idx >= len(items) {
		return
	}
	t.app.UpdateSettings(func(s *settings.Settings) { assign(s, items[idx].name) })
	// Radio behaviour: the submenu is a single choice, so clear the others.
	for i, d := range items {
		if i == idx {
			d.item.Check()
		} else {
			d.item.Uncheck()
		}
	}
}

// render updates the icon and menu labels for a new status.
func (t *Tray) render(s app.Status) {
	switch s.State {
	case app.StatePreparing:
		systray.SetIcon(t.idleIcon)
		systray.SetTooltip("Meeting Recorder — " + s.Detail)
		t.status.SetTitle(s.Detail)
		t.toggle.Disable()

	case app.StateReady:
		systray.SetIcon(t.idleIcon)
		// Summarising leaves the app Ready -- a new meeting can start while the
		// last one is still being written up -- so it shows in the status line
		// rather than as a state of its own.
		label := "Ready"
		if s.Summarising {
			label = "Summarising the last meeting…"
		}
		systray.SetTooltip("Meeting Recorder — " + label)
		t.status.SetTitle(label)
		t.toggle.SetTitle("Start recording")
		t.toggle.Enable()

	case app.StateRecording:
		systray.SetIcon(t.recordingIcon)
		label := fmt.Sprintf("Recording — %s · %d lines", formatClock(s.Elapsed), s.Lines)
		if s.Summarising {
			label += " · summarising the last meeting"
		}
		systray.SetTooltip("Meeting Recorder — " + label)
		t.status.SetTitle(label)
		t.toggle.SetTitle("Stop recording")
		t.toggle.Enable()

	case app.StateFailed:
		systray.SetIcon(t.idleIcon)
		systray.SetTooltip("Meeting Recorder — unavailable")
		t.status.SetTitle("Unavailable: " + s.Detail)
		t.toggle.Disable()
	}
}

func (t *Tray) showLine(line recorder.Line) {
	text := line.Text
	if len(text) > 60 {
		text = text[:57] + "…"
	}
	t.lastLine.SetTitle(fmt.Sprintf("%s: %s", speakerLabel(line.Source), text))
	t.lastLine.Show()
}

func speakerLabel(src audio.Source) string {
	if src == audio.SourceMic {
		return "You"
	}
	return "Others"
}

func formatClock(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d / time.Hour)
	m := int(d % time.Hour / time.Minute)
	s := int(d % time.Minute / time.Second)
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func defaultTitle() string {
	return "Meeting"
}
