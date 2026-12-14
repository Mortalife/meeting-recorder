// Package meetingsui is the meetings window: every recorded meeting, newest
// first, with its summary, transcript, details and the questions asked of it.
//
// Like the settings window it runs as its own short-lived process, launched by
// the tray, for the same reason: Fyne and systray each want to own the main
// thread. It is cheap to open because nothing in it needs what the recorder
// owns -- no audio device, no ONNX runtime, no speech model -- so it appears
// immediately even while a meeting is being recorded.
//
// The tray summarises a meeting in its own process, so this window learns of
// progress the only way it can: by re-reading the recordings folder every few
// seconds. A summary finishing, or failing, shows up here without a reopen.
package meetingsui

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	fyneapp "fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/appicon"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/uitheme"
)

// refreshEvery is how often the window re-reads the recordings folder. Often
// enough that a summary finishing in the tray appears promptly; rarely enough
// that listing a few hundred folders is never noticeable.
const refreshEvery = 3 * time.Second

// sidebarWidth fits a twelve-word headline in two glances and leaves the rest
// of the window to the summary, which is what it is opened to read.
const sidebarWidth = 300

// Run opens the meetings window and blocks until it is closed. selectDir, if
// not empty, is the meeting folder to open on -- the one a notification was
// about. Problems the user can act on are shown in the window, which is why
// nothing is returned.
func Run(configDir, selectDir string) {
	a := fyneapp.New()
	// Before any window is built: swapping the theme afterwards makes the
	// window visibly reflow.
	uitheme.Apply(a)
	icon := appicon.Resource()
	a.SetIcon(icon)

	w := a.NewWindow("Meetings")
	w.SetIcon(icon)
	// The sidebar runs to the window's edges; the panes pad themselves.
	w.SetPadded(false)

	v := newView(a, w, settings.Path(configDir))
	w.SetContent(v.build())
	w.Resize(fyne.NewSize(1100, 740))
	w.CenterOnScreen()

	v.reload(selectDir)
	stop := make(chan struct{})
	go v.poll(v.root, stop)
	w.SetOnClosed(func() { close(stop) })

	w.ShowAndRun()
}

// view holds the widgets and the meetings they show. Every field is owned by
// the UI thread; background work hands its results back with fyne.Do.
type view struct {
	app          fyne.App
	window       fyne.Window
	settingsPath string
	now          func() time.Time

	root string
	// all is every meeting on disk; shown is those matching the search, and
	// rows is shown with a heading before each day group: rows is what the
	// list's indices refer to.
	all      []meetings.Meeting
	shown    []meetings.Meeting
	rows     []listRow
	current  meetings.Meeting
	selected bool
	// fingerprint summarises what the list showed last time, so a refresh
	// that found nothing new changes nothing on screen.
	fingerprint string

	// busy marks meetings this window is summarising, so its controls stay
	// disabled even before the status file says "running".
	busy map[string]bool

	filter *widget.Entry
	count  *widget.Label
	list   *widget.List
	empty  *widget.Label

	title    *widget.Label
	subtitle *widget.Label
	people   *fyne.Container
	tabs     *container.AppTabs
	status   *widget.Label
	detail   fyne.CanvasObject
	// placeholder fills the right-hand side until a meeting is selected.
	placeholder fyne.CanvasObject

	summary  summaryPane
	script   textPane
	question questionPane
	details  detailsPane
}

func newView(a fyne.App, w fyne.Window, settingsPath string) *view {
	return &view{app: a, window: w, settingsPath: settingsPath, now: time.Now, busy: map[string]bool{}}
}

// listRow is one line of the list: a day heading, or a meeting.
type listRow struct {
	heading string
	meeting int // index into shown; -1 for a heading
}

