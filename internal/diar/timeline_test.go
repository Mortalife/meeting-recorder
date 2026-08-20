package diar

import (
	"testing"
	"time"
)

func seg(speaker int, start, end float64) Segment {
	return Segment{
		Speaker: speaker,
		Start:   time.Duration(start * float64(time.Second)),
		End:     time.Duration(end * float64(time.Second)),
	}
}

// A speaker still talking when a chunk ends is reported as two turns meeting
// exactly at the boundary. They must come back out as one.
func TestChunkBoundarySplitIsMerged(t *testing.T) {
	tl := NewTimeline(50 * time.Millisecond)
	tl.Add(seg(1, 8.49, 9.92))
	tl.Add(seg(1, 9.92, 11.20))

	got := tl.Segments()
	if len(got) != 1 {
		t.Fatalf("got %d segments, want 1: %v", len(got), got)
	}
	if want := seg(1, 8.49, 11.20); got[0] != want {
		t.Errorf("merged segment = %v, want %v", got[0], want)
	}
}

// Two speakers talking over each other must stay separate turns, however much
// they overlap in time.
func TestOverlappingSpeakersStaySeparate(t *testing.T) {
	tl := NewTimeline(50 * time.Millisecond)
	tl.Add(seg(0, 5.77, 8.08), seg(1, 5.21, 6.16))

	if got := tl.Segments(); len(got) != 2 {
		t.Fatalf("got %d segments, want 2: %v", len(got), got)
	}
	if tl.Speakers() != 2 {
		t.Errorf("Speakers() = %d, want 2", tl.Speakers())
	}
}

// Turns arriving out of order, and a turn that bridges two existing ones, must
// still produce a sorted non-overlapping list.
func TestOutOfOrderAndBridgingTurns(t *testing.T) {
	tl := NewTimeline(50 * time.Millisecond)
	tl.Add(seg(0, 10, 12), seg(0, 0, 2), seg(0, 5, 6))
	tl.Add(seg(0, 1.5, 5.5)) // bridges the first two

	got := tl.Segments()
	if len(got) != 2 {
		t.Fatalf("got %d segments, want 2: %v", len(got), got)
	}
	if want := seg(0, 0, 6); got[0] != want {
		t.Errorf("bridged segment = %v, want %v", got[0], want)
	}
	if want := seg(0, 10, 12); got[1] != want {
		t.Errorf("second segment = %v, want %v", got[1], want)
	}
}

// Attribution picks whoever did most of the talking, not merely whoever
// started first.
func TestSpeakerAtPicksDominantSpeaker(t *testing.T) {
	tl := NewTimeline(50 * time.Millisecond)
	tl.Add(seg(0, 0, 3.2), seg(1, 3.0, 10))

	if got, ok := tl.SpeakerAt(seg(0, 2.9, 9).Start, seg(0, 2.9, 9).End); !ok || got != 1 {
		t.Errorf("SpeakerAt = %d, %v; want 1, true", got, ok)
	}
	if got, ok := tl.SpeakerAt(0, time.Second); !ok || got != 0 {
		t.Errorf("SpeakerAt = %d, %v; want 0, true", got, ok)
	}
}

// An utterance the diariser heard nothing during must be reported as unknown
// rather than silently attributed to speaker 0.
func TestSpeakerAtReportsUnknown(t *testing.T) {
	tl := NewTimeline(50 * time.Millisecond)
	tl.Add(seg(0, 0, 3))

	if _, ok := tl.SpeakerAt(10*time.Second, 12*time.Second); ok {
		t.Error("SpeakerAt reported a speaker for a span with no turns")
	}
	if _, ok := tl.SpeakerAt(time.Second, time.Second); ok {
		t.Error("SpeakerAt reported a speaker for an empty span")
	}
}

// The case that motivates Split: one detected utterance containing a handover
// between two speakers, because the pause between them was too short for the
// segmenter to cut on.
func TestSplitSeparatesAHandover(t *testing.T) {
	tl := NewTimeline(FrameStride)
	tl.Add(seg(0, 0, 6), seg(1, 6, 14))

	spans := tl.Split(0, 14*time.Second, 500*time.Millisecond)
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2: %v", len(spans), spans)
	}
	if spans[0].Speaker != 0 || spans[1].Speaker != 1 {
		t.Errorf("speakers = %d, %d; want 0, 1", spans[0].Speaker, spans[1].Speaker)
	}
	// The boundary should land near the handover, within a frame.
	if d := spans[0].End - 6*time.Second; d < -FrameStride || d > FrameStride {
		t.Errorf("boundary at %v, want within one frame of 6s", spans[0].End)
	}
	if spans[0].Start != 0 || spans[1].End != 14*time.Second {
		t.Errorf("spans do not cover the utterance: %v", spans)
	}
}

// A brief interjection must not chop the speaker's sentence into three pieces,
// because each piece would be transcribed separately and read as fragments.
func TestSplitAbsorbsBriefInterjections(t *testing.T) {
	tl := NewTimeline(FrameStride)
	tl.Add(seg(0, 0, 10))
	tl.Add(seg(1, 4.0, 4.2)) // a 200 ms "mhm" over the top

	spans := tl.Split(0, 10*time.Second, 500*time.Millisecond)
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1: %v", len(spans), spans)
	}
	if spans[0].Speaker != 0 {
		t.Errorf("speaker = %d, want 0", spans[0].Speaker)
	}
}

// Spans must tile the requested range exactly: any gap or overlap would mean
// audio transcribed twice or not at all.
func TestSplitTilesTheRange(t *testing.T) {
	tl := NewTimeline(FrameStride)
	tl.Add(seg(0, 0, 3), seg(1, 3.5, 7), seg(0, 7, 9))

	spans := tl.Split(0, 9*time.Second, 400*time.Millisecond)
	if len(spans) == 0 {
		t.Fatal("no spans")
	}
	if spans[0].Start != 0 {
		t.Errorf("first span starts at %v, want 0", spans[0].Start)
	}
	if last := spans[len(spans)-1]; last.End != 9*time.Second {
		t.Errorf("last span ends at %v, want 9s", last.End)
	}
	for i := 1; i < len(spans); i++ {
		if spans[i].Start != spans[i-1].End {
			t.Errorf("gap or overlap between %v and %v", spans[i-1], spans[i])
		}
	}
}

// A stretch nobody was identified during is still returned, so its audio is
// transcribed rather than dropped.
func TestSplitKeepsUnattributedAudio(t *testing.T) {
	tl := NewTimeline(FrameStride)
	tl.Add(seg(0, 0, 2))

	spans := tl.Split(0, 8*time.Second, 500*time.Millisecond)
	var covered time.Duration
	for _, span := range spans {
		covered += span.End - span.Start
	}
	if covered != 8*time.Second {
		t.Errorf("spans cover %v, want the whole 8s", covered)
	}
	if len(spans) < 2 || spans[len(spans)-1].Speaker != UnknownSpeaker {
		t.Errorf("expected a trailing unattributed span, got %v", spans)
	}
}
