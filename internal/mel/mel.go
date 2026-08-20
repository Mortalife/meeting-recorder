// Package mel computes the log-mel spectrogram that NVIDIA's NeMo models take
// as input.
//
// This deliberately duplicates work that nemo128.onnx already does for the
// Parakeet recogniser, because the two models want different features.
// Parakeet's preprocessor is configured normalize='per_feature', so its output
// is standardised to zero mean and unit variance per mel bin; Sortformer's is
// configured normalize='NA' and wants the raw log-mel. Feeding one model the
// other's features fails silently -- the graph runs happily and returns
// confident nonsense -- so the two frontends are kept separate on purpose.
package mel

import "math"

const (
	// SampleRate is the only rate these models accept.
	SampleRate = 16000
	// Bins is the mel filterbank size.
	Bins = 128
	// HopSize is the sample advance between frames, so one frame covers
	// HopSize/SampleRate = 10 ms. Callers converting between samples and
	// frames need it.
	HopSize = 160

	fftSize    = 512
	windowSize = 400
	specBins   = fftSize/2 + 1

	// preemphasis and logGuard mirror NeMo's AudioToMelSpectrogramPreprocessor
	// defaults: preemph=0.97 and log_zero_guard_value=2**-24.
	preemphasis = 0.97
	logGuard    = 5.9604645e-8
)

// Frontend holds the precomputed window and filterbank. It is safe to reuse
// across calls but not across goroutines, since Compute writes to scratch.
type Frontend struct {
	window []float32   // Hann, zero-padded to fftSize and centred
	basis  [][]float32 // Bins x specBins, Slaney-normalised
	fft    *fft

	// Scratch buffers, grown on demand rather than reallocated per frame.
	padded []float32
	frame  []complex128
	power  []float32
}

// New builds a frontend. The filterbank and twiddle factors depend only on
// constants, so this is pure setup.
func New() *Frontend {
	return &Frontend{
		window: hannPadded(),
		basis:  filterbank(),
		fft:    newFFT(fftSize),
		frame:  make([]complex128, fftSize),
		power:  make([]float32, specBins),
	}
}

// Frames reports how many mel frames Compute will produce for n samples.
// STFT centring pads fftSize/2 on each side, which is what makes this n/hop+1
// rather than the (n-window)/hop+1 you would get from an uncentred transform.
func Frames(n int) int {
	if n <= 0 {
		return 0
	}
	return n/HopSize + 1
}

// Compute returns the log-mel spectrogram of pcm as a time-major slice of
// Frames(len(pcm)) rows of Bins values -- the layout Sortformer's `chunk`
// input expects, rather than the channel-major layout NeMo's ONNX
// preprocessor emits.
func (f *Frontend) Compute(pcm []float32) []float32 {
	frames := Frames(len(pcm))
	out := make([]float32, frames*Bins)
	if frames == 0 {
		return out
	}

	// Pre-emphasis, then centre padding, in one pass into the scratch buffer.
	pad := fftSize / 2
	need := len(pcm) + 2*pad
	if cap(f.padded) < need {
		f.padded = make([]float32, need)
	}
	f.padded = f.padded[:need]
	clear(f.padded)
	for i, v := range pcm {
		if i > 0 {
			v -= preemphasis * pcm[i-1]
		}
		f.padded[pad+i] = v
	}

	for t := 0; t < frames; t++ {
		start := t * HopSize
		for i := 0; i < fftSize; i++ {
			var v float32
			if start+i < len(f.padded) {
				v = f.padded[start+i] * f.window[i]
			}
			f.frame[i] = complex(float64(v), 0)
		}
		f.fft.transform(f.frame)

		// NeMo uses mag_power=2.0, so the spectrogram is |X|^2.
		for k := 0; k < specBins; k++ {
			re, im := real(f.frame[k]), imag(f.frame[k])
			f.power[k] = float32(re*re + im*im)
		}

		row := out[t*Bins : (t+1)*Bins]
		for b := 0; b < Bins; b++ {
			var sum float32
			for k, w := range f.basis[b] {
				if w != 0 {
					sum += w * f.power[k]
				}
			}
			row[b] = float32(math.Log(float64(sum) + logGuard))
		}
	}
	return out
}

// hannPadded builds a periodic Hann window of windowSize centred inside a
// zero-padded buffer of fftSize, which is what librosa's pad_center does and
// what torch.stft does with win_length < n_fft.
func hannPadded() []float32 {
	w := make([]float32, fftSize)
	offset := (fftSize - windowSize) / 2
	for i := 0; i < windowSize; i++ {
		w[offset+i] = float32(0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(windowSize)))
	}
	return w
}

// Slaney mel scale: linear below 1 kHz, logarithmic above.
const (
	melLinearStep = 200.0 / 3.0
	melMinLogHz   = 1000.0
	melMinLogMel  = melMinLogHz / melLinearStep
	melLogStep    = 0.06875177742094912 // ln(6.4) / 27
)

func hzToMel(hz float64) float64 {
	if hz < melMinLogHz {
		return hz / melLinearStep
	}
	return melMinLogMel + math.Log(hz/melMinLogHz)/melLogStep
}

func melToHz(m float64) float64 {
	if m < melMinLogMel {
		return m * melLinearStep
	}
	return melMinLogHz * math.Exp((m-melMinLogMel)*melLogStep)
}

// filterbank builds librosa's triangular mel basis with Slaney area
// normalisation, matching librosa.filters.mel(norm='slaney', htk=False).
func filterbank() [][]float32 {
	melMax := hzToMel(SampleRate / 2.0)
	points := make([]float64, Bins+2)
	for i := range points {
		points[i] = melToHz(melMax * float64(i) / float64(Bins+1))
	}

	freqs := make([]float64, specBins)
	for k := range freqs {
		freqs[k] = float64(k) * SampleRate / fftSize
	}

	basis := make([][]float32, Bins)
	for b := 0; b < Bins; b++ {
		lowerWidth := points[b+1] - points[b]
		upperWidth := points[b+2] - points[b+1]
		// Slaney normalisation makes each filter integrate to a constant, so
		// wide high-frequency filters do not dominate narrow low ones.
		enorm := 2.0 / (points[b+2] - points[b])

		row := make([]float32, specBins)
		for k, freq := range freqs {
			lower := (freq - points[b]) / lowerWidth
			upper := (points[b+2] - freq) / upperWidth
			if weight := math.Min(lower, upper); weight > 0 {
				row[k] = float32(weight * enorm)
			}
		}
		basis[b] = row
	}
	return basis
}