func (v *view) build() fyne.CanvasObject {
	v.status = caption("")
	v.status.Truncation = fyne.TextTruncateEllipsis
	v.status.Wrapping = fyne.TextWrapOff

	sideBg := canvas.NewRectangle(theme.Color(uitheme.ColorNameSidebar))
	sidebar := withWidth(sidebarWidth, container.NewStack(sideBg, v.buildList()))
	rule := canvas.NewRectangle(theme.Color(theme.ColorNameSeparator))
	rule.SetMinSize(fyne.NewSize(1, 1))

	right := container.NewBorder(nil,
		container.New(layout.NewCustomPaddedLayout(0, 4, 16, 16), v.status),
		nil, nil, v.buildDetail())
	return container.NewBorder(nil, nil, container.NewHBox(sidebar, rule), nil, right)
}

// --- the list ------------------------------------------------------------------

func (v *view) buildList() fyne.CanvasObject {
	dot := canvas.NewCircle(theme.Color(uitheme.ColorNameBrand))
	title := widget.NewLabelWithStyle("Meetings", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	title.SizeName = theme.SizeNameSubHeadingText
	v.count = caption("")
	v.count.Wrapping = fyne.TextWrapOff
	brand := container.NewHBox(container.NewCenter(withSize(dot, 10, 10)), title)
	head := container.NewBorder(nil, nil, brand, container.NewVBox(layout.NewSpacer(), v.count, layout.NewSpacer()))

	v.filter = widget.NewEntry()
	v.filter.SetPlaceHolder("Search meetings")
	v.filter.ActionItem = widget.NewIcon(theme.NewDisabledResource(theme.SearchIcon()))
	v.filter.OnChanged = func(string) { v.applyFilter() }

	v.list = widget.NewList(
		func() int { return len(v.rows) },
		v.newRow,
		v.updateRow,
	)
	v.list.HideSeparators = true
	v.list.OnSelected = func(id widget.ListItemID) {
		if id < 0 || id >= len(v.rows) {
			return
		}
		r := v.rows[id]
		if r.meeting < 0 {
			// A heading is not a meeting: put the highlight back.
			v.list.Unselect(id)
			if v.selected {
				v.selectDir(v.current.Dir)
			}
			return
		}
		v.show(v.shown[r.meeting])
	}

	v.empty = secondary("")
	v.empty.Alignment = fyne.TextAlignCenter
	v.empty.Hide()

	top := container.New(layout.NewCustomPaddedLayout(14, 6, 12, 12), container.NewVBox(head, gap(4), v.filter))
	listArea := container.New(layout.NewCustomPaddedLayout(0, 8, 6, 6),
		container.NewStack(v.list, container.NewVBox(gap(24), v.empty)))
	return container.NewBorder(top, nil, nil, nil, listArea)
}

// newRow is the list's template: a heading and a meeting entry stacked, one
// of which each row hides. Fyne's list wants one template for every row.
func (v *view) newRow() fyne.CanvasObject {
	group := caption("")
	group.TextStyle = fyne.TextStyle{Bold: true}
	group.Wrapping = fyne.TextWrapOff
	groupBox := container.New(layout.NewCustomPaddedLayout(10, -2, 2, 0), group)

	name := widget.NewLabel("")
	name.Truncation = fyne.TextTruncateEllipsis
	name.Wrapping = fyne.TextWrapOff
	meta := caption("")
	meta.Wrapping = fyne.TextWrapOff
	meta.Truncation = fyne.TextTruncateEllipsis
	state := caption("")
	state.Wrapping = fyne.TextWrapOff
	line := container.NewBorder(nil, nil, nil, state, meta)
	entry := container.New(layout.NewCustomPaddedLayout(-2, -2, 0, 0),
		container.NewVBox(name, container.New(layout.NewCustomPaddedLayout(-12, 0, 0, 0), line)))
	return container.NewStack(groupBox, entry)
}

func (v *view) updateRow(id widget.ListItemID, obj fyne.CanvasObject) {
	if id < 0 || id >= len(v.rows) {
		return
	}
	stack := obj.(*fyne.Container)
	groupBox, entry := stack.Objects[0].(*fyne.Container), stack.Objects[1].(*fyne.Container)
	r := v.rows[id]
	if r.meeting < 0 {
		groupBox.Objects[0].(*widget.Label).SetText(r.heading)
		groupBox.Show()
		entry.Hide()
		return
	}
	groupBox.Hide()
	entry.Show()

	m := v.shown[r.meeting]
	box := entry.Objects[0].(*fyne.Container)
	box.Objects[0].(*widget.Label).SetText(m.Describe())
	line := box.Objects[1].(*fyne.Container).Objects[0].(*fyne.Container)
	// Border keeps its centre object first and its sides after.
	line.Objects[0].(*widget.Label).SetText(metaLine(m))
	state := line.Objects[1].(*widget.Label)
	text, importance := listState(m, v.busy[m.Dir])
	state.Importance = importance
	state.SetText(text)
}

// metaLine is the second line of an entry: when, and for how long. The day is
// already in the heading above it.
func metaLine(m meetings.Meeting) string {
	parts := []string{m.Started.Format("15:04")}
	if m.Duration > 0 {
		parts = append(parts, meetings.Length(m.Duration))
	}
	if m.Headline != "" && m.Title != "Meeting" {
		parts = append(parts, m.Title)
	}
	return strings.Join(parts, " · ")
}

// listState is what the list says about a meeting's summary: only something
// worth noticing. A summary that exists is the normal case and says nothing.
func listState(m meetings.Meeting, busy bool) (string, widget.Importance) {
	switch {
	case busy || m.Summary.State == meetings.SummaryRunning:
		return "Summarising…", widget.HighImportance
	case m.Summary.State == meetings.SummaryFailed:
		return "Summary failed", widget.WarningImportance
	case !m.HasSummary:
		return "No summary", widget.LowImportance
	}
	return "", widget.LowImportance
}

// dayGroup names the heading a meeting falls under, relative to now.
func dayGroup(t, now time.Time) string {
	day := func(x time.Time) time.Time {
		y, m, d := x.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	}
	switch d := day(now).Sub(day(t)); {
	case d <= 0:
		return "Today"
	case d <= 24*time.Hour:
		return "Yesterday"
	case d < 7*24*time.Hour:
		return t.Format("Monday")
	case t.Year() == now.Year():
		return t.Format("January")
	default:
		return t.Format("January 2006")
	}
}

// groupRows interleaves day headings with the meetings they head.
func groupRows(shown []meetings.Meeting, now time.Time) []listRow {
	rows := make([]listRow, 0, len(shown)+8)
	last := ""
	for i, m := range shown {
		if g := dayGroup(m.Started, now); g != last {
			rows = append(rows, listRow{heading: g, meeting: -1})
			last = g
		}
		rows = append(rows, listRow{meeting: i})
	}
	return rows
}

// --- the selected meeting --------------------------------------------------------

func (v *view) buildDetail() fyne.CanvasObject {
	v.title = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	v.title.Wrapping = fyne.TextWrapWord
	v.title.SizeName = theme.SizeNameHeadingText
	v.subtitle = secondary("")
	v.people = container.NewHBox()

	v.tabs = container.NewAppTabs(
		container.NewTabItem("Summary", v.buildSummary()),
		container.NewTabItem("Transcript", v.buildTranscript()),
		container.NewTabItem("Ask", v.buildQuestion()),
		container.NewTabItem("Details", v.buildDetails()),
	)
	v.tabs.OnSelected = func(tab *container.TabItem) {
		if tab.Text == "Ask" {
			v.window.Canvas().Focus(v.question.entry)
		}
	}

	head := container.New(layout.NewCustomPaddedLayout(18, 8, 22, 22),
		container.NewVBox(v.title, container.New(layout.NewCustomPaddedLayout(-10, 2, 0, 0), v.subtitle), v.people))
	tabs := container.New(layout.NewCustomPaddedLayout(0, 0, 14, 14), v.tabs)
	v.detail = container.NewBorder(head, nil, nil, nil, tabs)
	v.detail.Hide()

	// The pane is hidden inside a stack, never directly: a split or border
	// whose side is hidden gives its space away and does not take it back.
	hint := secondary("Choose a meeting to read its summary.")
	hint.Alignment = fyne.TextAlignCenter
	v.placeholder = container.NewCenter(hint)
	return container.NewStack(v.placeholder, v.detail)
}

// --- loading -----------------------------------------------------------------

// reload re-reads the recordings folder, selecting dir if given, or keeping
// the current selection, or falling back to the newest meeting.
func (v *view) reload(dir string) {
	cfg := settings.Load(v.settingsPath)
	root, err := meetings.Root(cfg.OutputDir)
	if err != nil {
		v.showEmpty(err.Error())
		return
	}
	v.root = root

	found, err := meetings.List(root)
	if err != nil && !errors.Is(err, meetings.ErrNoMeetings) {
		v.showEmpty(err.Error())
		return
	}
	v.all = found
	v.fingerprint = fingerprint(found)

	if dir == "" && v.selected {
		dir = v.current.Dir
	}
	// Keeping the selection skips show(), so the meeting on screen must be
	// swapped for its fresh copy here or callers would redraw stale state.
	if v.selected {
		for _, m := range found {
			if m.Dir == v.current.Dir {
				v.current = m
			}
		}
	}
	v.applyFilter()
	if !v.selectDir(dir) {
		v.selectFirst()
	}
}

// poll refreshes from disk until stop closes. root is passed in rather than
// read from the view, whose fields belong to the UI thread.
func (v *view) poll(root string, stop <-chan struct{}) {
	if root == "" {
		return
	}
	tick := time.NewTicker(refreshEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			// Listing happens here, off the UI thread; only the comparison
			// and any redraw happen on it.
			found, err := meetings.List(root)
			if err != nil && !errors.Is(err, meetings.ErrNoMeetings) {
				continue
			}
			fp := fingerprint(found)
			fyne.Do(func() { v.refresh(found, fp) })
		}
	}
}

