package ask

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
)

// meeting writes a session folder holding one transcript and returns it.
func meeting(t *testing.T, transcript string) meetings.Meeting {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "2026-08-25 1430 Pricing call")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, meetings.TranscriptFile), []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := meetings.Latest(root)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// endpoint stands in for the chat completions server, capturing what was sent.
func endpoint(t *testing.T, reply string, sent *[]map[string]string) settings.Settings {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []map[string]string `json:"messages"`
		}
		json.Unmarshal(body, &req)
		if sent != nil {
			*sent = req.Messages
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": reply}}},
		})
	}))
	t.Cleanup(srv.Close)

	var cfg settings.Settings
	cfg.LLM = settings.LLM{BaseURL: srv.URL, Model: "test-model"}
	return cfg
}

func TestAnswerSendsTranscriptAndQuestion(t *testing.T) {
	var sent []map[string]string
	cfg := endpoint(t, "You agreed on £20 a seat.", &sent)
	m := meeting(t, "You [00:00]\nLet's say twenty pounds a seat.")

	answer, err := Answer(context.Background(), cfg, m, "  What did we decide about pricing?  ")
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if answer != "You agreed on £20 a seat." {
		t.Errorf("answer = %q", answer)
	}

	if len(sent) != 2 {
		t.Fatalf("sent %d messages, want a system and a user turn", len(sent))
	}
	if sent[0]["content"] != settings.DefaultAskPrompt {
		t.Error("the system turn is not the default ask prompt")
	}
	if !strings.Contains(sent[1]["content"], "twenty pounds a seat") {
		t.Error("the transcript was not sent")
	}
	if !strings.HasSuffix(sent[1]["content"], "What did we decide about pricing?") {
		t.Errorf("user turn = %q, want the trimmed question last", sent[1]["content"])
	}
}

// The summary prompt asks for a four-section report, which is the wrong shape
// for a one-line question, so asking must not reach for it.
func TestAnswerUsesTheAskPromptNotTheSummaryPrompt(t *testing.T) {
	var sent []map[string]string
	cfg := endpoint(t, "ok", &sent)
	cfg.Summary.Prompt = "SUMMARY PROMPT"
	cfg.Ask.Prompt = "ASK PROMPT"

	if _, err := Answer(context.Background(), cfg, meeting(t, "words"), "when?"); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if sent[0]["content"] != "ASK PROMPT" {
		t.Errorf("system turn = %q, want the ask prompt", sent[0]["content"])
	}
}

func TestAnswerLogsTheExchange(t *testing.T) {
	cfg := endpoint(t, "You agreed on £20 a seat.", nil)
	m := meeting(t, "You [00:00]\nTwenty pounds a seat.")

	if _, err := Answer(context.Background(), cfg, m, "What was the price?"); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if _, err := Answer(context.Background(), cfg, m, "Who agreed to it?"); err != nil {
		t.Fatalf("second Answer: %v", err)
	}

	data, err := os.ReadFile(m.Path(QuestionsFile))
	if err != nil {
		t.Fatalf("read %s: %v", QuestionsFile, err)
	}
	log := string(data)

	if !strings.HasPrefix(log, "# Questions about Pricing call\n") {
		t.Errorf("log does not open with a heading naming the meeting: %q", log)
	}
	if strings.Count(log, "# Questions about") != 1 {
		t.Error("the heading was repeated on the second question")
	}
	for _, want := range []string{"What was the price?", "Who agreed to it?", "You agreed on £20 a seat.", "test-model"} {
		if !strings.Contains(log, want) {
			t.Errorf("log does not record %q", want)
		}
	}
	if strings.Index(log, "What was the price?") > strings.Index(log, "Who agreed to it?") {
		t.Error("the second question was not appended after the first")
	}
}

func TestAnswerRejectsBlankQuestions(t *testing.T) {
	cfg := endpoint(t, "unused", nil)
	if _, err := Answer(context.Background(), cfg, meeting(t, "words"), "   \n "); err == nil {
		t.Fatal("Answer accepted a blank question")
	}
}

