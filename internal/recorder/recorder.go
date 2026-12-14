// Package recorder wires audio capture, voice segmentation and local
// transcription into a single start/stop meeting session.
package recorder

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"meeting-recorder/internal/asr"
	"meeting-recorder/internal/audio"
	"meeting-recorder/internal/diar"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/vad"
)

// captureQueueDepth is how many capture buffers may wait on the segmenter.
// At 40 ms per buffer this is ~5 s of slack, far more than a scheduling hiccup
// needs, while still bounding memory if a goroutine stalls.
const captureQueueDepth = 128

// segmentQueueDepth bounds utterances waiting on the ASR model. The model runs
// far faster than realtime, so a backlog this deep means something is wrong.
const segmentQueueDepth = 64

// UnknownSpeaker marks a line that diarisation could not attribute -- either
// because it was off, or because it heard nobody during that utterance.
//
// It is deliberately the zero value, and identified speakers are numbered from
// one. A Line built without thinking about speakers is then unattributed,
// rather than silently credited to whoever happens to be speaker zero.
const UnknownSpeaker = 0

// diarQueueDepth bounds capture buffers waiting on the diariser. The diariser
// runs a chunk at a time, so it is idle for seconds and then busy for a few
// hundred milliseconds; this absorbs that burst without stalling the segmenter.
const diarQueueDepth = 256

// Line is one transcribed utterance.
type Line struct {
	Source audio.Source
	// Start and End bound the utterance within the recording.
	Start time.Duration
	End   time.Duration
	// Speaker numbers who spoke, from one, or UnknownSpeaker. It is only ever
	// set for diarised sources, and only once the session ends -- diarisation
	// runs behind live audio, so it cannot label a line as it is recognised.
	Speaker int
	Text    string
}

// Options configures a single recording session.
type Options struct {
	// Mic and System select capture devices; nil means the system default.
	Mic    *audio.Device
	System *audio.Device
	// UseMic and UseSystem choose which sources to listen to.
	UseMic    bool
	UseSystem bool
	// SaveAudio also writes a WAV per source alongside the transcript.
	SaveAudio bool
	// Diarise turns on speaker identification for the system audio source.
	// It has no effect unless a diariser is attached to the Recorder.
	Diarise bool
	// OutputDir is the parent directory for session folders.
	OutputDir string
	// Title labels the session and its folder.
	Title string
}

// Result summarises a finished session.
type Result struct {
	Dir            string
	TranscriptPath string
	Duration       time.Duration
	Lines          int
	// Speakers counts the distinct voices diarisation found, or 0.
	Speakers int
}

// Recorder runs at most one session at a time.
type Recorder struct {
	engine  *audio.Engine
	onLine  func(Line)
	onError func(error)

	// mu guards current, model and diariser.
	mu       sync.Mutex
	model    *asr.Model
	diariser *diar.Diariser
	current  *session
}

// New builds a Recorder. onLine is called for each transcribed utterance and
// onError for non-fatal problems during a session; both may be nil.
//
// model may be nil at construction so a UI can exist while the model is still
// downloading; it must be supplied via SetModel before the first Start.
func New(engine *audio.Engine, model *asr.Model, onLine func(Line), onError func(error)) *Recorder {
	return &Recorder{engine: engine, model: model, onLine: onLine, onError: onError}
}

// SetModel attaches the transcription model. It is ignored while a session is
// running, so a live recording never swaps models mid-meeting.
func (r *Recorder) SetModel(model *asr.Model) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		r.model = model
	}
}

// SetDiariser attaches the speaker diariser, which loads later than the
// recogniser because its model is only fetched when the feature is enabled.
// Like SetModel it is ignored mid-session.
func (r *Recorder) SetDiariser(d *diar.Diariser) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		r.diariser = d
	}
}

// DiariserReady reports whether speaker identification can be used.
func (r *Recorder) DiariserReady() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.diariser != nil
}

// Running reports whether a session is in progress.
func (r *Recorder) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.current != nil
}