// refresh adopts a fresh listing if anything visible in it has changed.
func (v *view) refresh(found []meetings.Meeting, fp string) {
	if fp == v.fingerprint {
		return
	}
	v.fingerprint = fp
	v.all = found
	v.applyFilter()

	if !v.selected {
		v.selectFirst()
		return
	}
	// The selected meeting's summary may be what changed -- the tray
	// finishing it, most likely. Redraw that, but leave the transcript and
	// any half-typed question alone.
	for _, m := range found {
		if m.Dir == v.current.Dir {
			changed := m.Summary != v.current.Summary || m.HasSummary != v.current.HasSummary || m.Headline != v.current.Headline
			v.current = m
			v.selectDir(m.Dir)
			if changed {
				v.showHeader(m)
				v.showSummary(m)
				v.showDetails(m)
			}
			return
		}
	}
}

// fingerprint is what a list refresh compares: anything that would change a
// list entry or the summary tab.
func fingerprint(found []meetings.Meeting) string {
	var b strings.Builder
	for _, m := range found {
		fmt.Fprintf(&b, "%s|%s|%t|%s|%s|%d|%d\n", m.Dir, m.Headline, m.HasSummary, m.Summary.State,
			m.Summary.Error, m.Summary.Updated.UnixNano(), m.Duration)
	}
	return b.String()
}

