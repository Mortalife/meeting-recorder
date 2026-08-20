package diar

import (
	"sort"
	"time"
)

// Timeline accumulates the turns produced by successive Feed calls into one
// picture of who spoke when.
//
// It exists because Feed reports turns a chunk at a time, and a speaker still
// talking when a chunk ends is reported as two turns meeting exactly at the
// chunk boundary. Stitching those back together is not something the caller
// should have to know about.
type Timeline struct {
	// bySpeaker holds each speaker's turns, sorted and non-overlapping.
	bySpeaker map[int][]Segment
	mergeGap  time.Duration
}

// NewTimeline returns an empty timeline. Turns by the same speaker separated
// by less than mergeGap are treated as one continuous turn.
func NewTimeline(mergeGap time.Duration) *Timeline {
	return &Timeline{bySpeaker: map[int][]Segment{}, mergeGap: mergeGap}
}

// Add records turns, merging them into what is already known.
func (t *Timeline) Add(segments ...Segment) {
	for _, seg := range segments {
		if seg.End <= seg.Start {
			continue
		}
		t.bySpeaker[seg.Speaker] = insertMerged(t.bySpeaker[seg.Speaker], seg, t.mergeGap)
	}
}

// insertMerged places seg into a sorted, non-overlapping list, absorbing any
// turns it touches.
func insertMerged(turns []Segment, seg Segment, gap time.Duration) []Segment {
	at := sort.Search(len(turns), func(i int) bool { return turns[i].Start >= seg.Start })

	// Absorb the preceding turn if it reaches this one.
	if at > 0 && turns[at-1].End+gap >= seg.Start {
		at--
		seg.Start = turns[at].Start
		seg.End = max(seg.End, turns[at].End)
	}
	// Absorb every following turn this one now reaches.
	end := at
	for end < len(turns) && turns[end].Start <= seg.End+gap {
		seg.End = max(seg.End, turns[end].End)
		end++
	}
	return append(turns[:at], append([]Segment{seg}, turns[end:]...)...)
}

// Segments returns every turn in chronological order.
func (t *Timeline) Segments() []Segment {
	var out []Segment
	for _, turns := range t.bySpeaker {
		out = append(out, turns...)
	}
	sortSegments(out)
	return out
}

// Speakers reports how many distinct speakers were heard.
func (t *Timeline) Speakers() int { return len(t.bySpeaker) }

// SpeakerAt names whoever did most of the talking between start and end,
// which is how a transcribed utterance gets attributed. It reports false when
// the span overlaps no known turn at all -- diarisation and the recogniser
// disagree often enough at the edges that the caller needs to handle it.
func (t *Timeline) SpeakerAt(start, end time.Duration) (int, bool) {
	if end <= start {
		return 0, false
	}
	best, bestOverlap := 0, time.Duration(0)
	for speaker, turns := range t.bySpeaker {
		var total time.Duration
		for _, turn := range turns {
			if turn.Start >= end {
				break
			}
			if overlap := min(turn.End, end) - max(turn.Start, start); overlap > 0 {
				total += overlap
			}
		}
		// Ties go to the lower speaker index so the result is deterministic
		// regardless of map iteration order.
		if total > bestOverlap || (total == bestOverlap && total > 0 && speaker < best) {
			best, bestOverlap = speaker, total
		}
	}
	return best, bestOverlap > 0
}

// Span is a stretch of one segment attributed to a single speaker. Speaker is
// UnknownSpeaker when nobody was identified over that stretch.
type Span struct {
	Speaker int
	Start   time.Duration
	End     time.Duration
}

// UnknownSpeaker marks a span diarisation could not attribute.
const UnknownSpeaker = -1

// Split divides [start, end) into consecutive single-speaker spans.
//
// This exists because voice activity detection and diarisation disagree about
// where an utterance ends. The segmenter cuts on silence, and in a real
// conversation the pause between two people is usually shorter than that
// threshold -- so a single detected utterance routinely contains two speakers.
// Transcribing it whole and labelling it with whoever talked most loses the
// other speaker entirely.
//
// Runs shorter than minRun are absorbed into their neighbour, so a brief
// "mhm" over somebody else does not chop the speaker's sentence in three.
func (t *Timeline) Split(start, end, minRun time.Duration) []Span {
	if end <= start {
		return nil
	}

	// Label each frame, then group equal neighbours. Working frame by frame
	// keeps overlapping speech simple: whoever owns the frame owns it.
	frames := int((end - start + FrameStride - 1) / FrameStride)
	var spans []Span
	for i := 0; i < frames; i++ {
		from := start + time.Duration(i)*FrameStride
		to := min(from+FrameStride, end)

		speaker := UnknownSpeaker
		if s, ok := t.SpeakerAt(from, to); ok {
			speaker = s
		}
		if n := len(spans); n > 0 && spans[n-1].Speaker == speaker {
			spans[n-1].End = to
			continue
		}
		spans = append(spans, Span{Speaker: speaker, Start: from, End: to})
	}

	return absorbShortRuns(spans, minRun)
}

// absorbShortRuns merges spans below minRun into whichever neighbour is
// longer, repeating until every remaining span is long enough or only one is
// left.
func absorbShortRuns(spans []Span, minRun time.Duration) []Span {
	for len(spans) > 1 {
		// Merge the shortest offender first: doing it in order would let one
		// brief interjection cascade into its neighbours.
		shortest, length := -1, time.Duration(0)
		for i, span := range spans {
			if d := span.End - span.Start; d < minRun && (shortest < 0 || d < length) {
				shortest, length = i, d
			}
		}
		if shortest < 0 {
			break
		}

		into := shortest - 1
		if shortest == 0 {
			into = 1
		} else if shortest+1 < len(spans) {
			before := spans[shortest-1].End - spans[shortest-1].Start
			after := spans[shortest+1].End - spans[shortest+1].Start
			if after > before {
				into = shortest + 1
			}
		}
		spans[into].Start = min(spans[into].Start, spans[shortest].Start)
		spans[into].End = max(spans[into].End, spans[shortest].End)
		spans = append(spans[:shortest], spans[shortest+1:]...)
	}
	return spans
}
