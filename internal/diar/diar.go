// Package diar performs streaming speaker diarisation with NVIDIA's Sortformer
// model.
//
// Sortformer is end-to-end: one graph does voice activity detection, speaker
// change detection, overlap handling and speaker attribution together, so
// there is no separate embedding model and no clustering step. What the ONNX
// graph does not do is manage its own streaming state -- the arrival-order
// speaker cache that keeps speaker identities stable over a long meeting lives
// outside the graph, and is implemented here.
//
// The model attributes speech to at most four speakers and degrades on
// recordings with more.
package diar

import (
	"math"
	"sort"
	"time"

	"meeting-recorder/internal/mel"
)

const (
	// Speakers is the model's hard speaker limit.
	Speakers = 4
	// SampleRate is the only rate the model accepts.
	SampleRate = mel.SampleRate
	// FrameStride is the duration one output frame covers.
	FrameStride = 80 * time.Millisecond

	embedDim = 512
	// subsampling is how many mel frames the pre-encoder folds into one
	// output frame: 8 frames of 10 ms each.
	subsampling = 8
)

// Segment is one speaker's turn. Speaker is a stable index in [0, Speakers),
// assigned in order of first appearance.
type Segment struct {
	Speaker int
	Start   time.Duration
	End     time.Duration
}

// Config controls how the model's per-frame probabilities become segments.
// The zero value is not useful; start from CallhomeConfig.
type Config struct {
	// Onset and Offset are the probabilities at which a speaker turn starts
	// and stops. Keeping Offset below Onset gives hysteresis, so a speaker
	// dipping briefly below the threshold does not shatter into fragments.
	Onset  float32
	Offset float32

	// PadOnset and PadOffset widen every segment outwards. Speech tends to
	// start slightly before the model is confident about it.
	PadOnset  time.Duration
	PadOffset time.Duration

	// MinDurationOn drops segments shorter than this; MinDurationOff merges
	// segments separated by less than this.
	MinDurationOn  time.Duration
	MinDurationOff time.Duration

	// MedianWindow smooths the probability track over this many frames. It
	// must be odd for the median to be well defined.
	MedianWindow int
}

// CallhomeConfig is NVIDIA's tuning for telephone-style conversation, taken
// from diar_streaming_sortformer_4spk-v2_callhome-part1.yaml. It is the
// closest published tuning to a two-to-four person meeting call.
func CallhomeConfig() Config {
	return Config{
		Onset:          0.641,
		Offset:         0.561,
		PadOnset:       229 * time.Millisecond,
		PadOffset:      79 * time.Millisecond,
		MinDurationOn:  511 * time.Millisecond,
		MinDurationOff: 296 * time.Millisecond,
		MedianWindow:   11,
	}
}

// DIHARD3Config is NVIDIA's tuning for the DIHARD III corpus, which covers
// wideband and far-field recordings rather than telephone speech. It keeps far
// shorter turns than CallhomeConfig, so it detects brief interjections that
// Callhome's half-second minimum discards.
func DIHARD3Config() Config {
	return Config{
		Onset:          0.56,
		Offset:         1.0,
		PadOnset:       63 * time.Millisecond,
		PadOffset:      2 * time.Millisecond,
		MinDurationOn:  7 * time.Millisecond,
		MinDurationOff: 151 * time.Millisecond,
		MedianWindow:   11,
	}
}

// matrix is a row-major frame table: rows of cols values each. The whole
// pipeline is small dense 2-D arithmetic, and a flat slice with an explicit
// stride keeps that readable without pulling in a linear algebra dependency.
type matrix struct {
	data []float32
	rows int
	cols int
}

func newMatrix(rows, cols int) matrix {
	return matrix{data: make([]float32, rows*cols), rows: rows, cols: cols}
}

func (m matrix) row(i int) []float32 { return m.data[i*m.cols : (i+1)*m.cols] }

func (m matrix) at(i, j int) float32 { return m.data[i*m.cols+j] }

func (m *matrix) set(i, j int, v float32) { m.data[i*m.cols+j] = v }

