package vad

import (
	"math"
	"testing"
	"time"
)

const testRate = 16000

// tone builds `d` worth of a 300 Hz carrier amplitude-modulated at 4 Hz. The
// modulation matters: a constant-amplitude sine is indistinguishable from
// steady noise to any energy detector, whereas real speech has syllable-rate
// dips that let the noise floor stay put underneath it.
func tone(d time.Duration, amplitude float64) []float32 {
	n := int(d * testRate / time.Second)
	out := make([]float32, n)
	for i := range out {
		t := float64(i) / testRate
		envelope := 0.55 + 0.45*math.Sin(2*math.Pi*4*t)
		out[i] = float32(amplitude * envelope * math.Sin(2*math.Pi*300*t))
	}
	return out
}

func silence(d time.Duration) []float32 {
	return make([]float32, int(d*testRate/time.Second))
}

func collect(t *testing.T, cfg Config, chunks ...[]float32) []Segment {
	t.Helper()
	cfg.SampleRate = testRate
	var got []Segment
	s := New(cfg, func(seg Segment) { got = append(got, seg) })
	for _, c := range chunks {
		s.Write(c)
	}
	s.Flush()
	return got
}

func TestSplitsOnSilence(t *testing.T) {
	segments := collect(t, Config{},
		silence(500*time.Millisecond),
		tone(1500*time.Millisecond, 0.3),
		silence(1200*time.Millisecond),
		tone(1500*time.Millisecond, 0.3),
		silence(1200*time.Millisecond),
	)

	if len(segments) != 2 {
		t.Fatalf("got %d segments, want 2", len(segments))
	}
	for i, seg := range segments {
		d := time.Duration(len(seg.Samples)) * time.Second / testRate
		if d < 1200*time.Millisecond || d > 2600*time.Millisecond {
			t.Errorf("segment %d duration %s outside expected range", i, d)
		}
	}
	if segments[0].Start > 700*time.Millisecond {
		t.Errorf("first segment starts at %s, want pre-roll near 0.5s", segments[0].Start)
	}
	if segments[1].Start < 2*time.Second {
		t.Errorf("second segment starts at %s, want >2s", segments[1].Start)
	}
}

func TestPureSilenceProducesNothing(t *testing.T) {
	if got := collect(t, Config{}, silence(5*time.Second)); len(got) != 0 {
		t.Fatalf("got %d segments from silence, want 0", len(got))
	}
}

func TestMaxSegmentForcesCut(t *testing.T) {
	segments := collect(t, Config{MaxSegment: 2 * time.Second},
		tone(9*time.Second, 0.3),
		silence(1200*time.Millisecond),
	)
	if len(segments) < 4 {
		t.Fatalf("got %d segments, want continuous speech chopped into >=4", len(segments))
	}
	for i, seg := range segments {
		d := time.Duration(len(seg.Samples)) * time.Second / testRate
		if d > 2500*time.Millisecond {
			t.Errorf("segment %d is %s, exceeds the 2s cap", i, d)
		}
	}
}

func TestShortBlipDiscarded(t *testing.T) {
	segments := collect(t, Config{},
		silence(500*time.Millisecond),
		tone(80*time.Millisecond, 0.4),
		silence(1500*time.Millisecond),
	)
	if len(segments) != 0 {
		t.Fatalf("got %d segments, want the sub-minimum blip dropped", len(segments))
	}
}

func TestFlushClosesOpenSegment(t *testing.T) {
	segments := collect(t, Config{},
		silence(400*time.Millisecond),
		tone(1500*time.Millisecond, 0.3),
	)
	if len(segments) != 1 {
		t.Fatalf("got %d segments, want the in-progress one flushed", len(segments))
	}
}
