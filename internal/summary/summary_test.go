package summary

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
)

// meeting makes a session folder holding a transcript.
func meeting(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "2026-08-25 1430 Meeting")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, meetings.TranscriptFile), []byte("**You** _[00:00]_\nShip it on Friday.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// endpoint answers every request with reply, or fails with status when it is
// not 200. It counts requests so a test can tell a summary from a headline.
func endpoint(t *testing.T, status int, replies ...string) (settings.Settings, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1)) - 1
		if status != http.StatusOK {
			http.Error(w, `{"error":{"message":"invalid api key"}}`, status)
			return
		}
		reply := replies[min(n, len(replies)-1)]
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": reply}}},
		})
	}))
	t.Cleanup(srv.Close)
	var cfg settings.Settings
	cfg.LLM = settings.LLM{BaseURL: srv.URL, Model: "test-model", TimeoutSeconds: 5}
	return cfg, &calls
}

func status(t *testing.T, dir string) meetings.SummaryStatus {
	t.Helper()
	info, err := meetings.ReadInfo(dir)
	if err != nil {
		t.Fatalf("ReadInfo: %v", err)
	}
	return info.Summary
}

func TestWriteRecordsSuccess(t *testing.T) {
	dir := meeting(t)
	cfg, _ := endpoint(t, http.StatusOK, "## Summary\nShipping Friday.", "Release date agreed")

	started := false
	res, err := Write(t.Context(), cfg, dir, func() { started = true })
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !started {
		t.Error("started was never called")
	}
	if res.Headline != "Release date agreed" {
		t.Errorf("Headline = %q", res.Headline)
	}
	got := status(t, dir)
	if got.State != meetings.SummaryDone || got.Model != "test-model" {
		t.Errorf("status = %+v, want done by test-model", got)
	}
	body, err := meetings.Meeting{Dir: dir}.ReadSummary()
	if err != nil || !strings.Contains(body, "Shipping Friday.") {
		t.Errorf("summary body = %q, %v", body, err)
	}
}

// The whole point of recording a failure is that the meetings window can say
// why, long after the tray's notice has gone.
func TestWriteRecordsFailure(t *testing.T) {
	dir := meeting(t)
	cfg, _ := endpoint(t, http.StatusUnauthorized)

	if _, err := Write(t.Context(), cfg, dir, nil); err == nil {
		t.Fatal("Write succeeded against a failing endpoint")
	}
	got := status(t, dir)
	if got.State != meetings.SummaryFailed {
		t.Fatalf("state = %q, want failed", got.State)
	}
	if !strings.Contains(got.Error, "invalid api key") {
		t.Errorf("error = %q, want the endpoint's reason", got.Error)
	}
}

// A retry that fails must not cost the user the summary they already had.
func TestFailedRetryKeepsEarlierSummary(t *testing.T) {
	dir := meeting(t)
	good, _ := endpoint(t, http.StatusOK, "## Summary\nFirst attempt.", "Headline")
	if _, err := Write(t.Context(), good, dir, nil); err != nil {
		t.Fatal(err)
	}

	bad, _ := endpoint(t, http.StatusInternalServerError)
	if _, err := Write(t.Context(), bad, dir, nil); err == nil {
		t.Fatal("Write succeeded against a failing endpoint")
	}

	body, _ := meetings.Meeting{Dir: dir}.ReadSummary()
	if !strings.Contains(body, "First attempt.") {
		t.Errorf("the earlier summary was lost: %q", body)
	}
	if status(t, dir).State != meetings.SummaryFailed {
		t.Error("the failed retry was not recorded")
	}
}

// Summarising must keep what the recorder wrote about the meeting.
func TestWritePreservesMeetingFacts(t *testing.T) {
	dir := meeting(t)
	if err := meetings.WriteInfo(dir, meetings.Info{Utterances: 7, Participants: []string{"You", "Speaker 1"}}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := endpoint(t, http.StatusOK, "## Summary", "Headline")
	if _, err := Write(t.Context(), cfg, dir, nil); err != nil {
		t.Fatal(err)
	}
	info, _ := meetings.ReadInfo(dir)
	if info.Utterances != 7 || len(info.Participants) != 2 {
		t.Errorf("facts lost: %+v", info)
	}
}

// Two windows -- or the tray and a window -- must not summarise the same
// meeting at once.
func TestWriteRefusesWhileAnotherIsRunning(t *testing.T) {
	dir := meeting(t)
	if err := meetings.SetSummaryStatus(dir, meetings.SummaryStatus{State: meetings.SummaryRunning}); err != nil {
		t.Fatal(err)
	}
	cfg, calls := endpoint(t, http.StatusOK, "x")
	if _, err := Write(t.Context(), cfg, dir, nil); err != ErrBusy {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if calls.Load() != 0 {
		t.Error("a busy meeting was sent to the endpoint anyway")
	}
}

// A "running" left behind by a process that died must not block a retry
// forever.
func TestStaleRunningDoesNotBlock(t *testing.T) {
	dir := meeting(t)
	if err := meetings.SetSummaryStatus(dir, meetings.SummaryStatus{
		State:   meetings.SummaryRunning,
		Updated: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := endpoint(t, http.StatusOK, "## Summary", "Headline")
	if _, err := Write(t.Context(), cfg, dir, nil); err != nil {
		t.Fatalf("Write: %v", err)
	}
}
