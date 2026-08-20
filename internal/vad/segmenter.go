// Package vad splits a continuous audio stream into utterance-sized segments
// using an adaptive energy threshold, so the ASR model only ever sees speech.
package vad

import (
	"math"
	"time"
)

const (
	frameDuration = 20 * time.Millisecond

	// noiseWindow is how far back the noise floor looks. The floor is the
	// quietest frame in that window rather than a running average: an average
	// gets dragged upwards by speech, which makes the detector go deaf when
	// recording starts in the middle of a loud meeting.
	noiseWindow = 3 * time.Second

	// A frame counts as speech above onsetRatio x the noise floor and stops
	// counting below offsetRatio x it. The gap prevents flutter at the
	// boundary of a quiet word.
	onsetRatio  = 3.0
	offsetRatio = 1.8

	// absoluteFloor keeps a silent digital stream (all zeroes, common on a
	// muted loopback) from making any tiny fluctuation look like speech.
	absoluteFloor = 1e-4
)

// Config tunes segmentation. Zero fields fall back to the defaults.
type Config struct {
	// SampleRate of the incoming audio.
	SampleRate int
	// Silence is how much trailing quiet closes a segment.
	Silence time.Duration
	// MaxSegment force-closes a segment that never hits a pause.
	MaxSegment time.Duration
	// MinSegment discards blips shorter than this.
	MinSegment time.Duration
	// PreRoll is how much audio before speech onset is kept, so segments do
	// not clip the first consonant.
	PreRoll time.Duration
}

func (c Config) withDefaults() Config {
	if c.SampleRate <= 0 {
		c.SampleRate = 16000
	}
	if c.Silence <= 0 {
		c.Silence = 700 * time.Millisecond
	}
	if c.MaxSegment <= 0 {
		c.MaxSegment = 20 * time.Second
	}
	if c.MinSegment <= 0 {
		c.MinSegment = 250 * time.Millisecond
	}
	if c.PreRoll <= 0 {
		c.PreRoll = 300 * time.Millisecond
	}
	return c
}

// SampleRate is the rate Segment durations are computed against; it matches
// the rate every capture stream is resampled to.
const SampleRate = 16000

// Segment is one detected utterance.
type Segment struct {
	// Samples is owned by the receiver; the segmenter never reuses it.
	Samples []float32
	// Start is the offset from the beginning of the stream.
	Start time.Duration
}

// Segmenter turns a sample stream into Segments. It is not safe for
// concurrent use: feed it from a single goroutine.
type Segmenter struct {
	cfg   Config
	emit  func(Segment)
	frame int // samples per analysis frame

	buf      []float32     // audio held back, starting at bufStart
	bufStart time.Duration // stream offset of buf[0]
	consumed time.Duration // stream offset of the next unseen sample

	pending []float32 // samples not yet forming a whole frame

	energies []float64 // ring of recent frame energies, for the noise floor
	next     int       // write cursor into energies
	filled   int       // how much of the ring is valid

	inSpeech bool
	silence  time.Duration // trailing silence inside the current segment
	speech   time.Duration // speech inside the current segment
}

// New creates a Segmenter that calls emit for each utterance. emit runs on the
// calling goroutine, so a slow consumer must hand the segment off elsewhere.
func New(cfg Config, emit func(Segment)) *Segmenter {
	cfg = cfg.withDefaults()
	return &Segmenter{
		cfg:      cfg,
		emit:     emit,
		frame:    cfg.SampleRate * int(frameDuration/time.Millisecond) / 1000,
		energies: make([]float64, int(noiseWindow/frameDuration)),
	}
}

// Write feeds captured samples. The slice may be reused by the caller once
// Write returns.
func (s *Segmenter) Write(samples []float32) {
	s.pending = append(s.pending, samples...)
	for len(s.pending) >= s.frame {
		s.processFrame(s.pending[:s.frame])
		s.pending = s.pending[s.frame:]
	}
	// Reclaim the slice head once it has drained, so pending cannot creep.
	if len(s.pending) == 0 {
		s.pending = s.pending[:0]
	}
}

