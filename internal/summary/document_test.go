package summary

import (
	"strings"
	"testing"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
)

// The document records which model wrote it: a summary is a second-hand
// account, and later it matters what produced it.
func TestSummaryDocumentRecordsProvenance(t *testing.T) {
	endpoint := settings.LLM{Model: "llama3.1", BaseURL: "http://localhost:11434/v1"}
	doc := Document(endpoint, "## Summary\nIt went well.", "")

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
	doc := Document(endpoint, "## Summary\nIt went well.", "Pricing agreed for the Q4 launch")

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
	doc := Document(settings.LLM{Model: "m", BaseURL: "u"}, "## Summary", "")

	if strings.HasPrefix(doc, "---") {
		t.Error("an empty headline still wrote a front matter block")
	}
}
