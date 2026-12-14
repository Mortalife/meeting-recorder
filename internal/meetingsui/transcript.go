package meetingsui

import (
	"hash/fnv"
	"regexp"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/uitheme"
)

// turn is one block of the readable transcript: a speaker, when they started,
// and what they said until someone else spoke.
type turn struct {
	Speaker string
	At      string
	Text    string
}

// turnHeading is the line internal/recorder writes to open each block:
// **Speaker 1** _[01:23]_
var turnHeading = regexp.MustCompile(`^\*\*(.+?)\*\* _\[([0-9:]+)\]_\s*$`)

// parseTranscript reads transcript.md back into turns. It returns nil for a
// document it does not recognise -- hand-edited, or from some other tool --
// and the caller falls back to showing the Markdown as it is.
func parseTranscript(doc string) []turn {
	var turns []turn
	var text []string
	flush := func() {
		if len(turns) > 0 {
			turns[len(turns)-1].Text = strings.Join(text, " ")
		}
		text = text[:0]
	}
	for _, line := range strings.Split(doc, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := turnHeading.FindStringSubmatch(line); m != nil {
			flush()
			turns = append(turns, turn{Speaker: m[1], At: m[2]})
			continue
		}
		if len(turns) == 0 {
			continue // the title and metadata above the first turn
		}
		if t := strings.TrimSpace(line); t != "" {
			text = append(text, t)
		}
	}
	flush()
	return turns
}

// speakerSlot gives every speaker label a stable colour: the user always the
// accent, numbered speakers in order, "Others" the neutral, anything else by
// hash so it at least keeps the same colour every time.
func speakerSlot(name string) int {
	switch {
	case name == "You":
		return 0
	case name == "Others":
		return 5
	case strings.HasPrefix(name, "Speaker "):
		if n, err := strconv.Atoi(strings.TrimPrefix(name, "Speaker ")); err == nil && n > 0 {
			return 1 + (n-1)%4
		}
	}
	h := fnv.New32a()
	h.Write([]byte(name))
	return 1 + int(h.Sum32()%4)
}

// textPane is the Transcript tab.
type textPane struct {
	copy *widget.Button
	body *fyne.Container
	raw  string
}

func (v *view) buildTranscript() fyne.CanvasObject {
	p := &v.script
	p.copy = iconButton("Copy transcript", theme.ContentCopyIcon(), func() {
		v.copyText(p.raw, "Transcript copied to clipboard")
	})
	p.body = container.NewVBox()
	bar := container.NewBorder(nil, nil, nil, p.copy, layout.NewSpacer())
	return container.NewVScroll(newColumn(bar, p.body))
}

func (v *view) showTranscript(m meetings.Meeting) {
	p := &v.script
	text, err := m.Transcript()
	if err != nil {
		p.raw = ""
		p.copy.Disable()
		p.body.Objects = []fyne.CanvasObject{secondary(err.Error())}
		p.body.Refresh()
		return
	}
	p.raw = text
	p.copy.Enable()

	turns := parseTranscript(text)
	if len(turns) == 0 {
		p.body.Objects = []fyne.CanvasObject{markdown(text)}
		p.body.Refresh()
		return
	}
	rows := make([]fyne.CanvasObject, 0, len(turns))
	for _, t := range turns {
		rows = append(rows, turnRow(t))
	}
	p.body.Objects = rows
	p.body.Refresh()
}

// turnRow sets one turn with its timestamp in a gutter, so the eye can run
// down the times or down the speakers without either getting in the way.
func turnRow(t turn) fyne.CanvasObject {
	at := canvas.NewText(t.At, theme.Color(theme.ColorNameDisabled))
	at.TextSize = theme.Size(theme.SizeNameCaptionText)
	at.TextStyle = fyne.TextStyle{Monospace: true}
	gutter := withWidth(56, container.NewVBox(gap(7), at))

	who := canvas.NewText(t.Speaker, theme.Color(uitheme.SpeakerColor(speakerSlot(t.Speaker))))
	who.TextStyle = fyne.TextStyle{Bold: true}
	who.TextSize = theme.Size(theme.SizeNameText)

	said := widget.NewLabel(t.Text)
	said.Wrapping = fyne.TextWrapWord

	// The label's own padding sits it a step right of the name; the inset on
	// the name lines the two up.
	name := container.New(layout.NewCustomPaddedLayout(4, -6, theme.Size(theme.SizeNameInnerPadding), 0), who)
	return container.NewBorder(nil, gap(6), gutter, nil, container.NewVBox(name, said))
}