// applyFilter narrows the list to meetings matching the search text, by
// headline, title, folder name or date.
func (v *view) applyFilter() {
	needle := strings.ToLower(strings.TrimSpace(v.filter.Text))
	v.shown = v.shown[:0]
	for _, m := range v.all {
		if needle == "" || strings.Contains(strings.ToLower(searchText(m)), needle) {
			v.shown = append(v.shown, m)
		}
	}
	v.rows = groupRows(v.shown, v.now())
	v.list.UnselectAll()
	v.sizeRows()
	v.list.Refresh()

	if n := len(v.all); n == 1 {
		v.count.SetText("1 meeting")
	} else {
		v.count.SetText(fmt.Sprintf("%d meetings", n))
	}

	switch {
	case len(v.all) == 0:
		v.showEmpty("No meetings yet.\nRecordings appear here as soon as they stop.")
	case len(v.shown) == 0:
		v.showEmpty("Nothing matches “" + strings.TrimSpace(v.filter.Text) + "”.")
	default:
		v.empty.Hide()
	}
	if v.selected {
		v.selectDir(v.current.Dir)
	}
}

// sizeRows gives headings their own, shorter height: the list's rows are
// otherwise all as tall as a two-line meeting entry.
func (v *view) sizeRows() {
	tmpl := v.newRow().(*fyne.Container)
	headingH := tmpl.Objects[0].MinSize().Height
	entryH := tmpl.Objects[1].MinSize().Height
	for id, r := range v.rows {
		if r.meeting < 0 {
			v.list.SetItemHeight(id, headingH)
		} else {
			v.list.SetItemHeight(id, entryH)
		}
	}
}

