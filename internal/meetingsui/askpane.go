package meetingsui

import (
	"context"
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/ask"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/uitheme"
)

// questionPane is the Ask tab.
type questionPane struct {
	entry    *widget.Entry
	submit   *widget.Button
	progress *widget.ProgressBarInfinite

	// answerText is the answer as it arrived, before RichText turned the
	// markdown into widgets: what the copy button puts on the clipboard.
	answerText string
	answer     *widget.RichText
	answerPane *fyne.Container

	// history shows questions.md for the selected meeting, so an answer
	// someone already paid for is read again instead of asked again. It is
	// rebuilt per meeting rather than refilled: each exchange carries its own
	// copy button, so the widgets depend on what the log holds.
	history      *fyne.Container
	historyTitle *widget.Label
	historyPane  *fyne.Container
	asking       string
}

func (v *view) buildQuestion() fyne.CanvasObject {
	p := &v.question
	p.entry = widget.NewEntry()
	p.entry.SetPlaceHolder("Ask about this meeting — e.g. what did we decide about pricing?")
	// A single-line entry, not a multi-line one, so Enter asks the question:
	// this is meant to be quick, and reaching for the mouse is not.
	p.entry.OnSubmitted = func(string) { v.ask() }

	p.submit = widget.NewButtonWithIcon("Ask", theme.MailSendIcon(), v.ask)
	p.submit.Importance = widget.HighImportance
	p.submit.IconPlacement = widget.ButtonIconTrailingText

	p.progress = widget.NewProgressBarInfinite()
	p.progress.Stop()
	p.progress.Hide()

	p.answer = markdown("")
	copyAnswer := iconButton("Copy", theme.ContentCopyIcon(), func() {
		v.copyText(p.answerText, "Answer copied to clipboard")
	})
	// The fresh answer sits on a faint wash of the accent, so it reads as the
	// thing that just happened rather than one more entry in the log.
	bg := canvas.NewRectangle(tint(theme.ColorNamePrimary, 0x12))
	bg.CornerRadius = 10
	head := container.NewBorder(nil, nil, nil, copyAnswer,
		container.NewVBox(layout.NewSpacer(), caption("Answer"), layout.NewSpacer()))
	p.answerPane = container.NewVBox(gap(14), container.NewStack(bg,
		container.New(layout.NewCustomPaddedLayout(8, 10, 12, 12), container.NewVBox(head, p.answer))))
	p.answerPane.Hide()

	p.history = container.NewVBox()
	p.historyTitle = heading("Asked before")
	p.historyPane = container.NewVBox(gap(22), p.historyTitle, p.history)
	p.historyPane.Hide()

	input := container.NewBorder(nil, nil, nil, p.submit, p.entry)
	return container.NewVScroll(newColumn(input, p.progress, p.answerPane, p.historyPane))
}

func (v *view) clearAnswer() {
	v.question.answerText = ""
	v.question.answer.ParseMarkdown("")
	v.question.answerPane.Hide()
}

func (v *view) showAnswer(answer string) {
	v.question.answerText = answer
	v.question.answer.ParseMarkdown(answer)
	v.question.answerPane.Show()
}

// showHistory rebuilds the earlier-questions list from the meeting's folder,
// newest first, one copyable block per exchange.
func (v *view) showHistory(m meetings.Meeting) {
	p := &v.question
	past, err := ask.History(m)
	if err != nil {
		v.setStatus(err.Error())
	}

	past = strings.TrimSpace(past)
	exchanges := ask.Exchanges(past)
	blocks := make([]fyne.CanvasObject, 0, len(exchanges))
	for i := len(exchanges) - 1; i >= 0; i-- {
		if len(blocks) > 0 {
			blocks = append(blocks, gap(6), widget.NewSeparator(), gap(6))
		}
		blocks = append(blocks, v.historyBlock(exchanges[i]))
	}
	// A log that predates the "## question" format, or one hand-edited out of
	// it, still deserves to be readable: show it whole rather than nothing.
	if len(blocks) == 0 && past != "" {
		blocks = append(blocks, markdown(past))
	}
	p.history.Objects = blocks
	p.history.Refresh()

	if len(blocks) == 0 {
		p.historyPane.Hide()
		return
	}
	if n := len(exchanges); n > 0 {
		p.historyTitle.SetText(fmt.Sprintf("Asked before (%d)", n))
	}
	p.historyPane.Show()
}

// historyBlock is one earlier exchange: the question as a title, the answer
// as it was given, and a copy button that takes both.
func (v *view) historyBlock(e ask.Exchange) fyne.CanvasObject {
	copyIt := widget.NewButtonWithIcon("", theme.ContentCopyIcon(), func() {
		v.copyText(e.Markdown, fmt.Sprintf("Copied the answer to “%s”", e.Question))
	})
	copyIt.Importance = widget.LowImportance

	q := canvas.NewText(e.Question, theme.Color(uitheme.SpeakerColor(0)))
	q.TextStyle = fyne.TextStyle{Bold: true}
	question := widget.NewLabelWithStyle(e.Question, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	question.Wrapping = fyne.TextWrapWord

	// The heading is shown by the label above, so the Markdown below starts
	// at the line after it.
	body := e.Markdown
	if _, rest, ok := strings.Cut(body, "\n"); ok {
		body = strings.TrimSpace(rest)
	}
	return container.NewVBox(
		container.NewBorder(nil, nil, nil, copyIt, question),
		markdown(body),
	)
}

// ask sends the question currently typed, against the meeting selected.
func (v *view) ask() {
	if !v.selected {
		return
	}
	p := &v.question
	meeting := v.current
	question := strings.TrimSpace(p.entry.Text)
	if question == "" || p.asking != "" {
		return
	}

	// Reloaded per question rather than at startup: the settings window is a
	// sibling process, and a key fixed there while this window is open should
	// work on the next question without reopening this one.
	cfg := settings.Load(v.settingsPath)

	p.asking = meeting.Dir
	v.setAsking(true)
	v.setStatus(fmt.Sprintf("Asking %s…", cfg.LLM.Resolved().Model))
	v.clearAnswer()

	go func() {
		answer, err := ask.Answer(context.Background(), cfg, meeting, question)

		fyne.Do(func() {
			p.asking = ""
			v.setAsking(false)

			if answer == "" {
				v.setStatus("Couldn't get an answer: " + err.Error())
				return
			}
			// The user may have moved to another meeting while waiting. The
			// answer is in that meeting's log either way; it is only shown
			// here if it belongs to what is on screen.
			if v.current.Dir != meeting.Dir {
				v.setStatus(fmt.Sprintf("Answered, and saved with “%s”", meeting.Describe()))
				return
			}
			v.window.Canvas().Focus(p.entry)
			v.showAnswer(answer)
			p.entry.SetText("")
			v.setStatus("Saved to " + ask.QuestionsFile)
			v.showHistory(meeting)
			if err != nil {
				// The answer arrived but could not be filed. Say so without
				// making it look like the question failed.
				dialog.ShowError(err, v.window)
			}
		})
	}()
}

func (v *view) setAsking(on bool) {
	p := &v.question
	if on {
		p.submit.Disable()
		p.entry.Disable()
		p.progress.Show()
		p.progress.Start()
		return
	}
	p.submit.Enable()
	p.entry.Enable()
	p.progress.Stop()
	p.progress.Hide()
}
