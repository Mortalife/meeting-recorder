package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveLoadRoundTripsSummary(t *testing.T) {
	path := Path(t.TempDir())

	want := Defaults()
	want.Diarise = true
	want.MicDevice = "Headset"
	want.Summary = Summary{
		Enabled:        true,
		BaseURL:        "http://localhost:11434/v1",
		Model:          "llama3.1",
		APIKey:         "sk-test",
		Prompt:         "be brief",
		TimeoutSeconds: 90,
	}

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
	got := Summary{}.Resolved()

	if got.BaseURL != DefaultBaseURL || got.Model != DefaultModel {
		t.Errorf("Resolved = %+v, want the default endpoint and model", got)
	}
	if got.Prompt != DefaultPrompt {
		t.Error("Resolved did not supply the default prompt")
	}
	if got.TimeoutSeconds != DefaultTimeout {
		t.Errorf("TimeoutSeconds = %d, want %d", got.TimeoutSeconds, DefaultTimeout)
	}
}

func TestResolvedKeepsExplicitValues(t *testing.T) {
	in := Summary{BaseURL: "http://x/v1", Model: "m", Prompt: "p", TimeoutSeconds: 5}
	if got := in.Resolved(); got != in {
		t.Errorf("Resolved = %+v, want the values unchanged", got)
	}
}

// A key in the environment must win, so it need never be written to disk.
func TestResolvedPrefersEnvironmentKey(t *testing.T) {
	t.Setenv(APIKeyEnv, "sk-from-env")

	if got := (Summary{APIKey: "sk-from-file"}).Resolved(); got.APIKey != "sk-from-env" {
		t.Errorf("APIKey = %q, want the environment value", got.APIKey)
	}

	t.Setenv(APIKeyEnv, "")
	if got := (Summary{APIKey: "sk-from-file"}).Resolved(); got.APIKey != "sk-from-file" {
		t.Errorf("APIKey = %q, want the stored value when the env var is empty", got.APIKey)
	}
}