// rowsFrom returns a view of rows [from, to). It shares storage with m.
func (m matrix) rowsFrom(from, to int) matrix {
	return matrix{data: m.data[from*m.cols : to*m.cols], rows: to - from, cols: m.cols}
}

// concatRows stacks b under a. It always allocates, so neither input aliases
// the result -- the streaming state is repeatedly sliced and re-stacked, and
// sharing storage there invites aliasing bugs that only show up mid-meeting.
func concatRows(a, b matrix) matrix {
	if a.rows == 0 {
		return matrix{data: append([]float32(nil), b.data...), rows: b.rows, cols: b.cols}
	}
	if b.rows == 0 {
		return matrix{data: append([]float32(nil), a.data...), rows: a.rows, cols: a.cols}
	}
	out := newMatrix(a.rows+b.rows, a.cols)
	copy(out.data, a.data)
	copy(out.data[a.rows*a.cols:], b.data)
	return out
}

// medianFilter smooths each speaker's probability track independently. A
// single noisy frame in the middle of a turn is the common failure this
// removes; without it the binariser cuts turns into confetti.
func medianFilter(preds matrix, window int) matrix {
	if window <= 1 || preds.rows == 0 {
		return preds
	}
	half := window / 2
	out := newMatrix(preds.rows, preds.cols)
	buf := make([]float32, 0, window)
	for spk := 0; spk < preds.cols; spk++ {
		for t := 0; t < preds.rows; t++ {
			start := max(t-half, 0)
			end := min(t+half+1, preds.rows)
			buf = buf[:0]
			for i := start; i < end; i++ {
				buf = append(buf, preds.at(i, spk))
			}
			sortFloats(buf)
			out.set(t, spk, buf[len(buf)/2])
		}
	}
	return out
}

// binarize turns the smoothed probability track into segments, applying
// hysteresis, padding, and the minimum duration rules. Offsets are relative to
// the first frame of preds.
func (c Config) binarize(preds matrix) []Segment {
	var segments []Segment
	for spk := 0; spk < preds.cols; spk++ {
		var (
			turns    []Segment
			inTurn   bool
			turnFrom int
		)
		closeTurn := func(end int) {
			start := time.Duration(turnFrom)*FrameStride - c.PadOnset
			start = max(start, 0)
			stop := time.Duration(end)*FrameStride + c.PadOffset
			if stop-start >= c.MinDurationOn {
				turns = append(turns, Segment{Speaker: spk, Start: start, End: stop})
			}
		}

		for t := 0; t < preds.rows; t++ {
			p := preds.at(t, spk)
			switch {
			case !inTurn && p >= c.Onset:
				inTurn, turnFrom = true, t
			case inTurn && p < c.Offset:
				inTurn = false
				closeTurn(t)
			}
		}
		if inTurn {
			closeTurn(preds.rows)
		}

		// Merge turns separated by less than MinDurationOff. Padding can
		// leave adjacent turns overlapping, which counts as a zero gap.
		for _, turn := range turns {
			if n := len(segments); n > 0 && segments[n-1].Speaker == spk {
				if gap := turn.Start - segments[n-1].End; gap < c.MinDurationOff {
					segments[n-1].End = max(segments[n-1].End, turn.End)
					continue
				}
			}
			segments = append(segments, turn)
		}
	}
	sortSegments(segments)
	return segments
}

func sortFloats(v []float32) {
	// Insertion sort: the median window is ~11 elements, where this beats a
	// general sort and allocates nothing.
	for i := 1; i < len(v); i++ {
		x := v[i]
		j := i - 1
		for j >= 0 && v[j] > x {
			v[j+1] = v[j]
			j--
		}
		v[j+1] = x
	}
}

// sortSegments orders turns as a reader expects them: by time, and by speaker
// where two speakers start on the same frame.
func sortSegments(s []Segment) {
	sort.SliceStable(s, func(i, j int) bool {
		if s[i].Start != s[j].Start {
			return s[i].Start < s[j].Start
		}
		return s[i].Speaker < s[j].Speaker
	})
}

func logf(v float32) float32 { return float32(math.Log(float64(v))) }
