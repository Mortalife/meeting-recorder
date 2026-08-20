package summarise

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testConfig(url string) Config {
	return Config{BaseURL: url, Model: "test-model", Prompt: "summarise", Timeout: 5 * time.Second}
}

func TestSummariseSendsPromptAndTranscript(t *testing.T) {
	var got chatRequest
	var auth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q, want /v1/chat/completions", r.URL.Path)
		}
		auth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"  ## Summary\nIt went well.  "}}]}`)
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL + "/v1")
	cfg.APIKey = "sk-secret"
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	out, err := c.Summarise(context.Background(), "Alice: hello")
	if err != nil {
		t.Fatalf("Summarise: %v", err)
	}
	if out != "## Summary\nIt went well." {
		t.Errorf("summary = %q, want the trimmed content", out)
	}
	if auth != "Bearer sk-secret" {
		t.Errorf("Authorization = %q, want a bearer token", auth)
	}
	if got.Model != "test-model" || got.Stream {
		t.Errorf("request = %+v, want model test-model and stream false", got)
	}
	if len(got.Messages) != 2 ||
		got.Messages[0].Role != "system" || got.Messages[0].Content != "summarise" ||
		got.Messages[1].Role != "user" || got.Messages[1].Content != "Alice: hello" {
		t.Errorf("messages = %+v, want the prompt then the transcript", got.Messages)
	}
}

// A local server that authenticates nothing must not receive an empty bearer
// token, which some of them reject outright.
func TestSummariseOmitsEmptyAPIKey(t *testing.T) {
	seen := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, seen = r.Header["Authorization"]
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()

	c, _ := New(testConfig(srv.URL))
	if _, err := c.Summarise(context.Background(), "hi"); err != nil {
		t.Fatalf("Summarise: %v", err)
	}
	if seen {
		t.Error("Authorization header was sent despite no API key")
	}
}

func TestSummariseReportsServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"Incorrect API key provided"}}`)
	}))
	defer srv.Close()

	c, _ := New(testConfig(srv.URL))
	_, err := c.Summarise(context.Background(), "hi")
	if err == nil {
		t.Fatal("Summarise succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "Incorrect API key provided") {
		t.Errorf("error = %v, want the server's explanation", err)
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error = %v, want the status code", err)
	}
}

// A proxy or a wrong URL answers with HTML. The status must still surface.
func TestSummariseReportsNonJSONFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		io.WriteString(w, "<html>Bad Gateway</html>")
	}))
	defer srv.Close()

	c, _ := New(testConfig(srv.URL))
	_, err := c.Summarise(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("error = %v, want the 502 status", err)
	}
}

func TestSummariseRejectsEmptyChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[]}`)
	}))
	defer srv.Close()

	c, _ := New(testConfig(srv.URL))
	if _, err := c.Summarise(context.Background(), "hi"); err == nil {
		t.Fatal("Summarise succeeded on an empty choices list")
	}
}

func TestNewRequiresEndpointAndModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{"no endpoint", Config{Model: "m"}},
		{"no model", Config{BaseURL: "http://x"}},
		{"blank endpoint", Config{BaseURL: "   ", Model: "m"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(tc.cfg); !errors.Is(err, ErrNotConfigured) {
				t.Errorf("New err = %v, want ErrNotConfigured", err)
			}
		})
	}
}

func TestEndpointJoinsBaseURL(t *testing.T) {
	for _, tc := range []struct{ base, want string }{
		{"https://api.openai.com/v1", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1/", "https://api.openai.com/v1/chat/completions"},
		{"  http://localhost:11434/v1//  ", "http://localhost:11434/v1/chat/completions"},
	} {
		c, err := New(Config{BaseURL: tc.base, Model: "m"})
		if err != nil {
			t.Fatalf("New(%q): %v", tc.base, err)
		}
		if got := c.Endpoint(); got != tc.want {
			t.Errorf("Endpoint(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
}

// Trimming must keep the end of the meeting, where the decisions are.
func TestClampKeepsHeadAndTail(t *testing.T) {
	text := strings.Repeat("a", 100) + "DECISION"
	got := clamp(text, 60)

	if []rune(got)[0] != 'a' {
		t.Error("clamp dropped the start of the transcript")
	}
	if !strings.HasSuffix(got, "DECISION") {
		t.Errorf("clamp dropped the end of the transcript: %q", got)
	}
	if !strings.Contains(got, "omitted") {
		t.Error("clamp did not say that it trimmed the transcript")
	}
	if short := clamp("unchanged", 60); short != "unchanged" {
		t.Errorf("clamp shortened a text that fits: %q", short)
	}
}

func TestSummariseRejectsEmptyTranscript(t *testing.T) {
	c, _ := New(testConfig("http://127.0.0.1:0"))
	if _, err := c.Summarise(context.Background(), "   \n "); err == nil {
		t.Fatal("Summarise accepted an empty transcript")
	}
}
