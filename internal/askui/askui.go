// Package askui presents one question about one recorded meeting as a native
// window.
//
// Like the settings window it runs as its own short-lived process, launched by
// the tray, for the same reason: Fyne and systray each want to own the main
// thread. It is cheap to open because asking needs nothing the recorder owns
// -- no audio device, no ONNX runtime, no speech model -- so the window
// appears immediately even while a meeting is being recorded.
package askui

import (
	"context"
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	fyneapp "fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/appicon"
	"meeting-recorder/internal/ask"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/uitheme"
)

// Run opens the question window and blocks until it is closed. Problems the
// user can act on are shown in the window, which is why nothing is returned.
func Run(configDir string) {
	path := settings.Path(configDir)

	a := fyneapp.New()
	// Before any window is built: swapping the theme afterwards makes the
	// window visibly reflow.
	uitheme.Apply(a)
	icon := appicon.Resource()
	a.SetIcon(icon)

	w := a.NewWindow("Ask about a meeting")
	w.SetIcon(icon)

	v := &view{window: w, settingsPath: path}
	w.SetContent(v.build())
	w.Resize(fyne.NewSize(720, 640))
	w.CenterOnScreen()
	w.Canvas().Focus(v.question)
	w.ShowAndRun()
}

// view holds the widgets and the meetings they select between.
type view struct {
	window       fyne.Window
	settingsPath string

	found    []meetings.Meeting
	picker   *widget.Select
	question *widget.Entry
	submit   *widget.Button
	status   *widget.Label
	answer   *widget.RichText

	// history shows questions.md for the selected meeting, so an answer
	// someone already paid for is read again instead of asked again.
	history     *widget.RichText
	historyPane *fyne.Container
}

