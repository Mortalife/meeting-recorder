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
	// Notify shows a desktop notification when a meeting has finished
	// processing -- saved, summarised, or failed at either.
	Notify bool `json:"notify"`

	// LLM configures the AI endpoint. It is shared: summarising a finished
	// meeting and asking a question about an old one are the same endpoint,
	// the same key and the same model.
	LLM LLM `json:"llm"`
	// Summary configures optional AI summarisation of finished transcripts.
	Summary Summary `json:"summary"`
	// Ask configures questions asked of a recorded meeting.
	Ask Ask `json:"ask"`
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

// DefaultAskPrompt is the system prompt used when answering a question about a
// meeting. It differs from DefaultPrompt in the two ways that matter: it does
// not impose a section structure -- a question deserves an answer, not a
// report -- and it insists on saying so when the transcript does not contain
// the answer, which is the failure mode that makes a tool like this useless.
const DefaultAskPrompt = `You are answering a question about the transcript of a meeting.

The transcript was produced by automatic speech recognition, so expect
mis-heard words and imperfect punctuation. Infer what was meant; do not quote
obvious transcription errors as if they were said deliberately.

The transcript comes first, then a horizontal rule, then the question.

Answer only from the transcript. Be direct and brief -- a sentence or two
where that is enough, a short bullet list where it is not. Quote the words
actually used when they settle the matter, and say who said them where the
transcript makes it clear.

If the transcript does not answer the question, say so plainly. Do not guess,
and do not pad the answer with what the meeting was about instead.`

// Summary configures optional AI summarisation of a finished transcript. It is
// off by default: summarisation is the one part of this app that sends a
// meeting off the machine, so it never happens until the user asks for it.
type Summary struct {
	Enabled bool `json:"enabled"`
	// Prompt is the system prompt. Empty means DefaultPrompt.
	Prompt string `json:"prompt,omitempty"`
}

// ResolvedPrompt is the system prompt to send, defaulted.
func (s Summary) ResolvedPrompt() string {
	if s.Prompt == "" {
		return DefaultPrompt
	}
	return s.Prompt
}

// Ask configures questions asked of a recorded meeting. Unlike Summary it has
// no Enabled flag: asking a question is something the user does deliberately,
// one meeting at a time, so the act of asking is the consent.
type Ask struct {
	// Prompt is the system prompt. Empty means DefaultAskPrompt.
	Prompt string `json:"prompt,omitempty"`
}

// ResolvedPrompt is the system prompt to send, defaulted.
func (a Ask) ResolvedPrompt() string {
	if a.Prompt == "" {
		return DefaultAskPrompt
	}
	return a.Prompt
}

// LLM points at an OpenAI-compatible chat completions endpoint.
type LLM struct {
	// BaseURL is an API root, with or without a trailing slash;
	// "/chat/completions" is appended to it.
	BaseURL string `json:"base_url,omitempty"`
	Model   string `json:"model,omitempty"`
	// APIKey is sent as a bearer token. It may be left empty for local servers
	// that do not authenticate, and is overridden by MEETING_RECORDER_API_KEY.
	APIKey string `json:"api_key,omitempty"`
	// TimeoutSeconds bounds the whole request. Empty means DefaultTimeout.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// DefaultTimeout is generous because a long meeting summarised by a local
// model on CPU can legitimately take minutes.
const DefaultTimeout = 300

// Resolved fills in every empty field with its default and applies the
// environment override for the key, so callers never repeat this logic.
func (l LLM) Resolved() LLM {
	if l.BaseURL == "" {
		l.BaseURL = DefaultBaseURL
	}
	if l.Model == "" {
		l.Model = DefaultModel
	}
	if l.TimeoutSeconds <= 0 {
		l.TimeoutSeconds = DefaultTimeout
	}
	// The environment wins so a key can be supplied by a launcher or secret
	// manager without ever being written to the settings file.
	if key := os.Getenv(APIKeyEnv); key != "" {
		l.APIKey = key
	}
	return l
}

// APIKeyEnv overrides the stored key.
const APIKeyEnv = "MEETING_RECORDER_API_KEY"

// Timeout is the resolved request timeout.
func (l LLM) Timeout() time.Duration {
	return time.Duration(l.Resolved().TimeoutSeconds) * time.Second
}

// Defaults records both sources, which is what a meeting recorder is for.
// Diarisation is off: it needs a second model, roughly half a gigabyte, and a
// first run should not download it for someone who never asked for speakers.
func Defaults() Settings {
	return Settings{UseMic: true, UseSystem: true, SaveAudio: true, Notify: true}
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
	return migrate(s, data)
}

// migrate adopts settings written by an older version. The endpoint used to
// live inside "summary", back when summarising was the only thing it was for;
// asking questions shares it, so it moved out to "llm". A file written before
// that keeps working, and is rewritten in the new shape by the next Save.
func migrate(s Settings, data []byte) Settings {
	if s.LLM != (LLM{}) {
		return s
	}
	var legacy struct {
		Summary LLM `json:"summary"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return s
	}
	s.LLM = legacy.Summary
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
