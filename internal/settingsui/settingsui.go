// Package settingsui presents the settings file as a native window.
//
// It runs as its own process, launched by the tray. Fyne and systray each want
// to own the main thread and its event loop, and on Windows they want
// different ones; keeping the window in a short-lived child sidesteps that
// entirely, and means the OpenGL context only exists while the window is open.
// The two processes communicate through the settings file itself: this one
// writes it, the tray re-reads it when this one exits.
package settingsui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	fyneapp "fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/appicon"
	"meeting-recorder/internal/llm"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/uitheme"
)

// testTimeout is much shorter than a real summarisation: the test button is
// answering "can I reach this server with this key", and a user watching a
// button spin will not wait five minutes to hear that they cannot.
const testTimeout = 45 * time.Second

// testTranscript is the throwaway meeting sent by the test button. It is
// deliberately trivial -- the point is to exercise the endpoint, not to spend
// the user's tokens.
const testTranscript = "You [00:00]\nThis is a connection test. Reply with the single word: working."

// Run opens the settings window and blocks until it is closed. Problems the
// user can do something about -- a settings file that will not save -- are
// shown in the window itself, which is why nothing is returned here.
func Run(configDir string) {
	path := settings.Path(configDir)
	current := settings.Load(path)

	a := fyneapp.New()
	// Before any window is built: swapping the theme afterwards makes the
	// window visibly reflow.
	uitheme.Apply(a)
	// Set on the app as well as the window: the app icon is what the desktop
	// uses for the taskbar entry and the window switcher, and without it Fyne
	// falls back to its own logo.
	icon := appicon.Resource()
	a.SetIcon(icon)

	w := a.NewWindow("Meeting Recorder Settings")
	w.SetIcon(icon)

	form := newForm(w, current)

	save := widget.NewButton("Save", func() {
		updated := form.apply(current)
		if err := settings.Save(path, updated); err != nil {
			// Kept open on failure: closing would look like it saved.
			dialog.ShowError(err, w)
			return
		}
		w.Close()
	})
	save.Importance = widget.HighImportance
	cancel := widget.NewButton("Cancel", func() { w.Close() })

	buttons := container.NewHBox(layout.NewSpacer(), cancel, save)
	w.SetContent(container.NewBorder(
		header(icon),
		container.NewVBox(widget.NewSeparator(), buttons),
		nil, nil,
		form.tabs,
	))
	w.Resize(fyne.NewSize(680, 620))
	w.CenterOnScreen()
	w.ShowAndRun()
}

// headerIconSize is the icon's on-screen edge in device-independent pixels.
// The embedded PNG is far larger so it stays sharp on a HiDPI display.
const headerIconSize = 44