func TestAnswerReportsAnUnreadableTranscript(t *testing.T) {
	cfg := endpoint(t, "unused", nil)
	absent := meetings.Meeting{Dir: t.TempDir(), Title: "Gone"}

	if _, err := Answer(context.Background(), cfg, absent, "what happened?"); err == nil {
		t.Fatal("Answer succeeded with no transcript to read")
	}
}

// A read-only folder must cost the user the log, never the answer they waited
// for and paid for.
func TestAnswerSurvivesAnUnwritableLog(t *testing.T) {
	cfg := endpoint(t, "You agreed on £20 a seat.", nil)
	m := meeting(t, "words")

	if err := os.Chmod(m.Dir, 0o555); err != nil {
		t.Skipf("cannot make the folder read-only: %v", err)
	}
	t.Cleanup(func() { os.Chmod(m.Dir, 0o755) })
	if _, err := os.OpenFile(m.Path(QuestionsFile), os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		t.Skip("this filesystem ignores directory permissions")
	}

	answer, err := Answer(context.Background(), cfg, m, "What was the price?")
	if answer != "You agreed on £20 a seat." {
		t.Errorf("answer = %q, want the reply despite the log failing", answer)
	}
	if err == nil {
		t.Error("the failure to log went unreported")
	}
}

// The question window shows earlier exchanges, so History must return what
// Answer logged -- and must not treat a meeting nobody has asked about as a
// failure.
func TestHistoryReturnsWhatWasLogged(t *testing.T) {
	m := meeting(t, "Alice: we settled on 40 a seat.")

	past, err := History(m)
	if err != nil {
		t.Fatalf("History on a fresh meeting: %v", err)
	}
	if past != "" {
		t.Errorf("History = %q, want empty for a meeting with no questions", past)
	}

	cfg := endpoint(t, "Forty a seat.", nil)
	if _, err := Answer(context.Background(), cfg, m, "what did we decide about pricing?"); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	past, err = History(m)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	for _, want := range []string{"what did we decide about pricing?", "Forty a seat."} {
		if !strings.Contains(past, want) {
			t.Errorf("History does not contain %q:\n%s", want, past)
		}
	}
}

// The question window puts a copy button beside each earlier exchange, so
// Exchanges must split the log the way record writes it -- including when an
// answer contains headings of its own.
func TestExchangesSplitsTheLogByQuestion(t *testing.T) {
	log := strings.Join([]string{
		"# Questions about Standup",
		"",
		"## What did we decide about pricing?",
		"",
		"_Asked 1 Jan 2026, 09:00._",
		"",
		"Nothing was decided.",
		"",
		"## Who is on call?",
		"",
		"### Rota",
		"",
		"Sam.",
		"",
	}, "\n")

	found := Exchanges(log)
	if len(found) != 2 {
		t.Fatalf("Exchanges returned %d exchanges, want 2:\n%#v", len(found), found)
	}
	if found[0].Question != "What did we decide about pricing?" {
		t.Errorf("first question = %q", found[0].Question)
	}
	if !strings.Contains(found[0].Markdown, "Nothing was decided.") {
		t.Errorf("first exchange lost its answer:\n%s", found[0].Markdown)
	}
	if strings.Contains(found[0].Markdown, "Who is on call?") {
		t.Errorf("first exchange ran into the second:\n%s", found[0].Markdown)
	}
	if !strings.Contains(found[1].Markdown, "### Rota") {
		t.Errorf("a heading inside an answer split the exchange:\n%s", found[1].Markdown)
	}
	if strings.Contains(found[0].Markdown, "# Questions about") {
		t.Errorf("the file title was kept:\n%s", found[0].Markdown)
	}
}

// A meeting nobody has asked about has no exchanges, and that is not an error.
func TestExchangesOfAnEmptyLog(t *testing.T) {
	if found := Exchanges(""); len(found) != 0 {
		t.Errorf("Exchanges(\"\") = %#v, want none", found)
	}
}
