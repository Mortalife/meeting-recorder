package app

import (
	"strings"
	"testing"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/recorder"
	"meeting-recorder/internal/settings"
)

func emptyResult() recorder.Result { return recorder.Result{} }

// The tray reads Summarising off the status, so a flag that never reaches
// Status is a summary running with no sign of it anywhere.
func TestSetSummarisingReachesStatus(t *testing.T) {
	a := &App{state: StateReady, detail: "Ready"}

	if a.Status().Summarising {
		t.Fatal("a fresh app reports that it is summarising")
	}

	a.setSummarising(true)
	if !a.Status().Summarising {
		t.Error("Summarising did not reach Status")
	}

	a.setSummarising(false)
	if a.Status().Summarising {
		t.Error("Summarising stayed set after the summary finished")
	}
}

// Every change must push a status to the UI, or the tray only notices the next
// time something else happens to emit.
func TestSetSummarisingEmitsStatus(t *testing.T) {
	a := &App{state: StateReady}

	var got []bool
	a.OnStatus(func(s Status) { got = append(got, s.Summarising) })

	a.setSummarising(true)
	a.setSummarising(false)

	if len(got) != 2 || !got[0] || got[1] {
		t.Errorf("emitted %v, want one true then one false", got)
	}
}

// Summarising must not masquerade as a state: a new meeting can start while
// the last one is still being written up.
func TestSummarisingLeavesStateReady(t *testing.T) {
	a := &App{state: StateReady}
	a.setSummarising(true)

	if s := a.Status(); s.State != StateReady {
		t.Errorf("State = %v, want StateReady while summarising", s.State)
	}
}

func TestSummaryEnabledFollowsSettings(t *testing.T) {
	a := &App{}
	if a.SummaryEnabled() {
		t.Error("summarisation is on by default")
	}

	a.settings.Summary.Enabled = true
	if !a.SummaryEnabled() {
		t.Error("SummaryEnabled did not follow the setting")
	}
}

func TestSummariseRejectsRecordingWithNoTranscript(t *testing.T) {
	a := &App{}
	if _, err := a.Summarise(t.Context(), emptyResult()); err == nil {
		t.Fatal("Summarise accepted a recording with no transcript")
	}
	if a.Status().Summarising {
		t.Error("a rejected summary left the status stuck on summarising")
	}
}

// The document records which model wrote it: a summary is a second-hand
// account, and later it matters what produced it.
func TestSummaryDocumentRecordsProvenance(t *testing.T) {
	endpoint := settings.LLM{Model: "llama3.1", BaseURL: "http://localhost:11434/v1"}
	doc := summaryDocument(endpoint, "## Summary\nIt went well.", "")

	if !strings.HasPrefix(doc, "## Summary\nIt went well.") {
		t.Error("the model's reply is not at the top of the document")
	}
	for _, want := range []string{"llama3.1", "http://localhost:11434/v1"} {
		if !strings.Contains(doc, want) {
			t.Errorf("document does not record %q", want)
		}
	}
	if !strings.HasSuffix(doc, "\n") {
		t.Error("document does not end with a newline")
	}
}

// The meeting list is built from the headline, so a summary written with one
// must carry it where internal/meetings looks for it.
func TestSummaryDocumentCarriesHeadline(t *testing.T) {
	endpoint := settings.LLM{Model: "llama3.1", BaseURL: "http://localhost:11434/v1"}
	doc := summaryDocument(endpoint, "## Summary\nIt went well.", "Pricing agreed for the Q4 launch")

	if got := meetings.Headline(doc); got != "Pricing agreed for the Q4 launch" {
		t.Errorf("Headline(doc) = %q, want the headline written into it", got)
	}
	if !strings.Contains(doc, "## Summary\nIt went well.") {
		t.Error("the front matter displaced the summary itself")
	}
}

// A model that would not produce a headline must still produce a readable
// summary: the list falls back to the meeting title, which is no worse than
// before headlines existed.
func TestSummaryDocumentWithoutHeadlineHasNoFrontMatter(t *testing.T) {
	doc := summaryDocument(settings.LLM{Model: "m", BaseURL: "u"}, "## Summary", "")

	if strings.HasPrefix(doc, "---") {
		t.Error("an empty headline still wrote a front matter block")
	}
}
