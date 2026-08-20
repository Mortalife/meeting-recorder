package recorder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"meeting-recorder/internal/audio"
)

func render(t *testing.T, lines []Line) string {
	t.Helper()
	w, err := newTranscriptWriter(Options{OutputDir: t.TempDir(), Title: "Standup"})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		if err := w.append(line); err != nil {
			t.Fatal(err)
		}
	}
	path, err := w.finish(lines, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTranscriptOrdersByStartTime(t *testing.T) {
	// Two sources finishing out of order is the normal case: a long mic
	// utterance can be recognised after a short system one that came later.
	got := render(t, []Line{
		{Source: audio.SourceSystem, Start: 30 * time.Second, Text: "Second."},
		{Source: audio.SourceMic, Start: 5 * time.Second, Text: "First."},
	})

	first := strings.Index(got, "First.")
	second := strings.Index(got, "Second.")
	if first < 0 || second < 0 {
		t.Fatalf("both utterances should appear:\n%s", got)
	}
	if first > second {
		t.Errorf("utterances are out of chronological order:\n%s", got)
	}
}

func TestTranscriptMergesAdjacentSameSpeaker(t *testing.T) {
	got := render(t, []Line{
		{Source: audio.SourceMic, Start: 5 * time.Second, Text: "One."},
		{Source: audio.SourceMic, Start: 9 * time.Second, Text: "Two."},
	})
	if n := strings.Count(got, "**You**"); n != 1 {
		t.Errorf("got %d speaker headings, want the two lines merged into 1:\n%s", n, got)
	}
}

func TestTranscriptBreaksBlockAfterLongPause(t *testing.T) {
	got := render(t, []Line{
		{Source: audio.SourceMic, Start: 5 * time.Second, Text: "Before the pause."},
		{Source: audio.SourceMic, Start: 5*time.Minute + 5*time.Second, Text: "After the pause."},
	})
	if n := strings.Count(got, "**You**"); n != 2 {
		t.Errorf("got %d speaker headings, want a fresh timestamp after the gap:\n%s", n, got)
	}
}

func TestTranscriptLabelsBothSources(t *testing.T) {
	got := render(t, []Line{
		{Source: audio.SourceMic, Start: time.Second, Text: "Mine."},
		{Source: audio.SourceSystem, Start: 2 * time.Second, Text: "Theirs."},
	})
	for _, want := range []string{"**You**", "**Others**"} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript is missing %s:\n%s", want, got)
		}
	}
}

func TestTranscriptHandlesNoSpeech(t *testing.T) {
	got := render(t, nil)
	if !strings.Contains(got, "No speech") {
		t.Errorf("expected an explicit empty-transcript note:\n%s", got)
	}
}

func TestSanitiseStripsPathAndReservedCharacters(t *testing.T) {
	cases := map[string]string{
		"Weekly 1:1 with Sam": "Weekly 1-1 with Sam",
		"a/b\\c":              "a-b-c",
		"":                    "Meeting",
		"   ":                 "Meeting",
		"...":                 "Meeting",
	}
	for in, want := range cases {
		if got := sanitise(in); got != want {
			t.Errorf("sanitise(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFormatClockAddsHoursOnlyWhenNeeded(t *testing.T) {
	cases := map[time.Duration]string{
		42 * time.Second:                          "00:42",
		9*time.Minute + 5*time.Second:             "09:05",
		time.Hour + 2*time.Minute + 3*time.Second: "1:02:03",
	}
	for in, want := range cases {
		if got := formatClock(in); got != want {
			t.Errorf("formatClock(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestDiarisedLinesGetSpeakerNames(t *testing.T) {
	got := render(t, []Line{
		{Source: audio.SourceMic, Start: time.Second, End: 2 * time.Second, Text: "Mine."},
		{Source: audio.SourceSystem, Start: 3 * time.Second, End: 4 * time.Second, Speaker: 1, Text: "Hers."},
		{Source: audio.SourceSystem, Start: 5 * time.Second, End: 6 * time.Second, Speaker: 2, Text: "Theirs."},
	})

	for _, want := range []string{"**You**", "**Speaker 1**", "**Speaker 2**"} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript is missing %s:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "Speakers identified") {
		t.Errorf("transcript is missing the speaker summary:\n%s", got)
	}
}

// A system line diarisation could not attribute must fall back to the generic
// source label rather than being credited to a speaker who did not say it.
func TestUnattributedSystemLineStaysGeneric(t *testing.T) {
	got := render(t, []Line{
		{Source: audio.SourceSystem, Start: time.Second, End: 2 * time.Second, Text: "Nobody knows."},
	})

	if !strings.Contains(got, "**Others**") {
		t.Errorf("transcript should label the line Others:\n%s", got)
	}
	if strings.Contains(got, "Speaker") {
		t.Errorf("transcript should not mention a speaker:\n%s", got)
	}
}

// The live log is written before diarisation has attributed anyone, so it is
// rewritten at the end. Check the finished file carries the speaker names and
// the utterance end times.
func TestLogIsRewrittenWithSpeakers(t *testing.T) {
	dir := t.TempDir()
	w, err := newTranscriptWriter(Options{OutputDir: dir, Title: "Standup"})
	if err != nil {
		t.Fatal(err)
	}

	live := Line{Source: audio.SourceSystem, Start: time.Second, End: 3 * time.Second, Text: "Hello."}
	if err := w.append(live); err != nil {
		t.Fatal(err)
	}

	// What the log looked like mid-meeting: no speaker known yet.
	data, err := os.ReadFile(filepath.Join(w.dir, "transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"speaker":"Others"`) {
		t.Errorf("live log should say Others before attribution:\n%s", data)
	}

	attributed := live
	attributed.Speaker = 2
	if _, err := w.finish([]Line{attributed}, time.Minute); err != nil {
		t.Fatal(err)
	}

	data, err = os.ReadFile(filepath.Join(w.dir, "transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"speaker":"Speaker 2"`, `"end_seconds":3`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("rewritten log is missing %s:\n%s", want, data)
		}
	}
}
