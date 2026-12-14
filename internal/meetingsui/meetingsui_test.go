package meetingsui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/uitheme"
)

const transcript = "# Meeting\n\n**You** _[00:00]_\nShall we ship Friday?\n"

// fixture builds a recordings folder and a window over it: one meeting
// summarised, one whose summary failed, one never summarised.
func fixture(t *testing.T) (v *view, done, failed, none string) {
	t.Helper()
	root, cfgDir := t.TempDir(), t.TempDir()
	cfg := settings.Defaults()
	cfg.OutputDir = root
	if err := settings.Save(settings.Path(cfgDir), cfg); err != nil {
		t.Fatal(err)
	}
	mk := func(name string) string {
		d := filepath.Join(root, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, meetings.TranscriptFile), []byte(transcript), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	done = mk("2026-12-14 1000 Meeting")
	os.WriteFile(filepath.Join(done, meetings.SummaryFile), []byte(meetings.FrontMatter("Pricing agreed")+"## Summary\nShip Friday."), 0o644)
	meetings.WriteInfo(done, meetings.Info{Duration: 1920, Utterances: 1, Participants: []string{"You", "Speaker 1", "Speaker 2"},
		Summary: meetings.SummaryStatus{State: meetings.SummaryDone, Model: "m", Updated: time.Now()}})
	failed = mk("2026-12-13 1500 Standup")
	meetings.SetSummaryStatus(failed, meetings.SummaryStatus{State: meetings.SummaryFailed, Error: "401 invalid api key"})
	none = mk("2026-12-12 0900 Retro")

	a := test.NewApp()
	t.Cleanup(a.Quit)
	// The test driver's own theme has no fonts, and rich text needs them.
	a.Settings().SetTheme(uitheme.New())
	w := a.NewWindow("Meetings")
	v = newView(a, w, settings.Path(cfgDir))
	v.now = func() time.Time { return time.Date(2026, 12, 14, 17, 0, 0, 0, time.Local) }
	w.SetContent(v.build())
	w.Resize(fyne.NewSize(1080, 720))
	return v, done, failed, none
}

func TestOpensOnNewestMeeting(t *testing.T) {
	v, done, _, _ := fixture(t)
	v.reload("")
	if v.current.Dir != done {
		t.Fatalf("opened on %s, want the newest", v.current.Dir)
	}
	if v.title.Text != "Pricing agreed" {
		t.Errorf("title = %q, want the headline", v.title.Text)
	}
	if !v.summary.toolbar.Visible() || v.summary.resummarise.Disabled() || v.summary.empty.Visible() {
		t.Error("want the summary with an enabled Re-summarise, and no empty state")
	}
	if v.summary.callout.box.Visible() {
		t.Errorf("callout %q shown over a finished summary", v.summary.callout.title.Text)
	}
	if !strings.Contains(v.subtitle.Text, "32 min") {
		t.Errorf("subtitle = %q, want the length", v.subtitle.Text)
	}
	if n := len(v.people.Objects); n != 3 {
		t.Errorf("%d participant chips, want 3", n)
	}
}

// The meeting a notification names is the one the window opens on.
func TestOpensOnRequestedMeeting(t *testing.T) {
	v, _, failed, _ := fixture(t)
	v.reload(failed)
	if v.current.Dir != failed {
		t.Fatalf("opened on %s, want %s", v.current.Dir, failed)
	}
}

// A failed summary says why, and offers the retry prominently.
func TestFailedSummaryOffersRetry(t *testing.T) {
	v, _, failed, _ := fixture(t)
	v.reload(failed)
	c := v.summary.callout
	if !c.box.Visible() || !strings.Contains(c.body.Text, "401 invalid api key") {
		t.Errorf("callout = %q, want the failure reason", c.body.Text)
	}
	if !c.action.Visible() || c.action.Disabled() || c.action.Importance != widget.HighImportance {
		t.Errorf("action = %q, want a prominent, enabled retry", c.action.Text)
	}
}

// A summary in flight elsewhere -- the tray -- disables the button here.
func TestRunningSummaryDisablesButton(t *testing.T) {
	v, _, _, none := fixture(t)
	meetings.SetSummaryStatus(none, meetings.SummaryStatus{State: meetings.SummaryRunning, Model: "m"})
	v.reload(none)
	if !v.summary.start.Disabled() || v.summary.callout.action.Visible() {
		t.Error("a summarise button is offered while a summary is running")
	}
	if !strings.Contains(v.summary.callout.title.Text, "Summarising") {
		t.Errorf("callout = %q", v.summary.callout.title.Text)
	}
}

// A summary that finishes in the tray shows up without reopening the window.
func TestRefreshPicksUpFinishedSummary(t *testing.T) {
	v, _, _, none := fixture(t)
	v.reload(none)
	if !v.summary.empty.Visible() {
		t.Fatal("no empty state before summarising")
	}

	os.WriteFile(filepath.Join(none, meetings.SummaryFile), []byte(meetings.FrontMatter("Retro actions")+"## Summary\nDone."), 0o644)
	meetings.SetSummaryStatus(none, meetings.SummaryStatus{State: meetings.SummaryDone, Model: "m"})
	found, _ := meetings.List(v.root)
	v.refresh(found, fingerprint(found))

	if v.title.Text != "Retro actions" || !v.summary.toolbar.Visible() || v.summary.empty.Visible() {
		t.Errorf("after refresh: title %q, summary shown %t", v.title.Text, v.summary.toolbar.Visible())
	}
	if v.current.Dir != none {
		t.Error("refresh moved the selection")
	}
}

func TestFilterNarrowsList(t *testing.T) {
	v, _, _, _ := fixture(t)
	v.reload("")
	v.filter.SetText("standup")
	if len(v.shown) != 1 || v.shown[0].Title != "Standup" {
		t.Errorf("shown = %v", v.shown)
	}
	v.filter.SetText("pricing")
	if len(v.shown) != 1 {
		t.Errorf("filter does not match headlines: %d shown", len(v.shown))
	}
}

// After the window's own summary finishes it reloads; the meeting it then
// redraws must be the fresh one, not the copy from before the summary.
func TestReloadRefreshesSelectedMeeting(t *testing.T) {
	v, _, failed, _ := fixture(t)
	v.reload(failed)

	meetings.SetSummaryStatus(failed, meetings.SummaryStatus{State: meetings.SummaryDone, Model: "m"})
	v.reload("")
	if v.current.Summary.State != meetings.SummaryDone {
		t.Errorf("current summary state = %q after reload, want done", v.current.Summary.State)
	}
}

// Meetings are grouped under day headings, which are not selectable.
func TestListGroupsByDay(t *testing.T) {
	v, done, _, _ := fixture(t)
	v.reload("")
	var heads []string
	for _, r := range v.rows {
		if r.meeting < 0 {
			heads = append(heads, r.heading)
		}
	}
	if strings.Join(heads, ",") != "Today,Yesterday,Saturday" {
		t.Errorf("headings = %v", heads)
	}
	v.list.Select(0)
	if v.current.Dir != done {
		t.Error("selecting a heading changed the meeting")
	}
}

func TestParseTranscript(t *testing.T) {
	doc := "# Meeting\n\n---\n\n**You** _[00:00]_\nShall we\nship Friday?\n\n**Speaker 1** _[00:04]_\nYes.\n"
	turns := parseTranscript(doc)
	if len(turns) != 2 || turns[0].Text != "Shall we ship Friday?" || turns[1].Speaker != "Speaker 1" || turns[1].At != "00:04" {
		t.Errorf("turns = %+v", turns)
	}
	if parseTranscript("just some notes") != nil {
		t.Error("parsed a document with no turns")
	}
}

func TestWithoutFooter(t *testing.T) {
	doc := "## Summary\nShip.\n\n---\n_Summarised by `m` via x on y from the transcript in this folder._\n"
	if got := withoutFooter(doc); got != "## Summary\nShip." {
		t.Errorf("got %q", got)
	}
	if got := withoutFooter("a\n---\nb"); got != "a\n---\nb" {
		t.Errorf("stripped an ordinary rule: %q", got)
	}
}
