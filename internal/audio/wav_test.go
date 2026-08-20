package audio

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

// quantisationTolerance covers 16-bit rounding plus the conventional
// asymmetry between encoding at 32767 and decoding at 32768, which together
// cost a little over one least-significant bit.
const quantisationTolerance = 2.0 / 32767

func ramp(n int) []float32 {
	out := make([]float32, n)
	for i := range out {
		out[i] = float32(math.Sin(2 * math.Pi * float64(i) / 128))
	}
	return out
}

func assertClose(t *testing.T, got, want []float32, tolerance float32) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d samples, want %d", len(got), len(want))
	}
	for i := range want {
		if diff := got[i] - want[i]; diff > tolerance || diff < -tolerance {
			t.Fatalf("sample %d: got %f, want %f", i, got[i], want[i])
		}
	}
}

func TestWriteReadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tone.wav")
	want := ramp(4000)

	if err := WriteWAV(path, want, 16000); err != nil {
		t.Fatal(err)
	}
	got, rate, err := ReadWAV(path)
	if err != nil {
		t.Fatal(err)
	}
	if rate != 16000 {
		t.Errorf("got sample rate %d, want 16000", rate)
	}
	assertClose(t, got, want, quantisationTolerance)
}

func TestStreamingWriterPatchesSizes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stream.wav")
	want := ramp(5000)

	w, err := CreateWAV(path, 16000)
	if err != nil {
		t.Fatal(err)
	}
	// Write in uneven chunks: the real capture path never delivers round
	// numbers of samples.
	for start := 0; start < len(want); start += 333 {
		end := min(start+333, len(want))
		if err := w.Write(want[start:end]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	got, rate, err := ReadWAV(path)
	if err != nil {
		t.Fatal(err)
	}
	if rate != 16000 {
		t.Errorf("got sample rate %d, want 16000", rate)
	}
	assertClose(t, got, want, quantisationTolerance)
}

func TestReadWAVRejectsBadInput(t *testing.T) {
	dir := t.TempDir()

	if _, _, err := ReadWAV(filepath.Join(dir, "missing.wav")); err == nil {
		t.Error("expected an error for a missing file")
	}

	notRIFF := filepath.Join(dir, "bad.wav")
	if err := os.WriteFile(notRIFF, []byte("this is not audio at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadWAV(notRIFF); err == nil {
		t.Error("expected an error for a non-RIFF file")
	}
}

func TestClampsOutOfRangeSamples(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loud.wav")
	if err := WriteWAV(path, []float32{2.0, -2.0, 0}, 16000); err != nil {
		t.Fatal(err)
	}
	got, _, err := ReadWAV(path)
	if err != nil {
		t.Fatal(err)
	}
	if got[0] < 0.99 || got[1] > -0.99 {
		t.Fatalf("expected clipping to full scale, got %v", got)
	}
}

func TestResampleChangesLengthProportionally(t *testing.T) {
	in := ramp(16000)
	out := Resample(in, 16000, 8000)
	if len(out) != 8000 {
		t.Fatalf("got %d samples, want 8000", len(out))
	}
	if same := Resample(in, 16000, 16000); len(same) != len(in) {
		t.Fatalf("same-rate resample changed length to %d", len(same))
	}
}
