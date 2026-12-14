// Package summary writes the AI summary of a recorded meeting.
//
// It lives apart from internal/app for the same reason internal/ask does:
// summarising needs the settings, a transcript and an HTTP request, and none
// of the audio engine or the speech models. That lets the tray summarise a
// meeting the moment it stops, and lets the meetings window -- its own
// process -- summarise it again when that first attempt failed.
//
// Every attempt records its progress in the meeting's own InfoFile, so
// whichever process is showing the meeting can see that a summary is running,
// finished or failed, and why.
package summary

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"meeting-recorder/internal/llm"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
)

// ErrBusy means another attempt is already summarising this meeting.
var ErrBusy = errors.New("this meeting is already being summarised")

// HeadlinePrompt asks for the line the meeting list is built from. It is a
// second request against the summary rather than a section of the first,
// because the one thing this line must never do is arrive wrapped in a
// preamble, a heading or a bullet -- and asking for one line, about text that
// is already short, is the cheapest way to get exactly one line.
const HeadlinePrompt = `You are given the summary of a meeting.

Reply with a single line of at most twelve words saying what the meeting was
about, in the style of a subject line. No heading, no bullet, no quotation
marks, no full stop, no preamble -- the line itself and nothing else.`

// Result describes a summary that was written.
type Result struct {
	// Path is summary.md.
	Path string
	// Headline is the one-line description, or "" if the model gave none.
	Headline string
	// Model is what wrote it.
	Model string
}

// Write summarises the meeting in dir and saves summary.md beside its
// transcript, replacing any earlier summary only once the new one exists.
//
// It blocks, and against a local model can take minutes. started, if not nil,
// is called once the request is actually on its way -- after the checks that
// fail instantly -- so a UI never flickers "summarising" past the user over a
// missing API key.
func Write(ctx context.Context, cfg settings.Settings, dir string, started func()) (Result, error) {
	endpoint := cfg.LLM.Resolved()
	m := meetings.Meeting{Dir: dir}

	if info, err := meetings.ReadInfo(dir); err == nil && info.Summary.Busy(time.Now(), endpoint.Timeout()) {
		return Result{}, ErrBusy
	}

	res, err := write(ctx, cfg, endpoint, m, started)
	if err != nil {
		// Recorded so the failure outlives this process: the tray's notice
		// is gone in seconds, and the meetings window is where the user goes
		// to find out what happened and try again.
		if statusErr := meetings.SetSummaryStatus(dir, meetings.SummaryStatus{
			State: meetings.SummaryFailed,
			Error: err.Error(),
			Model: endpoint.Model,
		}); statusErr != nil {
			err = errors.Join(err, statusErr)
		}
		return Result{}, err
	}

	if err := meetings.SetSummaryStatus(dir, meetings.SummaryStatus{
		State: meetings.SummaryDone,
		Model: endpoint.Model,
	}); err != nil {
		// The summary is on disk, which is what was asked for; a stale
		// status beside it is worth reporting but not worth failing over.
		return res, err
	}
	return res, nil
}

func write(ctx context.Context, cfg settings.Settings, endpoint settings.LLM, m meetings.Meeting, started func()) (Result, error) {
	client, err := llm.New(llm.Config{
		BaseURL: endpoint.BaseURL,
		Model:   endpoint.Model,
		APIKey:  endpoint.APIKey,
		Timeout: endpoint.Timeout(),
	})
	if err != nil {
		return Result{}, err
	}

	transcript, err := m.Transcript()
	if err != nil {
		return Result{}, err
	}

	if err := meetings.SetSummaryStatus(m.Dir, meetings.SummaryStatus{
		State: meetings.SummaryRunning,
		Model: endpoint.Model,
	}); err != nil {
		return Result{}, err
	}
	if started != nil {
		started()
	}

	text, err := client.Ask(ctx, llm.Request{System: cfg.Summary.ResolvedPrompt(), Context: transcript})
	if err != nil {
		return Result{}, fmt.Errorf("summarise: %w", err)
	}

	// A failed headline must not cost the user the summary they waited for,
	// so this is best-effort: no headline means the list falls back to the
	// meeting's title, which is what it showed before.
	headline, err := client.Ask(ctx, llm.Request{System: HeadlinePrompt, Context: text})
	if err != nil {
		headline = ""
	}

	doc := Document(endpoint, text, headline)
	path := m.Path(meetings.SummaryFile)
	if err := replace(path, doc); err != nil {
		return Result{}, err
	}
	return Result{Path: path, Headline: meetings.Headline(doc), Model: endpoint.Model}, nil
}

// replace writes the summary via a temporary file, so a re-summarise that
// fails partway through never destroys the summary it was meant to improve.
func replace(path, doc string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(doc), 0o644); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("write summary: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("write summary: %w", err)
	}
	return nil
}

// Document frames the model's reply. The model and endpoint are recorded
// because a summary is a second-hand account of the meeting, and six months
// later it matters which model wrote it.
func Document(endpoint settings.LLM, text, headline string) string {
	return meetings.FrontMatter(headline) + fmt.Sprintf("%s\n\n---\n\n_Summarised by `%s` via %s on %s from the transcript in this folder._\n",
		text, endpoint.Model, endpoint.BaseURL, time.Now().Format("2 Jan 2006 at 15:04"))
}
