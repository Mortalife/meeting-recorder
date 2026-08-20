package mel

import (
	"math"
	"testing"
)

// A pure tone should put essentially all of its energy in the mel bins whose
// triangles cover its frequency. This catches the classic frontend bugs --
// a mis-scaled filterbank, an off-by-one in the bin centres, or an FFT that
// mangles the frequency axis -- without needing reference features.
func TestToneLandsInExpectedBin(t *testing.T) {
	const freq = 1000.0
	pcm := make([]float32, SampleRate)
	for i := range pcm {
		pcm[i] = float32(math.Sin(2 * math.Pi * freq * float64(i) / SampleRate))
	}

	features := New().Compute(pcm)
	frames := Frames(len(pcm))
	if got := len(features); got != frames*Bins {
		t.Fatalf("feature length = %d, want %d", got, frames*Bins)
	}

	// Look at a frame well inside the signal, away from the padded edges.
	row := features[(frames/2)*Bins : (frames/2+1)*Bins]
	peak := 0
	for b, v := range row {
		if v > row[peak] {
			peak = b
		}
	}

	// Which mel bin should that be? Find the filter whose centre is nearest.
	melMax := hzToMel(SampleRate / 2.0)
	want, best := 0, math.Inf(1)
	for b := 0; b < Bins; b++ {
		centre := melToHz(melMax * float64(b+1) / float64(Bins+1))
		if d := math.Abs(centre - freq); d < best {
			want, best = b, d
		}
	}
	if peak < want-1 || peak > want+1 {
		t.Errorf("peak mel bin = %d, want within 1 of %d", peak, want)
	}
}

// Silence must produce the log guard floor, not -Inf or NaN. Sortformer sees a
// lot of silence in a meeting, and a NaN here would poison the speaker cache
// for the rest of the session.
func TestSilenceIsFiniteFloor(t *testing.T) {
	features := New().Compute(make([]float32, SampleRate))
	floor := float32(math.Log(logGuard))
	for i, v := range features {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("feature %d is %v", i, v)
		}
		if v != floor {
			t.Fatalf("feature %d = %v, want the log guard floor %v", i, v, floor)
		}
	}
}

// The frame count drives every timestamp downstream, and the centred STFT
// makes it n/hop+1 rather than the uncentred (n-window)/hop+1.
func TestFrameCountMatchesCentredSTFT(t *testing.T) {
	for _, tc := range []struct{ samples, want int }{
		{0, 0},
		{SampleRate, 101},         // 1 second
		{SampleRate * 10, 1001},   // 10 seconds
		{125 * 8 * HopSize, 1001}, // one Sortformer chunk plus right context
	} {
		if got := Frames(tc.samples); got != tc.want {
			t.Errorf("Frames(%d) = %d, want %d", tc.samples, got, tc.want)
		}
		if tc.samples > 0 {
			if got := len(New().Compute(make([]float32, tc.samples))) / Bins; got != tc.want {
				t.Errorf("Compute produced %d frames for %d samples, want %d", got, tc.samples, tc.want)
			}
		}
	}
}