func (v *view) build() fyne.CanvasObject {
	v.picker = widget.NewSelect(nil, func(string) { v.selected() })
	v.picker.PlaceHolder = "No meetings found"

	v.question = widget.NewEntry()
	v.question.SetPlaceHolder("What did we decide about pricing?")
	// A single-line entry, not a multi-line one, so Enter asks the question:
	// this window exists to be quick, and reaching for the mouse is not.
	v.question.OnSubmitted = func(string) { v.ask() }

	v.submit = widget.NewButton("Ask", v.ask)
	v.submit.Importance = widget.HighImportance

	v.status = widget.NewLabel("")
	v.status.Wrapping = fyne.TextWrapWord

	v.answer = widget.NewRichTextFromMarkdown("")
	v.answer.Wrapping = fyne.TextWrapWord

	v.history = widget.NewRichTextFromMarkdown("")
	v.history.Wrapping = fyne.TextWrapWord
	v.historyPane = container.NewVBox(
		widget.NewSeparator(),
		widget.NewLabelWithStyle("Questions asked about this meeting", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		v.history,
	)
	v.historyPane.Hide()

	v.load()

	top := container.NewVBox(
		header(),
		container.NewBorder(nil, nil, widget.NewLabel("Meeting"), nil, v.picker),
		container.NewBorder(nil, nil, nil, v.submit, v.question),
		widget.NewSeparator(),
	)
	// The answer and the earlier exchanges scroll together: they are one
	// conversation about one meeting, and a pane each would leave both too
	// short to read in a window this size.
	body := container.NewVBox(v.answer, v.historyPane)
	return container.NewBorder(top, v.status, nil, nil, container.NewVScroll(body))
}

// selected is the meeting the picker is on, or the zero Meeting when the list
// is empty. Choosing one clears the last answer and shows that meeting's own
// questions, so nothing on screen ever belongs to a different meeting.
func (v *view) selected() (meetings.Meeting, bool) {
	idx := v.picker.SelectedIndex()
	if idx < 0 || idx >= len(v.found) {
		return meetings.Meeting{}, false
	}
	m := v.found[idx]
	v.answer.ParseMarkdown("")
	v.status.SetText("")
	v.showHistory(m)
	return m, true
}

// showHistory fills the earlier-questions pane from the meeting's folder.
func (v *view) showHistory(m meetings.Meeting) {
	past, err := ask.History(m)
	if err != nil {
		// Not worth a dialog: the question can still be asked, and the status
		// line is where this window says what it could not do.
		v.status.SetText(err.Error())
	}
	v.history.ParseMarkdown(past)
	if strings.TrimSpace(past) == "" {
		v.historyPane.Hide()
		return
	}
	v.historyPane.Show()
}

// load fills the picker from disk, newest first and already selected, so the
// common case -- a question about the meeting that just finished -- is one
// keystroke away.
func (v *view) load() {
	cfg := settings.Load(v.settingsPath)
	root, err := meetings.Root(cfg.OutputDir)
	if err != nil {
		v.fail(err)
		return
	}

	found, err := meetings.List(root)
	if err != nil {
		v.fail(err)
		return
	}

	v.found = found
	v.picker.Options = pickerLabels(found)
	v.picker.SetSelectedIndex(0)
}

// pickerLabels names each meeting in the list.
//
// Fyne's Select matches a selection back to an index by its text, so two
// meetings sharing a label would be indistinguishable to it -- and asking
// about the wrong meeting is the one mistake this window must not make. A
// repeat is disambiguated by its folder name, which is unique by construction.
func pickerLabels(found []meetings.Meeting) []string {
	labels := make([]string, len(found))
	seen := make(map[string]bool, len(found))
	for i, m := range found {
		label := m.Label()
		if seen[label] {
			label = fmt.Sprintf("%s (%s)", label, m.Name())
		}
		seen[label] = true
		labels[i] = label
	}
	return labels
}

// fail puts the window into a state where nothing can be asked, and says why.
func (v *view) fail(err error) {
	v.status.SetText(err.Error())
	v.question.Disable()
	v.submit.Disable()
	v.picker.Disable()
}

// ask sends the question currently typed, against the meeting selected.
func (v *view) ask() {
	meeting, ok := v.selected()
	if !ok {
		return
	}

	question := strings.TrimSpace(v.question.Text)
	if question == "" {
		return
	}

	// Reloaded per question rather than at startup: the settings window is a
	// sibling process, and a key fixed there while this window is open should
	// work on the next question without reopening this one.
	cfg := settings.Load(v.settingsPath)

	v.submit.Disable()
	v.question.Disable()
	v.status.SetText(fmt.Sprintf("Asking %s about %s…", cfg.LLM.Resolved().Model, meeting.Title))
	v.answer.ParseMarkdown("")

	go func() {
		answer, err := ask.Answer(context.Background(), cfg, meeting, question)

		// The reply arrives on this goroutine; every widget touched below
		// belongs to the UI thread.
		fyne.Do(func() {
			v.submit.Enable()
			v.question.Enable()
			v.window.Canvas().Focus(v.question)

			if answer == "" {
				v.status.SetText("Failed: " + err.Error())
				return
			}
			v.answer.ParseMarkdown(answer)
			v.question.SetText("")
			v.status.SetText("Saved to " + meeting.Path(ask.QuestionsFile))
			v.showHistory(meeting)
			if err != nil {
				// The answer arrived but could not be filed. Say so without
				// making it look like the question failed.
				dialog.ShowError(err, v.window)
			}
		})
	}()
}

// headerIconSize is the icon's on-screen edge in device-independent pixels.
// The embedded PNG is far larger so it stays sharp on a HiDPI display.
const headerIconSize = 44

// header is the title strip, so the window reads as part of the recorder
// rather than an anonymous dialog.
func header() fyne.CanvasObject {
	img := canvas.NewImageFromResource(appicon.Resource())
	img.FillMode = canvas.ImageFillContain
	img.SetMinSize(fyne.NewSize(headerIconSize, headerIconSize))

	title := widget.NewLabelWithStyle("Meeting Recorder", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	subtitle := widget.NewLabel("Ask a question about a recorded meeting")
	subtitle.Importance = widget.LowImportance

	text := container.NewVBox(layout.NewSpacer(), title, subtitle, layout.NewSpacer())
	return container.NewVBox(
		container.NewBorder(nil, nil, img, nil, text),
		widget.NewSeparator(),
	)
}
