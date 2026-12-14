package app

import (
	"context"
	"errors"

	"meeting-recorder/internal/recorder"
	"meeting-recorder/internal/summary"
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
// and writes the reply next to it as summary.md.
//
// It blocks, and can legitimately take minutes against a local model. Stop
// deliberately does not call it: a summary is worth waiting for, but never at
// the cost of the transcript already being safe on disk.
func (a *App) Summarise(ctx context.Context, res recorder.Result) (summary.Result, error) {
	if res.TranscriptPath == "" {
		return summary.Result{}, errors.New("this recording produced no transcript to summarise")
	}

	a.mu.RLock()
	cfg := a.settings
	a.mu.RUnlock()

	// Flagged only once the request is on its way, so a misconfiguration,
	// which fails instantly, never flickers "summarising" past the user.
	flagged := false
	defer func() {
		if flagged {
			a.setSummarising(false)
		}
	}()
	return summary.Write(ctx, cfg, res.Dir, func() {
		flagged = true
		a.setSummarising(true)
	})
}

// setSummarising updates the flag and pushes a fresh status to the UI.
func (a *App) setSummarising(on bool) {
	a.mu.Lock()
	a.summarising = on
	a.mu.Unlock()
	a.emit()
}

// Processed is the outcome of everything that happens to a meeting after the
// recording stops. It is reported once, when there is nothing left to wait
// for, so a UI can tell the user the meeting is ready -- or that it is not.
type Processed struct {
	Result recorder.Result
	// StopErr carries problems from finishing the recording: a transcript
	// that could not be written, audio dropped while the machine was busy.
	// With a TranscriptPath it is a warning; without one the meeting is lost.
	StopErr error
	// Summarised reports that a summary was attempted.
	Summarised bool
	Summary    summary.Result
	SummaryErr error
}

// OnProcessed registers a callback for the end of post-meeting processing. Like
// the others it is invoked from a background goroutine.
func (a *App) OnProcessed(fn func(Processed)) { a.onProcessed = fn }

// ProcessInBackground finishes a stopped recording -- summarising it if that
// is switched on -- and then reports the outcome through OnProcessed. The tray
// uses it so stopping a recording stays instant.
func (a *App) ProcessInBackground(res recorder.Result, stopErr error) {
	go func() {
		p := Processed{Result: res, StopErr: stopErr}
		if res.TranscriptPath != "" && a.SummaryEnabled() {
			p.Summarised = true
			p.Summary, p.SummaryErr = a.Summarise(context.Background(), res)
		}
		if a.onProcessed != nil {
			a.onProcessed(p)
		}
	}()
}