// Flush closes any in-progress segment. Call it when capture stops.
func (s *Segmenter) Flush() {
	if len(s.pending) > 0 {
		// Pad the tail out to a whole frame so the last words survive.
		tail := make([]float32, s.frame)
		copy(tail, s.pending)
		s.processFrame(tail)
		s.pending = s.pending[:0]
	}
	if s.inSpeech {
		s.closeSegment()
	}
	s.reset()
}

func (s *Segmenter) processFrame(frame []float32) {
	energy := rms(frame)
	speech := s.classify(energy)

	s.buf = append(s.buf, frame...)
	s.consumed += frameDuration

	switch {
	case speech && !s.inSpeech:
		s.inSpeech = true
		s.silence = 0
		s.speech = frameDuration
		s.trimToPreRoll()
	case speech:
		s.silence = 0
		s.speech += frameDuration
	case s.inSpeech:
		s.silence += frameDuration
		if s.silence >= s.cfg.Silence {
			s.closeSegment()
			return
		}
	default:
		// Idle: keep only enough history to cover the next onset's pre-roll.
		s.trimToPreRoll()
	}

	if s.inSpeech && s.consumed-s.bufStart >= s.cfg.MaxSegment {
		s.closeSegment()
	}
}

// classify records the frame's energy and reports whether it is speech.
func (s *Segmenter) classify(energy float64) bool {
	s.energies[s.next] = energy
	s.next = (s.next + 1) % len(s.energies)
	if s.filled < len(s.energies) {
		s.filled++
	}

	floor := max(s.quietestRecentFrame(), absoluteFloor)
	ratio := onsetRatio
	if s.inSpeech {
		ratio = offsetRatio
	}
	return energy > floor*ratio
}

func (s *Segmenter) quietestRecentFrame() float64 {
	quietest := s.energies[0]
	for _, e := range s.energies[1:s.filled] {
		if e < quietest {
			quietest = e
		}
	}
	return quietest
}

// trimToPreRoll drops buffered audio older than the pre-roll window.
func (s *Segmenter) trimToPreRoll() {
	keep := s.durationToSamples(s.cfg.PreRoll)
	if len(s.buf) <= keep {
		return
	}
	drop := len(s.buf) - keep
	s.buf = append(s.buf[:0], s.buf[drop:]...)
	s.bufStart += s.samplesToDuration(drop)
}

func (s *Segmenter) closeSegment() {
	// Hand back the trailing silence minus a short tail, which keeps trailing
	// consonants without feeding the model a second of room tone.
	tail := s.durationToSamples(s.silence)
	if pad := s.durationToSamples(150 * time.Millisecond); tail > pad {
		tail -= pad
	} else {
		tail = 0
	}
	body := s.buf[:len(s.buf)-tail]

	// Gate on detected speech, not buffer length: pre-roll and tail padding
	// would otherwise push a 50 ms cough over the threshold.
	if s.speech >= s.cfg.MinSegment {
		segment := make([]float32, len(body))
		copy(segment, body)
		s.emit(Segment{Samples: segment, Start: s.bufStart})
	}

	s.inSpeech = false
	s.silence = 0
	s.speech = 0
	s.buf = s.buf[:0]
	s.bufStart = s.consumed
}

func (s *Segmenter) reset() {
	s.buf = s.buf[:0]
	s.bufStart = s.consumed
	s.inSpeech = false
	s.silence = 0
	s.speech = 0
}

func (s *Segmenter) durationToSamples(d time.Duration) int {
	return int(d * time.Duration(s.cfg.SampleRate) / time.Second)
}

func (s *Segmenter) samplesToDuration(n int) time.Duration {
	return time.Duration(n) * time.Second / time.Duration(s.cfg.SampleRate)
}

func rms(frame []float32) float64 {
	var sum float64
	for _, v := range frame {
		sum += float64(v) * float64(v)
	}
	if len(frame) == 0 {
		return 0
	}
	return math.Sqrt(sum / float64(len(frame)))
}

// Duration is how much audio the segment covers.
func (s Segment) Duration() time.Duration {
	return time.Duration(len(s.Samples)) * time.Second / SampleRate
}
