// Package settings persists the user's tray choices between launches.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Settings are the options the tray menu exposes.
type Settings struct {
	UseMic       bool   `json:"use_mic"`
	UseSystem    bool   `json:"use_system"`
	SaveAudio    bool   `json:"save_audio"`
	Diarise      bool   `json:"diarise"`
	MicDevice    string `json:"mic_device,omitempty"`
	SystemDevice string `json:"system_device,omitempty"`
	OutputDir    string `json:"output_dir,omitempty"`
	ASRThreads   int    `json:"asr_threads,omitempty"`

	// Summary configures optional AI summarisation of finished transcripts.
	Summary Summary `json:"summary"`
}

// DefaultBaseURL and DefaultModel point at OpenAI, which is the endpoint most
// people already have a key for. Any server speaking the same
// /chat/completions shape -- Ollama, llama.cpp, vLLM, OpenRouter, LM Studio --
// works by changing BaseURL alone.
const (
	DefaultBaseURL = "https://api.openai.com/v1"
	DefaultModel   = "gpt-4o-mini"
)

// DefaultPrompt is the system prompt used when the user has not written one.
// It asks for the three things a meeting transcript is usually read for, and
// says the transcript is machine-made so the model forgives mis-hearings
// rather than quoting them back as fact.
const DefaultPrompt = `You are summarising the transcript of a meeting.

The transcript was produced by automatic speech recognition, so expect
mis-heard words and imperfect punctuation. Infer what was meant; do not quote
obvious transcription errors as if they were said deliberately.

Write the summary as Markdown with these sections:

## Summary
A short paragraph covering what the meeting was about and what was decided.

## Key points
The substantive points discussed, as a bullet list.

## Decisions
Anything explicitly agreed. Omit this section if nothing was decided.

## Action items
Who agreed to do what, as a bullet list, naming the speaker where the
transcript makes it clear. Omit this section if there are none.

Be concise and specific. Do not invent anything that is not in the transcript.`

// Summary configures optional AI summarisation of a finished transcript. It is
// off by default: summarisation is the one part of this app that sends a
// meeting off the machine, so it never happens until the user asks for it.
type Summary struct {
	Enabled bool `json:"enabled"`
	// BaseURL is an OpenAI-compatible API root, with or without a trailing
	// slash; "/chat/completions" is appended to it.
	BaseURL string `json:"base_url,omitempty"`
	Model   string `json:"model,omitempty"`
	// APIKey is sent as a bearer token. It may be left empty for local servers
	// that do not authenticate, and is overridden by MEETING_RECORDER_API_KEY.
	APIKey string `json:"api_key,omitempty"`
	// Prompt is the system prompt. Empty means DefaultPrompt.
	Prompt string `json:"prompt,omitempty"`
	// TimeoutSeconds bounds the whole request. Empty means DefaultTimeout.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// DefaultTimeout is generous because a long meeting summarised by a local
// model on CPU can legitimately take minutes.
const DefaultTimeout = 300

// Resolved fills in every empty field with its default and applies the
// environment override for the key, so callers never repeat this logic.
func (s Summary) Resolved() Summary {
	if s.BaseURL == "" {
		s.BaseURL = DefaultBaseURL
	}
	if s.Model == "" {
		s.Model = DefaultModel
	}
	if s.Prompt == "" {
		s.Prompt = DefaultPrompt
	}
	if s.TimeoutSeconds <= 0 {
		s.TimeoutSeconds = DefaultTimeout
	}
	// The environment wins so a key can be supplied by a launcher or secret
	// manager without ever being written to the settings file.
	if key := os.Getenv(APIKeyEnv); key != "" {
		s.APIKey = key
	}
	return s
}

// APIKeyEnv overrides the stored key.
const APIKeyEnv = "MEETING_RECORDER_API_KEY"

// Timeout is the resolved request timeout.
func (s Summary) Timeout() time.Duration {
	return time.Duration(s.Resolved().TimeoutSeconds) * time.Second
}

// Defaults records both sources, which is what a meeting recorder is for.
// Diarisation is off: it needs a second model, roughly half a gigabyte, and a
// first run should not download it for someone who never asked for speakers.
func Defaults() Settings {
	return Settings{UseMic: true, UseSystem: true, SaveAudio: true}
}

// Load reads settings from path, falling back to defaults when the file is
// absent or unreadable — a corrupt settings file must never block startup.
func Load(path string) Settings {
	data, err := os.ReadFile(path)
	if err != nil {
		return Defaults()
	}
	s := Defaults()
	if err := json.Unmarshal(data, &s); err != nil {
		return Defaults()
	}
	return s
}

// Save writes settings atomically.
func Save(path string, s Settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create settings dir: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings.*")
	if err != nil {
		return fmt.Errorf("create settings temp file: %w", err)
	}
	defer func() {
		if err := os.Remove(tmp.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			// Best effort: the rename below normally consumes the temp file.
			_ = err
		}
	}()

	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("write settings: %w", err)
	}
	// The file holds an API key, so it is owner-only. CreateTemp already
	// makes it 0600, but saying so here stops a future change to the write
	// path quietly widening it.
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("secure settings: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close settings: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("install settings: %w", err)
	}
	return nil
}

// Path is the settings file location inside the given config directory.
func Path(dir string) string { return filepath.Join(dir, "settings.json") }
