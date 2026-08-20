// Package app holds the recorder's state machine: model provisioning, device
// selection and session control. It has no UI dependencies, so both the tray
// and the headless mode drive the same logic.
package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"meeting-recorder/internal/asr"
	"meeting-recorder/internal/audio"
	"meeting-recorder/internal/diar"
	"meeting-recorder/internal/modelstore"
	"meeting-recorder/internal/ortlib"
	"meeting-recorder/internal/paths"
	"meeting-recorder/internal/recorder"
	"meeting-recorder/internal/settings"
)

// State is what the app is currently doing.
type State int

const (
	// StatePreparing covers downloading and loading the model.
	StatePreparing State = iota
	// StateReady means a recording can be started.
	StateReady
	// StateRecording means capture is live.
	StateRecording
	// StateFailed means the model could not be provisioned.
	StateFailed
)

// Status is a snapshot for the UI.
type Status struct {
	State State
	// Detail is a human-readable line such as "Downloading encoder… 42%".
	Detail string
	// Elapsed and Lines are only meaningful while recording.
	Elapsed time.Duration
	Lines   int
	// Summarising reports that a finished recording is being summarised. It is
	// separate from State because summarising happens after a session ends and
	// does not stop the next one starting -- the app is Ready and busy at once.
	Summarising bool
}

// Config parameterises the app.
type Config struct {
	ModelDir  string
	CacheDir  string
	ConfigDir string
	Threads   int
}

// App owns the audio engine, the model and the recorder.
type App struct {
	cfg      Config
	engine   *audio.Engine
	recorder *recorder.Recorder

	mu          sync.RWMutex
	model       *asr.Model
	diariser    *diar.Diariser
	diarLoading bool
	state       State
	detail      string
	started     time.Time
	lines       int
	summarising bool
	settings    settings.Settings

	onStatus func(Status)
	onLine   func(recorder.Line)
	onNotice func(string)
}

// New initialises the audio backend and loads persisted settings. The model is
// provisioned separately by Prepare, which can take minutes on first run.
func New(cfg Config) (*App, error) {
	engine, err := audio.NewEngine()
	if err != nil {
		return nil, err
	}

	a := &App{
		cfg:      cfg,
		engine:   engine,
		state:    StatePreparing,
		detail:   "Starting…",
		settings: settings.Load(settings.Path(cfg.ConfigDir)),
	}
	a.recorder = recorder.New(engine, nil, a.handleLine, a.handleError)
	return a, nil
}

// OnStatus, OnLine and OnNotice register UI callbacks. They are invoked from
// background goroutines, so a UI toolkit binding must marshal to its own
// thread. Register them before calling Prepare.
func (a *App) OnStatus(fn func(Status))      { a.onStatus = fn }
func (a *App) OnLine(fn func(recorder.Line)) { a.onLine = fn }
func (a *App) OnNotice(fn func(string))      { a.onNotice = fn }

// Prepare downloads the model if needed and loads it. It blocks; callers that
// want a responsive UI should run it in a goroutine.
func (a *App) Prepare(ctx context.Context) error {
	if err := ortlib.Init(a.cfg.CacheDir); err != nil {
		a.fail(err)
		return err
	}

	if !modelstore.Ready(a.cfg.ModelDir, modelstore.ASR()) {
		a.setDetail("Downloading speech model (about 670 MB, once)…")
		err := modelstore.Fetch(ctx, a.cfg.ModelDir, modelstore.ASR(), func(p modelstore.Progress) {
			a.setDetail(downloadDetail(p))
		})
		if err != nil {
			a.fail(fmt.Errorf("download model: %w", err))
			return err
		}
	}

	a.setDetail("Loading speech model…")
	model, err := asr.Open(a.cfg.ModelDir, a.cfg.Threads)
	if err != nil {
		a.fail(err)
		return err
	}

	// The recorder exists from startup so the UI can be built while the model
	// downloads; wire the model in now that it is loaded.
	a.recorder.SetModel(model)

	a.mu.Lock()
	a.model = model
	a.state = StateReady
	a.detail = "Ready"
	diarise := a.settings.Diarise
	a.mu.Unlock()
	a.emit()

	// Provisioned before returning, not in the background: Prepare's contract
	// is that everything the user asked for is ready when it returns, and a
	// caller that starts recording immediately -- headless mode does exactly
	// that -- would otherwise silently produce a transcript with no speakers.
	if diarise {
		a.EnsureDiariser(ctx)
	}
	return nil
}