// header is the title strip: the application's own icon beside its name, so
// the window is recognisable as part of the recorder rather than an anonymous
// dialog.
func header(icon fyne.Resource) fyne.CanvasObject {
	img := canvas.NewImageFromResource(icon)
	img.FillMode = canvas.ImageFillContain
	img.SetMinSize(fyne.NewSize(headerIconSize, headerIconSize))

	title := widget.NewLabelWithStyle("Meeting Recorder", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	subtitle := widget.NewLabel("Settings")
	subtitle.Importance = widget.LowImportance

	// The labels are stacked in a VBox and the icon vertically centred beside
	// it, so the two lines sit against the middle of the glyph.
	text := container.NewVBox(layout.NewSpacer(), title, subtitle, layout.NewSpacer())
	return container.NewVBox(
		container.NewBorder(nil, nil, img, nil, text),
		widget.NewSeparator(),
	)
}

// form holds every widget so apply can read them back in one place.
type form struct {
	tabs *container.AppTabs

	useMic    *widget.Check
	useSystem *widget.Check
	saveAudio *widget.Check
	diarise   *widget.Check
	notify    *widget.Check
	outputDir *widget.Entry

	baseURL *widget.Entry
	model   *widget.Entry
	apiKey  *widget.Entry
	timeout *widget.Entry

	enabled *widget.Check
	prompt  *widget.Entry

	askPrompt *widget.Entry
}

func newForm(w fyne.Window, s settings.Settings) *form {
	f := &form{}
	f.tabs = container.NewAppTabs(
		container.NewTabItem("Recording", f.recordingTab(s)),
		container.NewTabItem("AI", f.aiTab(w, s)),
	)
	return f
}

func (f *form) recordingTab(s settings.Settings) fyne.CanvasObject {
	f.useMic = widget.NewCheck("Record microphone", nil)
	f.useMic.SetChecked(s.UseMic)
	f.useSystem = widget.NewCheck("Record system audio", nil)
	f.useSystem.SetChecked(s.UseSystem)
	f.saveAudio = widget.NewCheck("Keep a WAV file alongside each transcript", nil)
	f.saveAudio.SetChecked(s.SaveAudio)
	f.diarise = widget.NewCheck("Identify speakers in the call audio", nil)
	f.diarise.SetChecked(s.Diarise)
	f.notify = widget.NewCheck("Notify me when a meeting has been saved and summarised", nil)
	f.notify.SetChecked(s.Notify)

	f.outputDir = widget.NewEntry()
	f.outputDir.SetPlaceHolder("~/Meetings")
	f.outputDir.SetText(s.OutputDir)

	// Devices are chosen from the tray menu, not here: listing them means
	// opening the audio backend, and this process must never contend with the
	// recorder for a capture device mid-meeting.
	return container.NewVScroll(container.NewVBox(
		hint("Which audio to capture. Choose the specific input and output devices from the tray menu."),
		f.useMic, f.useSystem, f.saveAudio, f.diarise,
		widget.NewSeparator(),
		widget.NewForm(widget.NewFormItem("Save recordings to", f.outputDir)),
		hint("Leave empty to use ~/Meetings."),
		widget.NewSeparator(),
		f.notify,
		hint("A desktop notification when processing finishes, or fails -- including a summary that could not be written."),
	))
}

// aiTab configures the one endpoint and the two things asked of it. They share
// a tab because they share a server, a key and a model: splitting them would
// mean asking the user to configure the same thing twice.
func (f *form) aiTab(w fyne.Window, s settings.Settings) fyne.CanvasObject {
	endpoint, sum, ask := s.LLM, s.Summary, s.Ask

	f.baseURL = widget.NewEntry()
	f.baseURL.SetPlaceHolder(settings.DefaultBaseURL)
	f.baseURL.SetText(endpoint.BaseURL)

	f.model = widget.NewEntry()
	f.model.SetPlaceHolder(settings.DefaultModel)
	f.model.SetText(endpoint.Model)

	f.apiKey = widget.NewPasswordEntry()
	f.apiKey.SetPlaceHolder("leave empty for a local server that needs no key")
	f.apiKey.SetText(endpoint.APIKey)

	f.timeout = widget.NewEntry()
	f.timeout.SetPlaceHolder(strconv.Itoa(settings.DefaultTimeout))
	if endpoint.TimeoutSeconds > 0 {
		f.timeout.SetText(strconv.Itoa(endpoint.TimeoutSeconds))
	}

	f.enabled = widget.NewCheck("Summarise each meeting when it ends", nil)
	f.enabled.SetChecked(sum.Enabled)

	f.prompt = widget.NewMultiLineEntry()
	f.prompt.Wrapping = fyne.TextWrapWord
	f.prompt.SetPlaceHolder(settings.DefaultPrompt)
	f.prompt.SetText(sum.Prompt)
	resetPrompt := widget.NewButton("Restore default prompt", func() {
		f.prompt.SetText(settings.DefaultPrompt)
	})

	f.askPrompt = widget.NewMultiLineEntry()
	f.askPrompt.Wrapping = fyne.TextWrapWord
	f.askPrompt.SetPlaceHolder(settings.DefaultAskPrompt)
	f.askPrompt.SetText(ask.Prompt)
	resetAskPrompt := widget.NewButton("Restore default prompt", func() {
		f.askPrompt.SetText(settings.DefaultAskPrompt)
	})

	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	test := widget.NewButton("Test connection", nil)
	test.OnTapped = func() { f.runTest(w, test, status) }

	fields := widget.NewForm(
		widget.NewFormItem("Endpoint", f.baseURL),
		widget.NewFormItem("Model", f.model),
		widget.NewFormItem("API key", f.apiKey),
		widget.NewFormItem("Timeout (seconds)", f.timeout),
	)

	return container.NewVScroll(container.NewVBox(
		hint("Summaries and questions are the only things this app sends off your "+
			"machine. Point the endpoint at any OpenAI-compatible server -- including "+
			"one running locally, such as Ollama on http://localhost:11434/v1 -- to "+
			"keep meetings on this computer."),
		fields,
		hint("\"/chat/completions\" is appended to the endpoint. "+
			"Setting "+settings.APIKeyEnv+" in the environment overrides the key stored here."),
		container.NewHBox(test),
		status,
		widget.NewSeparator(),
		widget.NewLabelWithStyle("Summaries", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		f.enabled,
		hint("Sent as the system prompt, with the transcript as the user message. Leave empty to use the default shown."),
		f.prompt,
		container.NewHBox(resetPrompt),
		widget.NewSeparator(),
		widget.NewLabelWithStyle("Questions", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		hint("Used when you ask a question about a meeting. The transcript is sent "+
			"first, then the question. Nothing is sent until you ask something."),
		f.askPrompt,
		container.NewHBox(resetAskPrompt),
	))
}

// runTest sends a token-sized transcript to the endpoint currently typed into
// the form -- not the saved one, so the user can check a key before committing
// it to disk.
func (f *form) runTest(w fyne.Window, button *widget.Button, status *widget.Label) {
	cfg := f.endpoint().Resolved()

	client, err := llm.New(llm.Config{
		BaseURL: cfg.BaseURL,
		Model:   cfg.Model,
		APIKey:  cfg.APIKey,
		Timeout: testTimeout,
	})
	if err != nil {
		dialog.ShowError(err, w)
		return
	}

	button.Disable()
	status.SetText("Contacting " + client.Endpoint() + "…")

	go func() {
		reply, err := client.Ask(context.Background(), llm.Request{
			System:  "Reply with the single word: working.",
			Context: testTranscript,
		})

		// The reply arrives on this goroutine; every widget touched below
		// belongs to the UI thread.
		fyne.Do(func() {
			button.Enable()
			if err != nil {
				status.SetText("Failed: " + err.Error())
				return
			}
			status.SetText(fmt.Sprintf("Working — %s replied %q.", cfg.Model, truncate(reply, 80)))
		})
	}()
}

// endpoint reads the endpoint settings out of the form.
func (f *form) endpoint() settings.LLM {
	timeout, err := strconv.Atoi(strings.TrimSpace(f.timeout.Text))
	if err != nil || timeout <= 0 {
		// An unparseable timeout falls back to the default rather than
		// refusing to save; the field is an optional tweak, not a gate.
		timeout = 0
	}
	return settings.LLM{
		BaseURL:        strings.TrimSpace(f.baseURL.Text),
		Model:          strings.TrimSpace(f.model.Text),
		APIKey:         strings.TrimSpace(f.apiKey.Text),
		TimeoutSeconds: timeout,
	}
}

// apply folds the form back into the settings it was built from, so fields the
// window does not show -- the chosen devices, the thread count -- survive a
// save untouched.
func (f *form) apply(s settings.Settings) settings.Settings {
	s.UseMic = f.useMic.Checked
	s.UseSystem = f.useSystem.Checked
	s.SaveAudio = f.saveAudio.Checked
	s.Diarise = f.diarise.Checked
	s.Notify = f.notify.Checked
	s.OutputDir = strings.TrimSpace(f.outputDir.Text)
	s.LLM = f.endpoint()
	s.Summary = settings.Summary{
		Enabled: f.enabled.Checked,
		Prompt:  strings.TrimSpace(f.prompt.Text),
	}
	s.Ask = settings.Ask{Prompt: strings.TrimSpace(f.askPrompt.Text)}
	return s
}

func hint(text string) fyne.CanvasObject {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord
	l.Importance = widget.LowImportance
	return l
}

func truncate(text string, max int) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}
