package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"meeting-recorder/internal/llm"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/recorder"
	"meeting-recorder/internal/settings"
)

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
	endpoint := a.settings.LLM.Resolved()
	prompt := a.settings.Summary.ResolvedPrompt()
	a.mu.RUnlock()

	client, err := llm.New(llm.Config{
		BaseURL: endpoint.BaseURL,
		Model:   endpoint.Model,
		APIKey:  endpoint.APIKey,
		Timeout: endpoint.Timeout(),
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

	text, err := client.Ask(ctx, llm.Request{System: prompt, Context: string(transcript)})
	if err != nil {
		return "", fmt.Errorf("summarise: %w", err)
	}

	// A failed headline must not cost the user the summary they waited for,
	// so this is best-effort: no headline means the list falls back to the
	// meeting's title, which is what it showed before.
	headline, err := client.Ask(ctx, llm.Request{System: HeadlinePrompt, Context: text})
	if err != nil {
		headline = ""
	}

	// The name comes from internal/meetings, which is what looks for it later:
	// writing one name and searching for another would leave every summary
	// invisible to the question window's list.
	path := filepath.Join(res.Dir, meetings.SummaryFile)
	if err := os.WriteFile(path, []byte(summaryDocument(endpoint, text, headline)), 0o644); err != nil {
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

// HeadlinePrompt asks for the line the meeting list is built from. It is a
// second request against the summary rather than a section of the first,
// because the one thing this line must never do is arrive wrapped in a
// preamble, a heading or a bullet -- and asking for one line, about text that
// is already short, is the cheapest way to get exactly one line.
const HeadlinePrompt = `You are given the summary of a meeting.

Reply with a single line of at most twelve words saying what the meeting was
about, in the style of a subject line. No heading, no bullet, no quotation
marks, no full stop, no preamble -- the line itself and nothing else.`

// summaryDocument frames the model's reply. The model and endpoint are
// recorded because a summary is a second-hand account of the meeting, and six
// months later it matters which model wrote it.
func summaryDocument(endpoint settings.LLM, text, headline string) string {
	return meetings.FrontMatter(headline) + fmt.Sprintf("%s\n\n---\n\n_Summarised by `%s` via %s from the transcript in this folder._\n",
		text, endpoint.Model, endpoint.BaseURL)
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
