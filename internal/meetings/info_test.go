package meetings

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestInfoRoundTrips(t *testing.T) {
	dir := t.TempDir()
	want := Info{
		Title:        "Pricing",
		Started:      time.Date(2026, 8, 25, 14, 30, 0, 0, time.UTC),
		Duration:     Seconds(1920),
		Utterances:   42,
		Participants: []string{"You", "Speaker 1", "Speaker 2"},
		Diarised:     true,
	}
	if err := WriteInfo(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadInfo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Estimated {
		t.Error("a written record claims to be an estimate")
	}
	if got.Utterances != 42 || !slices.Equal(got.Participants, want.Participants) || got.Duration.Duration() != 32*time.Minute {
		t.Errorf("got %+v", got)
	}
}

// Meetings from before meeting.json still have a log, and the window should
// say something about them rather than nothing.
func TestInfoFallsBackToLog(t *testing.T) {
	dir := t.TempDir()
	log := `{"start_seconds":0,"end_seconds":3,"speaker":"Speaker 2","text":"hi"}
{"start_seconds":3,"end_seconds":5,"speaker":"You","text":"hello"}
not json
{"start_seconds":6,"end_seconds":90.5,"speaker":"Speaker 1","text":"agenda"}
{"start_seconds":91,"end_seconds":92,"speaker":"You","text":"ok"}
`
	if err := os.WriteFile(filepath.Join(dir, logFile), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadInfo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Estimated {
		t.Error("a reconstruction claims to be a record")
	}
	if got.Utterances != 4 {
		t.Errorf("Utterances = %d, want 4", got.Utterances)
	}
	if want := []string{"You", "Speaker 1", "Speaker 2"}; !slices.Equal(got.Participants, want) {
		t.Errorf("Participants = %v, want %v", got.Participants, want)
	}
	if got.Duration != 92 {
		t.Errorf("Duration = %v, want 92", got.Duration)
	}
}

func TestSetSummaryStatusKeepsFacts(t *testing.T) {
	dir := t.TempDir()
	if err := WriteInfo(dir, Info{Utterances: 3}); err != nil {
		t.Fatal(err)
	}
	if err := SetSummaryStatus(dir, SummaryStatus{State: SummaryFailed, Error: "boom"}); err != nil {
		t.Fatal(err)
	}
	got, _ := ReadInfo(dir)
	if got.Utterances != 3 || got.Summary.State != SummaryFailed || got.Summary.Updated.IsZero() {
		t.Errorf("got %+v", got)
	}
}

// List reads the status so the meeting history can flag a failure without
// opening each meeting.
func TestListCarriesSummaryStatus(t *testing.T) {
	root := t.TempDir()
	dir := write(t, root, "2026-08-25 1430 Pricing", "hello", false)
	if err := SetSummaryStatus(dir, SummaryStatus{State: SummaryFailed, Error: "timeout"}); err != nil {
		t.Fatal(err)
	}
	all, err := List(root)
	if err != nil {
		t.Fatal(err)
	}
	if all[0].Summary.State != SummaryFailed || all[0].Summary.Error != "timeout" {
		t.Errorf("Summary = %+v", all[0].Summary)
	}
}

func TestBusy(t *testing.T) {
	now := time.Now()
	timeout := 5 * time.Minute
	if !(SummaryStatus{State: SummaryRunning, Updated: now.Add(-time.Minute)}).Busy(now, timeout) {
		t.Error("a fresh running status is not busy")
	}
	if (SummaryStatus{State: SummaryRunning, Updated: now.Add(-time.Hour)}).Busy(now, timeout) {
		t.Error("an hour-old running status is still busy")
	}
	if (SummaryStatus{State: SummaryFailed, Updated: now}).Busy(now, timeout) {
		t.Error("a failure is busy")
	}
}

func TestBodyStripsFrontMatter(t *testing.T) {
	doc := FrontMatter("Pricing agreed") + "## Summary\nDone."
	if got := Body(doc); got != "## Summary\nDone." {
		t.Errorf("Body = %q", got)
	}
	for _, plain := range []string{"## Summary\n---\nafter a rule", "---\nnever closed"} {
		if got := Body(plain); got != plain {
			t.Errorf("Body(%q) = %q, want it unchanged", plain, got)
		}
	}
}

func TestLength(t *testing.T) {
	cases := map[time.Duration]string{
		45 * time.Second:                "45 sec",
		32*time.Minute + 10*time.Second: "32 min",
		time.Hour + 5*time.Minute:       "1 hr 5 min",
		2 * time.Hour:                   "2 hr",
	}
	for d, want := range cases {
		if got := Length(d); got != want {
			t.Errorf("Length(%v) = %q, want %q", d, got, want)
		}
	}
}

// An old meeting given a summary status keeps its facts -- and keeps saying
// they are estimates.
func TestStatusOnOldMeetingKeepsEstimate(t *testing.T) {
	dir := t.TempDir()
	log := `{"start_seconds":0,"end_seconds":60,"speaker":"You","text":"hi"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, logFile), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetSummaryStatus(dir, SummaryStatus{State: SummaryDone}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadInfo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Estimated || got.Utterances != 1 || got.Summary.State != SummaryDone {
		t.Errorf("got %+v", got)
	}
}