// EnsureDiariser downloads and loads the speaker identification model if it is
// not already loaded. It blocks, reports progress through the status detail,
// and is safe to call repeatedly -- a second call while one is in flight
// returns immediately.
//
// Callers that must stay responsive, such as the tray toggle, should run it in
// a goroutine.
func (a *App) EnsureDiariser(ctx context.Context) {
	a.mu.Lock()
	if a.diariser != nil || a.diarLoading {
		a.mu.Unlock()
		return
	}
	a.diarLoading = true
	a.mu.Unlock()

	diariser, err := a.loadDiariser(ctx)

	a.mu.Lock()
	a.diarLoading = false
	if err == nil {
		a.diariser = diariser
	}
	a.mu.Unlock()

	if err != nil {
		// A missing diariser must never stop a meeting being recorded, so
		// this is a notice rather than a failure of the app.
		a.notice(fmt.Sprintf("speaker identification unavailable: %v", err))
		a.restoreDetail()
		return
	}
	a.recorder.SetDiariser(diariser)
	a.restoreDetail()
}

func (a *App) loadDiariser(ctx context.Context) (*diar.Diariser, error) {
	artifacts := modelstore.Diariser()
	if !modelstore.Ready(a.cfg.ModelDir, artifacts) {
		a.setDetail("Downloading speaker model (about 490 MB, once)…")
		if err := modelstore.Fetch(ctx, a.cfg.ModelDir, artifacts, func(p modelstore.Progress) {
			a.setDetail(downloadDetail(p))
		}); err != nil {
			return nil, err
		}
	}
	a.setDetail("Loading speaker model…")
	return diar.Open(filepath.Join(a.cfg.ModelDir, diar.ModelFile), a.cfg.Threads, diar.CallhomeConfig())
}

// restoreDetail puts the status line back to whatever the current state means,
// after a background task borrowed it to report progress.
func (a *App) restoreDetail() {
	a.mu.Lock()
	switch a.state {
	case StateReady:
		a.detail = "Ready"
	case StateRecording:
		a.detail = "Recording"
	}
	a.mu.Unlock()
	a.emit()
}

// DiarisationReady reports whether speaker identification is loaded and usable.
func (a *App) DiarisationReady() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.diariser != nil
}

func downloadDetail(p modelstore.Progress) string {
	name := p.File
	if p.Total > 0 {
		return fmt.Sprintf("Downloading %s (%d/%d) — %d%%",
			name, p.Index+1, p.FileCount, p.Downloaded*100/p.Total)
	}
	return fmt.Sprintf("Downloading %s (%d/%d) — %d MB",
		name, p.Index+1, p.FileCount, p.Downloaded/(1<<20))
}

// Status returns the current snapshot.
func (a *App) Status() Status {
	a.mu.RLock()
	defer a.mu.RUnlock()

	s := Status{State: a.state, Detail: a.detail, Lines: a.lines, Summarising: a.summarising}
	if a.state == StateRecording {
		s.Elapsed = time.Since(a.started)
	}
	return s
}

// Settings returns a copy of the current settings.
func (a *App) Settings() settings.Settings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.settings
}

// UpdateSettings applies a change and persists it. Changes take effect on the
// next recording; an in-progress session keeps the devices it started with.
func (a *App) UpdateSettings(mutate func(*settings.Settings)) {
	a.mu.Lock()
	mutate(&a.settings)
	current := a.settings
	a.mu.Unlock()

	if err := settings.Save(settings.Path(a.cfg.ConfigDir), current); err != nil {
		a.notice(err.Error())
	}
}

// ReloadSettings re-reads the settings file, adopting changes made outside
// this process -- the settings window runs on its own and communicates only
// through that file. It returns the settings now in force.
//
// Device and source choices take effect on the next recording, exactly as the
// tray toggles do; a session already running keeps what it started with.
func (a *App) ReloadSettings() settings.Settings {
	loaded := settings.Load(settings.Path(a.cfg.ConfigDir))

	a.mu.Lock()
	a.settings = loaded
	a.mu.Unlock()
	return loaded
}

// OverrideSettings applies a change for this process only. Command line flags
// use it so a one-off headless run never rewrites the choices the user made in
// the tray menu.
func (a *App) OverrideSettings(mutate func(*settings.Settings)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	mutate(&a.settings)
}