func searchText(m meetings.Meeting) string {
	return strings.Join([]string{m.Describe(), m.Title, m.Name(), m.Started.Format("Monday 2 January 2006")}, " ")
}

// rowOf is the list row showing the meeting in dir, or -1.
func (v *view) rowOf(dir string) int {
	for id, r := range v.rows {
		if r.meeting >= 0 && v.shown[r.meeting].Dir == dir {
			return id
		}
	}
	return -1
}

// selectDir highlights the meeting in dir if it is in the list, without
// reloading it when it is already the one shown.
func (v *view) selectDir(dir string) bool {
	if dir == "" {
		return false
	}
	id := v.rowOf(dir)
	if id < 0 {
		return false
	}
	if v.selected && v.current.Dir == dir {
		// Already showing: only move the highlight, which OnSelected would
		// otherwise turn into a full reload.
		onSelected := v.list.OnSelected
		v.list.OnSelected = nil
		v.list.Select(id)
		v.list.OnSelected = onSelected
		return true
	}
	v.list.Select(id)
	return true
}

func (v *view) selectFirst() {
	for id, r := range v.rows {
		if r.meeting >= 0 {
			v.list.Select(id)
			return
		}
	}
}

func (v *view) showEmpty(text string) {
	v.empty.SetText(text)
	v.empty.Show()
	if len(v.all) == 0 {
		v.selected = false
		v.detail.Hide()
		v.placeholder.Show()
	}
}

// show puts one meeting in the right-hand pane.
func (v *view) show(m meetings.Meeting) {
	changed := !v.selected || v.current.Dir != m.Dir
	v.current, v.selected = m, true
	v.placeholder.Hide()
	v.detail.Show()

	v.showHeader(m)
	v.showSummary(m)
	v.showTranscript(m)
	v.showDetails(m)
	if changed {
		v.clearAnswer()
		v.showHistory(m)
		v.setStatus("")
	}
	v.setAsking(v.question.asking != "")
}

func (v *view) showHeader(m meetings.Meeting) {
	v.title.SetText(m.Describe())
	parts := []string{m.Started.Format("Monday 2 January, 15:04")}
	info, err := m.Details()
	if err == nil {
		if d := info.Duration.Duration(); d > 0 {
			parts = append(parts, meetings.Length(d))
		}
	}
	if m.Headline != "" && m.Title != "" && m.Title != "Meeting" {
		parts = append(parts, "recorded as “"+m.Title+"”")
	}
	v.subtitle.SetText(strings.Join(parts, " · "))

	// Who was there, in the colours the transcript uses for them.
	v.people.Objects = nil
	if err == nil {
		for _, p := range info.Participants {
			v.people.Add(chip(p))
		}
	}
	if len(v.people.Objects) == 0 {
		v.people.Hide()
	} else {
		v.people.Show()
	}
	v.people.Refresh()
}

// --- helpers -------------------------------------------------------------------

// setStatus puts a line in the footer: what just happened, since a copy or a
// save is otherwise invisible.
func (v *view) setStatus(text string) { v.status.SetText(text) }

// copyText copies one block of Markdown and says what went to the clipboard.
func (v *view) copyText(text, said string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	v.app.Clipboard().SetContent(text)
	v.setStatus(said)
}

func (v *view) openFolder() {
	if !v.selected {
		return
	}
	u, err := url.Parse(storage.NewFileURI(v.current.Dir).String())
	if err == nil {
		err = v.app.OpenURL(u)
	}
	if err != nil {
		v.setStatus("Couldn't open the folder: " + err.Error())
	}
}
