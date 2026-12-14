package meetingsui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/uitheme"
)

// readingWidth is the widest a column of prose is allowed to run: about 75
// characters at the body size, past which lines get hard to track back along.
const readingWidth = 720

// column centres its content at no more than max wide, with room around it.
// Summaries and transcripts are read, and a line the width of a maximised
// window is not.
type column struct {
	max            float32
	side, top, end float32
}

func newColumn(objects ...fyne.CanvasObject) *fyne.Container {
	return container.New(&column{max: readingWidth, side: 28, top: 20, end: 32}, container.NewVBox(objects...))
}

func (c *column) MinSize(objects []fyne.CanvasObject) fyne.Size {
	min := objects[0].MinSize()
	return fyne.NewSize(min.Width+2*c.side, min.Height+c.top+c.end)
}

func (c *column) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	w := size.Width - 2*c.side
	if w > c.max {
		w = c.max
	}
	child := objects[0]
	h := size.Height - c.top - c.end
	if min := child.MinSize().Height; h < min {
		h = min
	}
	child.Move(fyne.NewPos((size.Width-w)/2, c.top))
	child.Resize(fyne.NewSize(w, h))
}

// fixedWidth reports a minimum width of w, so a Border layout gives its side
// object exactly that.
type fixedWidth struct{ w float32 }

func (f fixedWidth) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var h float32
	for _, o := range objects {
		if m := o.MinSize().Height; m > h {
			h = m
		}
	}
	return fyne.NewSize(f.w, h)
}

func (f fixedWidth) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objects {
		o.Move(fyne.NewPos(0, 0))
		o.Resize(size)
	}
}

func withWidth(w float32, objects ...fyne.CanvasObject) *fyne.Container {
	return container.New(fixedWidth{w}, objects...)
}

// tint is a theme colour at a given opacity, for the washes behind callouts
// and chips. It reads the theme at call time, which is when the widget is
// built; the windows are short-lived, so a variant switch mid-session simply
// waits for the next one.
func tint(name fyne.ThemeColorName, alpha uint8) color.Color {
	r, g, b, _ := theme.Color(name).RGBA()
	return color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: alpha}
}

// secondary is a line of supporting text. Fyne draws low-importance labels in
// the theme's disabled colour, which this app's theme keeps readable.
func secondary(text string) *widget.Label {
	l := widget.NewLabel(text)
	l.Importance = widget.LowImportance
	l.Wrapping = fyne.TextWrapWord
	return l
}

// caption is secondary text one step down the scale.
func caption(text string) *widget.Label {
	l := secondary(text)
	l.SizeName = theme.SizeNameCaptionText
	return l
}

// heading is a section title inside a pane.
func heading(text string) *widget.Label {
	l := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	l.SizeName = theme.SizeNameSubHeadingText
	return l
}

// gap is fixed vertical space, for rhythm that padding alone cannot give.
func gap(h float32) fyne.CanvasObject {
	r := canvas.NewRectangle(color.Transparent)
	r.SetMinSize(fyne.NewSize(1, h))
	return r
}

// chip is a participant: a coloured dot and a name on a faint wash of the same
// colour. The colour is the one the transcript uses for that speaker.
func chip(name string) fyne.CanvasObject {
	slot := speakerSlot(name)
	dot := canvas.NewCircle(theme.Color(uitheme.SpeakerColor(slot)))
	dotBox := container.New(layout.NewCenterLayout(), withSize(dot, 8, 8))
	label := widget.NewLabel(name)
	label.SizeName = theme.SizeNameCaptionText

	bg := canvas.NewRectangle(tint(uitheme.SpeakerColor(slot), 0x22))
	bg.CornerRadius = 12
	inner := container.NewHBox(gapW(4), dotBox, label)
	return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(-2, -2, 4, 6), inner))
}

func gapW(w float32) fyne.CanvasObject {
	r := canvas.NewRectangle(color.Transparent)
	r.SetMinSize(fyne.NewSize(w, 1))
	return r
}

func withSize(o fyne.CanvasObject, w, h float32) fyne.CanvasObject {
	return container.New(fixedSize{fyne.NewSize(w, h)}, o)
}

type fixedSize struct{ s fyne.Size }

func (f fixedSize) MinSize([]fyne.CanvasObject) fyne.Size { return f.s }
func (f fixedSize) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objects {
		o.Move(fyne.NewPos((size.Width-f.s.Width)/2, (size.Height-f.s.Height)/2))
		o.Resize(f.s)
	}
}

// calloutKind is the state a callout reports.
type calloutKind int

const (
	calloutInfo calloutKind = iota
	calloutWarning
)

// callout is an inline notice with an optional action: a summary running,
// failed or interrupted. It replaces a line of coloured text that was easy to
// read past, and puts the way out -- Try again -- right where the problem is.
type callout struct {
	box      *fyne.Container
	bg       *canvas.Rectangle
	icon     *widget.Icon
	title    *widget.Label
	body     *widget.Label
	progress *widget.ProgressBarInfinite
	action   *widget.Button
}

func newCallout(onAction func()) *callout {
	c := &callout{
		bg:       canvas.NewRectangle(color.Transparent),
		icon:     widget.NewIcon(nil),
		title:    widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		body:     widget.NewLabel(""),
		progress: widget.NewProgressBarInfinite(),
		action:   widget.NewButton("Try again", onAction),
	}
	c.bg.CornerRadius = 10
	c.body.Wrapping = fyne.TextWrapWord
	c.action.Importance = widget.HighImportance
	c.progress.Hide()
	c.progress.Stop()

	text := container.NewVBox(c.title, c.body, c.progress)
	iconCol := container.NewVBox(withSize(c.icon, 20, 20))
	actionCol := container.NewVBox(c.action)
	row := container.NewBorder(nil, nil, iconCol, actionCol, text)
	c.box = container.NewStack(c.bg, container.New(layout.NewCustomPaddedLayout(10, 10, 12, 12), row))
	c.box.Hide()
	return c
}

// show sets the callout's content. An empty action hides the button; busy
// shows an indeterminate bar, the only motion in the window, and only while
// something is actually happening.
func (c *callout) show(kind calloutKind, title, body, action string, busy bool) {
	switch kind {
	case calloutWarning:
		c.icon.SetResource(theme.NewWarningThemedResource(theme.WarningIcon()))
		c.bg.FillColor = tint(theme.ColorNameWarning, 0x1E)
	default:
		c.icon.SetResource(theme.NewPrimaryThemedResource(theme.InfoIcon()))
		c.bg.FillColor = tint(theme.ColorNamePrimary, 0x18)
	}
	c.bg.Refresh()
	c.title.SetText(title)
	c.body.SetText(body)
	if body == "" {
		c.body.Hide()
	} else {
		c.body.Show()
	}
	if action == "" {
		c.action.Hide()
	} else {
		c.action.SetText(action)
		c.action.Show()
	}
	if busy {
		c.progress.Show()
		c.progress.Start()
	} else {
		c.progress.Stop()
		c.progress.Hide()
	}
	c.box.Show()
}

func (c *callout) hide() {
	c.progress.Stop()
	c.box.Hide()
}

// markdown is a read-only block of rendered Markdown, wrapped to its column.
func markdown(text string) *widget.RichText {
	r := widget.NewRichTextFromMarkdown(text)
	r.Wrapping = fyne.TextWrapWord
	return r
}

// iconButton is a quiet button for a secondary action.
func iconButton(label string, icon fyne.Resource, tapped func()) *widget.Button {
	b := widget.NewButtonWithIcon(label, icon, tapped)
	b.Importance = widget.LowImportance
	return b
}
