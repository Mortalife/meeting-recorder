package trayui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"meeting-recorder/internal/app"
	"meeting-recorder/internal/recorder"
	"meeting-recorder/internal/summary"
)

func saved() recorder.Result {
	return recorder.Result{Dir: "/m/x", TranscriptPath: "/m/x/transcript.md", Duration: 32 * time.Minute, Lines: 120, Speakers: 3}
}

func TestDescribeProcessed(t *testing.T) {
	cases := []struct {
		name  string
		p     app.Processed
		title string
		body  string
		menu  string
	}{
		{"lost", app.Processed{StopErr: errors.New("disk full")}, "could not be saved", "disk full", ""},
		{"saved", app.Processed{Result: saved()}, "Meeting saved", "32 min · 120 lines · 3 speakers", "saved"},
		{"failed", app.Processed{Result: saved(), Summarised: true, SummaryErr: errors.New("401 invalid key")},
			"summary failed", "401 invalid key", "retry"},
		{"ready", app.Processed{Result: saved(), Summarised: true, Summary: summary.Result{Headline: "Pricing agreed"}},
			"summary ready", "Pricing agreed", "summary ready"},
		{"warned", app.Processed{Result: saved(), StopErr: errors.New("dropped 2s of audio")},
			"Meeting saved", "Note: dropped 2s", "saved"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := describeProcessed(c.p)
			if !strings.Contains(got.note.Title, c.title) {
				t.Errorf("title = %q, want %q", got.note.Title, c.title)
			}
			if !strings.Contains(got.note.Body, c.body) {
				t.Errorf("body = %q, want %q", got.note.Body, c.body)
			}
			if !strings.Contains(got.menu, c.menu) {
				t.Errorf("menu = %q, want %q", got.menu, c.menu)
			}
		})
	}
}

func TestShortenLimitsLength(t *testing.T) {
	if got := []rune(shorten(strings.Repeat("x ", 500))); len(got) > noteLimit {
		t.Errorf("shortened to %d runes", len(got))
	}
}