// Start opens the capture devices and begins transcribing.
func (r *Recorder) Start(opts Options) error {
	if !opts.UseMic && !opts.UseSystem {
		return errors.New("select at least one audio source")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != nil {
		return errors.New("a recording is already in progress")
	}
	if r.model == nil {
		return errors.New("the speech model is not loaded yet")
	}

	diariser := r.diariser
	if !opts.Diarise {
		diariser = nil
	}

	s, err := newSession(r, opts, r.model, diariser)
	if err != nil {
		return err
	}
	r.current = s
	return nil
}

// Stop ends the session, drains everything still in flight and writes the
// transcript. It returns an error if no session is running.
func (r *Recorder) Stop() (Result, error) {
	r.mu.Lock()
	s := r.current
	r.current = nil
	r.mu.Unlock()

	if s == nil {
		return Result{}, errors.New("no recording is in progress")
	}
	return s.stop()
}

func (r *Recorder) report(err error) {
	if err != nil && r.onError != nil {
		r.onError(err)
	}
}

// session holds everything belonging to one recording.
type session struct {
	rec     *Recorder
	model   *asr.Model
	opts    Options
	started time.Time

	streams []*audio.Stream
	// frames carries capture buffers to each source's segmenter; closing
	// them is what unwinds the pipeline.
	frames   []chan []float32
	segments chan job
	// The stages shut down in sequence, so they need separate waits:
	// segmenters must finish flushing before the transcriber's queue closes.
	segWG  sync.WaitGroup
	txWG   sync.WaitGroup
	diarWG sync.WaitGroup

	// diariser labels one source; diarFrames feeds it a copy of that source's
	// capture buffers, so it shares the segmenter's sample clock and stays
	// aligned with utterance timestamps even when audio is dropped.
	diariser   *diar.Diariser
	diarSource audio.Source
	diarFrames chan []float32
	timeline   *diar.Timeline

	// pendingMu guards pending: utterances held back until diarisation has
	// caught up with them and can say who is in them.
	pendingMu sync.Mutex
	pending   []job

	mu     sync.Mutex
	lines  []Line
	writer *transcriptWriter
	audio  map[audio.Source]*audio.WAVWriter

	dropped atomic.Uint64
	stopped atomic.Bool
}

type job struct {
	source  audio.Source
	segment vad.Segment
	// speaker is set for jobs split out of a diarised utterance.
	speaker int
}

// splitMinRun is the shortest stretch worth transcribing on its own. Below
// this a speaker change is more likely a backchannel ("mhm") than a turn, and
// splitting on it would fragment the other speaker's sentence.
const splitMinRun = 500 * time.Millisecond

func newSession(r *Recorder, opts Options, model *asr.Model, diariser *diar.Diariser) (*session, error) {
	writer, err := newTranscriptWriter(opts)
	if err != nil {
		return nil, err
	}

	s := &session{
		rec:      r,
		model:    model,
		opts:     opts,
		started:  time.Now(),
		segments: make(chan job, segmentQueueDepth),
		writer:   writer,
		audio:    map[audio.Source]*audio.WAVWriter{},
	}

	// Diarisation only applies to system audio: the microphone is by
	// definition one person, and that person is the user.
	if diariser != nil && opts.UseSystem {
		diariser.Reset()
		s.diariser = diariser
		s.diarSource = audio.SourceSystem
		s.diarFrames = make(chan []float32, diarQueueDepth)
		s.timeline = diar.NewTimeline(diar.FrameStride)
		s.diarWG.Add(1)
		go s.diariseLoop()
	}

	sources := []struct {
		src    audio.Source
		device *audio.Device
	}{}
	if opts.UseMic {
		sources = append(sources, struct {
			src    audio.Source
			device *audio.Device
		}{audio.SourceMic, opts.Mic})
	}
	if opts.UseSystem {
		sources = append(sources, struct {
			src    audio.Source
			device *audio.Device
		}{audio.SourceSystem, opts.System})
	}

	for _, src := range sources {
		if err := s.startSource(src.src, src.device); err != nil {
			s.abort()
			return nil, err
		}
	}

	s.txWG.Add(1)
	go s.transcribeLoop()
	return s, nil
}

// startSource opens one capture device and the goroutine that segments it.
func (s *session) startSource(src audio.Source, device *audio.Device) error {
	if s.opts.SaveAudio {
		w, err := audio.CreateWAV(s.writer.audioPath(src), audio.SampleRate)
		if err != nil {
			return err
		}
		s.audio[src] = w
	}

	// The audio callback must never block, so it hands buffers to this queue
	// and drops them if the consumer has fallen behind.
	frames := make(chan []float32, captureQueueDepth)

	stream, err := s.rec.engine.Open(src, device, func(samples []float32) {
		buf := make([]float32, len(samples))
		copy(buf, samples)
		select {
		case frames <- buf:
		default:
			s.dropped.Add(uint64(len(samples)))
		}
	})
	if err != nil {
		close(frames)
		return err
	}
	s.streams = append(s.streams, stream)
	s.frames = append(s.frames, frames)

	s.segWG.Add(1)
	go s.segmentLoop(src, frames)
	return nil
}

// segmentLoop owns the segmenter for one source. It exits when the capture
// stream is closed and its queue drains.
func (s *session) segmentLoop(src audio.Source, frames chan []float32) {
	defer s.segWG.Done()

	seg := vad.New(vad.Config{SampleRate: audio.SampleRate}, func(segment vad.Segment) {
		s.enqueue(job{source: src, segment: segment})
	})

	diarise := s.diariser != nil && src == s.diarSource
	for buf := range frames {
		if w := s.audio[src]; w != nil {
			if err := w.Write(buf); err != nil {
				s.rec.report(err)
			}
		}
		if diarise {
			// Deliberately blocking. Dropping a buffer here would shift every
			// later diarisation timestamp relative to the transcript, and a
			// silently misaligned transcript is worse than a brief stall.
			s.diarFrames <- buf
		}
		seg.Write(buf)
	}
	seg.Flush()
}

// enqueue routes a finished utterance to the transcriber, or holds it back if
// diarisation still has to say who is speaking in it.
func (s *session) enqueue(j job) {
	if s.diariser != nil && j.source == s.diarSource {
		s.pendingMu.Lock()
		s.pending = append(s.pending, j)
		s.pendingMu.Unlock()
		return
	}
	s.submit(j)
}

// submit hands a job to the transcriber, dropping it if the queue is full --
// a backlog this deep means transcription has fallen far behind realtime and
// blocking here would stall capture too.
func (s *session) submit(j job) {
	select {
	case s.segments <- j:
	default:
		s.rec.report(fmt.Errorf("%s: transcription is behind, dropped a %s utterance",
			j.source, j.segment.Duration().Round(time.Millisecond)))
	}
}

// dispatchReady transcribes held utterances that diarisation has now covered,
// splitting each one wherever the speaker changes. When force is set every
// remaining utterance goes out regardless, which is what ends the session.
func (s *session) dispatchReady(force bool) {
	processed := s.diariser.Processed()

	s.pendingMu.Lock()
	var ready []job
	kept := s.pending[:0]
	for _, j := range s.pending {
		if force || j.segment.Start+j.segment.Duration() <= processed {
			ready = append(ready, j)
			continue
		}
		kept = append(kept, j)
	}
	s.pending = kept
	s.pendingMu.Unlock()

	for _, j := range ready {
		for _, part := range s.splitBySpeaker(j) {
			// A blocking send is safe here: the transcriber runs until the
			// segment queue is closed, which only happens after this returns.
			s.segments <- part
		}
	}
}

// splitBySpeaker cuts one utterance into single-speaker pieces.
func (s *session) splitBySpeaker(j job) []job {
	start := j.segment.Start
	end := start + j.segment.Duration()

	spans := s.timeline.Split(start, end, splitMinRun)
	if len(spans) <= 1 {
		// Nothing to cut. Attribute the whole utterance and pass it through
		// without copying its samples.
		if len(spans) == 1 && spans[0].Speaker != diar.UnknownSpeaker {
			j.speaker = spans[0].Speaker + 1
		}
		return []job{j}
	}

	parts := make([]job, 0, len(spans))
	for _, span := range spans {
		from := sampleOffset(span.Start - start)
		to := min(sampleOffset(span.End-start), len(j.segment.Samples))
		if from < 0 || to <= from {
			continue
		}
		part := j
		part.segment.Start = span.Start
		part.segment.Samples = j.segment.Samples[from:to]
		if span.Speaker != diar.UnknownSpeaker {
			part.speaker = span.Speaker + 1
		} else {
			part.speaker = UnknownSpeaker
		}
		parts = append(parts, part)
	}
	return parts
}

func sampleOffset(d time.Duration) int {
	return int(d * audio.SampleRate / time.Second)
}

// diariseLoop runs speaker identification alongside transcription. It records
// turns into the timeline rather than emitting lines, because a turn only
// becomes known about ten seconds after the audio it describes.
func (s *session) diariseLoop() {
	defer s.diarWG.Done()

	for buf := range s.diarFrames {
		segments, err := s.diariser.Feed(buf)
		if err != nil {
			s.rec.report(fmt.Errorf("speaker identification: %w", err))
			continue
		}
		s.timeline.Add(segments...)
		s.dispatchReady(false)
	}

	// Whatever is left in the diariser is under one chunk of audio, which at
	// the end of a meeting is usually somebody's closing sentence.
	segments, err := s.diariser.Flush()
	if err != nil {
		s.rec.report(fmt.Errorf("speaker identification: %w", err))
	} else {
		s.timeline.Add(segments...)
	}

	// Everything still held back goes out now, whether or not diarisation
	// reached it: an unlabelled line is far better than a missing one.
	s.dispatchReady(true)
}

// transcribeLoop drains segments from every source in arrival order.
func (s *session) transcribeLoop() {
	defer s.txWG.Done()

	for j := range s.segments {
		res, err := s.model.Transcribe(j.segment.Samples)
		if err != nil {
			s.rec.report(fmt.Errorf("transcribe %s utterance at %s: %w",
				j.source, j.segment.Start.Round(time.Second), err))
			continue
		}
		if res.Text == "" {
			continue
		}

		line := Line{
			Source:  j.source,
			Start:   j.segment.Start,
			End:     j.segment.Start + j.segment.Duration(),
			Speaker: j.speaker,
			Text:    res.Text,
		}
		s.mu.Lock()
		s.lines = append(s.lines, line)
		err = s.writer.append(line)
		s.mu.Unlock()
		s.rec.report(err)

		if s.rec.onLine != nil {
			s.rec.onLine(line)
		}
	}
}

// stop shuts the pipeline down in order: capture, then segmenters, then the
// transcriber, so nothing already recorded is thrown away.
func (s *session) stop() (Result, error) {
	if !s.stopped.CompareAndSwap(false, true) {
		return Result{}, errors.New("session already stopped")
	}
	duration := time.Since(s.started)

	var errs []error
	for _, stream := range s.streams {
		if err := stream.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	// Closing the capture streams stops new buffers arriving; closing the
	// frame channels is what actually ends the segment loops, and their final
	// Flush can still emit one last utterance apiece.
	s.drain()

	for src, w := range s.audio {
		if err := w.Close(); err != nil {
			errs = append(errs, fmt.Errorf("save %s audio: %w", src, err))
		}
	}

	if dropped := s.dropped.Load(); dropped > 0 {
		errs = append(errs, fmt.Errorf("dropped %s of audio while the machine was busy",
			(time.Duration(dropped)*time.Second/audio.SampleRate).Round(time.Millisecond)))
	}

	s.mu.Lock()
	lines := append([]Line(nil), s.lines...)
	s.mu.Unlock()

	speakers := s.attribute(lines)

	path, err := s.writer.finish(lines, duration)
	if err != nil {
		errs = append(errs, err)
	}
	// After the transcript, and only if it was written: a record describing a
	// meeting with no transcript would list a meeting nobody can open.
	if path != "" {
		if err := meetings.WriteInfo(s.writer.dir, s.info(lines, duration, errs)); err != nil {
			errs = append(errs, err)
		}
	}

	return Result{
		Dir:            s.writer.dir,
		TranscriptPath: path,
		Duration:       duration,
		Lines:          len(lines),
		Speakers:       speakers,
	}, errors.Join(errs...)
}

// info is the meeting's record as it stands when the recording stops. Problems
// are recorded alongside the facts because a gap in the transcript is far
// easier to understand with "dropped 4s of audio" written next to it.
func (s *session) info(lines []Line, duration time.Duration, problems []error) meetings.Info {
	info := meetings.Info{
		Title:      s.writer.title,
		Started:    s.writer.started,
		Ended:      s.writer.started.Add(duration),
		Duration:   meetings.Seconds(duration.Seconds()),
		Utterances: len(lines),
		Diarised:   s.diariser != nil,
		AudioSaved: s.opts.SaveAudio,
	}
	if s.opts.UseMic {
		info.Sources = append(info.Sources, "microphone")
	}
	if s.opts.UseSystem {
		info.Sources = append(info.Sources, "system audio")
	}
	seen := map[string]bool{}
	for _, line := range lines {
		if who := label(line); !seen[who] {
			seen[who] = true
			info.Participants = append(info.Participants, who)
		}
	}
	meetings.SortParticipants(info.Participants)
	for _, err := range problems {
		info.Problems = append(info.Problems, err.Error())
	}
	return info
}

// abort tears down a session that failed to start.
func (s *session) abort() {
	for _, stream := range s.streams {
		s.rec.report(stream.Close())
	}
	s.drain()
	for _, w := range s.audio {
		s.rec.report(w.Close())
	}
	s.rec.report(s.writer.abort())
}

// drain unwinds the pipeline stage by stage so no captured audio is lost.
func (s *session) drain() {
	for _, frames := range s.frames {
		close(frames)
	}
	s.frames = nil
	s.segWG.Wait()

	// Only now can the downstream queues close: every segmenter has flushed.
	if s.diarFrames != nil {
		close(s.diarFrames)
		s.diarFrames = nil
		s.diarWG.Wait()
	}
	close(s.segments)
	s.txWG.Wait()
}

// attribute assigns each diarised line to whoever was speaking during it. It
// runs after drain, when the timeline is complete.
func (s *session) attribute(lines []Line) int {
	if s.timeline == nil {
		return 0
	}
	for i := range lines {
		if lines[i].Source != s.diarSource {
			continue
		}
		if speaker, ok := s.timeline.SpeakerAt(lines[i].Start, lines[i].End); ok {
			lines[i].Speaker = speaker + 1
		}
	}
	return s.timeline.Speakers()
}
