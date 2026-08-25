package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveLoadRoundTripsAISettings(t *testing.T) {
	path := Path(t.TempDir())

	want := Defaults()
	want.Diarise = true
	want.MicDevice = "Headset"
	want.LLM = LLM{
		BaseURL:        "http://localhost:11434/v1",
		Model:          "llama3.1",
		APIKey:         "sk-test",
		TimeoutSeconds: 90,
	}
	want.Summary = Summary{Enabled: true, Prompt: "be brief"}
	want.Ask = Ask{Prompt: "answer in one line"}

	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if got := Load(path); got != want {
		t.Errorf("Load = %+v, want %+v", got, want)
	}
}

// The file holds an API key, so it must not be world-readable.
func TestSaveWritesOwnerOnlyFile(t *testing.T) {
	if os.Getenv("GOOS") == "windows" {
		t.Skip("POSIX permissions do not apply")
	}
	path := Path(t.TempDir())
	if err := Save(path, Defaults()); err != nil {
		t.Fatalf("Save: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600 so the API key stays private", perm)
	}
}

// Overwriting must not widen the permissions of an existing file either.
func TestSaveTightensExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := Path(dir)
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := Save(path, Defaults()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, _ := os.Stat(path)
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
}

// A settings file written before summarisation existed must still load, with
// the feature off rather than half-configured.
func TestLoadOlderFileLeavesSummaryOff(t *testing.T) {
	path := Path(t.TempDir())
	old := `{"use_mic":true,"use_system":false,"save_audio":true,"mic_device":"Yeti"}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	got := Load(path)
	if got.MicDevice != "Yeti" || got.UseSystem {
		t.Errorf("Load = %+v, want the stored values", got)
	}
	if got.Summary.Enabled {
		t.Error("summarisation switched itself on for an older settings file")
	}
}

func TestLoadFallsBackToDefaults(t *testing.T) {
	dir := t.TempDir()

	if got := Load(Path(dir)); got != Defaults() {
		t.Errorf("Load(missing) = %+v, want defaults", got)
	}

	corrupt := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if got := Load(corrupt); got != Defaults() {
		t.Errorf("Load(corrupt) = %+v, want defaults", got)
	}
}

func TestResolvedFillsDefaults(t *testing.T) {
	got := LLM{}.Resolved()

	if got.BaseURL != DefaultBaseURL || got.Model != DefaultModel {
		t.Errorf("Resolved = %+v, want the default endpoint and model", got)
	}
	if got.TimeoutSeconds != DefaultTimeout {
		t.Errorf("TimeoutSeconds = %d, want %d", got.TimeoutSeconds, DefaultTimeout)
	}
}

func TestResolvedKeepsExplicitValues(t *testing.T) {
	in := LLM{BaseURL: "http://x/v1", Model: "m", TimeoutSeconds: 5}
	if got := in.Resolved(); got != in {
		t.Errorf("Resolved = %+v, want the values unchanged", got)
	}
}

// Summarising wants a report; a question wants an answer. Defaulting both to
// one prompt would make every question come back as a four-section summary.
func TestResolvedPromptsDifferByPurpose(t *testing.T) {
	if got := (Summary{}).ResolvedPrompt(); got != DefaultPrompt {
		t.Error("Summary did not supply the default summary prompt")
	}
	if got := (Ask{}).ResolvedPrompt(); got != DefaultAskPrompt {
		t.Error("Ask did not supply the default ask prompt")
	}
	if got := (Ask{Prompt: "mine"}).ResolvedPrompt(); got != "mine" {
		t.Errorf("ResolvedPrompt = %q, want the stored prompt", got)
	}
	if DefaultPrompt == DefaultAskPrompt {
		t.Error("summarising and asking share a prompt")
	}
}

// A key in the environment must win, so it need never be written to disk.
func TestResolvedPrefersEnvironmentKey(t *testing.T) {
	t.Setenv(APIKeyEnv, "sk-from-env")

	if got := (LLM{APIKey: "sk-from-file"}).Resolved(); got.APIKey != "sk-from-env" {
		t.Errorf("APIKey = %q, want the environment value", got.APIKey)
	}

	t.Setenv(APIKeyEnv, "")
	if got := (LLM{APIKey: "sk-from-file"}).Resolved(); got.APIKey != "sk-from-file" {
		t.Errorf("APIKey = %q, want the stored value when the env var is empty", got.APIKey)
	}
}

// The endpoint used to live inside "summary". A file written then must keep
// working: the alternative is a user silently losing their key and model.
func TestLoadMigratesTheEndpointOutOfSummary(t *testing.T) {
	path := Path(t.TempDir())
	old := `{"use_mic":true,"summary":{"enabled":true,"base_url":"http://localhost:11434/v1",` +
		`"model":"llama3.1","api_key":"sk-old","prompt":"be brief","timeout_seconds":90}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	got := Load(path)
	want := LLM{BaseURL: "http://localhost:11434/v1", Model: "llama3.1", APIKey: "sk-old", TimeoutSeconds: 90}
	if got.LLM != want {
		t.Errorf("LLM = %+v, want %+v", got.LLM, want)
	}
	if !got.Summary.Enabled || got.Summary.Prompt != "be brief" {
		t.Errorf("Summary = %+v, want the stored flag and prompt", got.Summary)
	}

	// Saving rewrites it in the new shape, and reloading must not regress.
	if err := Save(path, got); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if again := Load(path); again != got {
		t.Errorf("Load after Save = %+v, want %+v", again, got)
	}
}

// A file already in the new shape must not have the old block read over it.
func TestLoadPrefersTheNewEndpointBlock(t *testing.T) {
	path := Path(t.TempDir())
	both := `{"llm":{"base_url":"http://new/v1","model":"new"},` +
		`"summary":{"enabled":true,"base_url":"http://old/v1","model":"old"}}`
	if err := os.WriteFile(path, []byte(both), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if got := Load(path); got.LLM.BaseURL != "http://new/v1" || got.LLM.Model != "new" {
		t.Errorf("LLM = %+v, want the new block to win", got.LLM)
	}
}