// Devices lists the endpoints available for a source.
func (a *App) Devices(src audio.Source) ([]audio.Device, error) {
	return a.engine.Devices(src)
}

// Start begins a recording using the current settings.
func (a *App) Start(title string) error {
	a.mu.RLock()
	state, current := a.state, a.settings
	a.mu.RUnlock()

	switch state {
	case StatePreparing:
		return errors.New("the speech model is still loading")
	case StateFailed:
		return errors.New("the speech model failed to load")
	case StateRecording:
		return errors.New("already recording")
	}

	outputDir := current.OutputDir
	if outputDir == "" {
		dir, err := paths.RecordingsDir()
		if err != nil {
			return err
		}
		outputDir = dir
	}

	mic, err := a.resolveDevice(audio.SourceMic, current.MicDevice, current.UseMic)
	if err != nil {
		return err
	}
	system, err := a.resolveDevice(audio.SourceSystem, current.SystemDevice, current.UseSystem)
	if err != nil {
		return err
	}

	opts := recorder.Options{
		Mic:       mic,
		System:    system,
		UseMic:    current.UseMic,
		UseSystem: current.UseSystem,
		SaveAudio: current.SaveAudio,
		Diarise:   current.Diarise,
		OutputDir: outputDir,
		Title:     title,
	}
	if current.Diarise && !a.recorder.DiariserReady() {
		a.notice("speaker identification is still loading; this recording will not name speakers")
	}
	if err := a.recorder.Start(opts); err != nil {
		return err
	}

	a.mu.Lock()
	a.state = StateRecording
	a.detail = "Recording"
	a.started = time.Now()
	a.lines = 0
	a.mu.Unlock()
	a.emit()
	return nil
}

// resolveDevice finds the saved device by name, falling back to the system
// default when it is missing — an unplugged headset should not block a
// recording.
func (a *App) resolveDevice(src audio.Source, name string, enabled bool) (*audio.Device, error) {
	if !enabled || name == "" {
		return nil, nil
	}
	devices, err := a.engine.Devices(src)
	if err != nil {
		return nil, err
	}
	for i := range devices {
		if devices[i].Name == name {
			return &devices[i], nil
		}
	}
	a.notice(fmt.Sprintf("%s %q is unavailable; using the default instead", src, name))
	return nil, nil
}

// Stop ends the recording and returns where it was written.
func (a *App) Stop() (recorder.Result, error) {
	res, err := a.recorder.Stop()

	a.mu.Lock()
	if a.state == StateRecording {
		a.state = StateReady
		a.detail = "Ready"
	}
	a.mu.Unlock()
	a.emit()

	return res, err
}

// Recording reports whether capture is live.
func (a *App) Recording() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.state == StateRecording
}

// Close stops any recording and releases every resource.
func (a *App) Close() {
	if a.recorder != nil && a.recorder.Running() {
		if _, err := a.Stop(); err != nil {
			a.notice(err.Error())
		}
	}

	a.mu.Lock()
	model := a.model
	diariser := a.diariser
	a.model, a.diariser = nil, nil
	a.mu.Unlock()

	model.Close()
	if diariser != nil {
		diariser.Close()
	}
	if a.engine != nil {
		a.noticeErr(a.engine.Close())
	}
	ortlib.Shutdown()
}

func (a *App) handleLine(line recorder.Line) {
	a.mu.Lock()
	a.lines++
	a.mu.Unlock()

	if a.onLine != nil {
		a.onLine(line)
	}
	a.emit()
}

func (a *App) handleError(err error) { a.noticeErr(err) }

func (a *App) setDetail(detail string) {
	a.mu.Lock()
	a.detail = detail
	a.mu.Unlock()
	a.emit()
}

func (a *App) fail(err error) {
	a.mu.Lock()
	a.state = StateFailed
	a.detail = err.Error()
	a.mu.Unlock()
	a.emit()
}

func (a *App) emit() {
	if a.onStatus != nil {
		a.onStatus(a.Status())
	}
}

func (a *App) notice(msg string) {
	if a.onNotice != nil && msg != "" {
		a.onNotice(msg)
	}
}

func (a *App) noticeErr(err error) {
	if err != nil {
		a.notice(err.Error())
	}
}
