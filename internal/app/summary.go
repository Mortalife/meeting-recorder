package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"meeting-recorder/internal/recorder"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/summarise"
)

// SummaryFile is written next to the transcript it describes.
const SummaryFile = "summary.md"

// SummaryEnabled reports whether a finished recording should be summarised.
// Callers check this before doing the work so that the common case -- the
// feature switched off -- never touches the network or the disk.
func (a *App) SummaryEnabled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.settings.Summary.Enabled
}

// Summarise sends a finished recording's transcript to the configured endpoint
// and writes the reply next to it as summary.md, returning that path.
//
// It blocks, and can legitimately take minutes against a local model. Stop
// deliberately does not call it: a summary is worth waiting for, but never at
// the cost of the transcript already being safe on disk.
func (a *App) Summarise(ctx context.Context, res recorder.Result) (string, error) {
	if res.TranscriptPath == "" {
		return "", errors.New("this recording produced no transcript to summarise")
	}

	a.mu.RLock()
	cfg := a.settings.Summary.Resolved()
	a.mu.RUnlock()

	client, err := summarise.New(summarise.Config{
		BaseURL: cfg.BaseURL,
		Model:   cfg.Model,
		APIKey:  cfg.APIKey,
		Prompt:  cfg.Prompt,
		Timeout: cfg.Timeout(),
	})
	if err != nil {
		return "", err
	}

	transcript, err := os.ReadFile(res.TranscriptPath)
	if err != nil {
		return "", fmt.Errorf("read transcript: %w", err)
	}

	// Flagged from here rather than earlier so a misconfiguration, which fails
	// instantly, never flickers "summarising" past the user.
	a.setSummarising(true)
	defer a.setSummarising(false)

	text, err := client.Summarise(ctx, string(transcript))
	if err != nil {
		return "", fmt.Errorf("summarise: %w", err)
	}

	path := filepath.Join(res.Dir, SummaryFile)
	if err := os.WriteFile(path, []byte(summaryDocument(cfg, text)), 0o644); err != nil {
		return "", fmt.Errorf("write summary: %w", err)
	}
	return path, nil
}

// setSummarising updates the flag and pushes a fresh status to the UI.
func (a *App) setSummarising(on bool) {
	a.mu.Lock()
	a.summarising = on
	a.mu.Unlock()
	a.emit()
}

// summaryDocument frames the model's reply. The model and endpoint are
// recorded because a summary is a second-hand account of the meeting, and six
// months later it matters which model wrote it.
func summaryDocument(cfg settings.Summary, text string) string {
	return fmt.Sprintf("%s\n\n---\n\n_Summarised by `%s` via %s from the transcript in this folder._\n",
		text, cfg.Model, cfg.BaseURL)
}

// SummariseInBackground runs Summarise without blocking the caller, reporting
// the outcome through the notice callback. The tray uses it so stopping a
// recording stays instant.
func (a *App) SummariseInBackground(res recorder.Result) {
	go func() {
		path, err := a.Summarise(context.Background(), res)
		if err != nil {
			// A failed summary must never read as a failed recording, so this
			// is a notice about an extra that did not happen.
			a.notice(fmt.Sprintf("could not summarise the meeting: %v", err))
			return
		}
		a.notice("wrote summary to " + path)
	}()
}
