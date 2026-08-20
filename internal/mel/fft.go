package mel

import "math"

// fft is an iterative radix-2 Cooley-Tukey transform. The frontend only ever
// needs one fixed power-of-two size, so the bit-reversal permutation and
// twiddle factors are precomputed once at construction.
type fft struct {
	n       int
	reverse []int
	twiddle []complex128
}

func newFFT(n int) *fft {
	if n&(n-1) != 0 {
		panic("mel: fft size must be a power of two")
	}
	f := &fft{n: n, reverse: make([]int, n), twiddle: make([]complex128, n/2)}

	bits := 0
	for 1<<bits < n {
		bits++
	}
	for i := range f.reverse {
		var r int
		for b := 0; b < bits; b++ {
			if i&(1<<b) != 0 {
				r |= 1 << (bits - 1 - b)
			}
		}
		f.reverse[i] = r
	}
	for k := range f.twiddle {
		angle := -2 * math.Pi * float64(k) / float64(n)
		f.twiddle[k] = complex(math.Cos(angle), math.Sin(angle))
	}
	return f
}

// transform rewrites buf in place with its discrete Fourier transform.
func (f *fft) transform(buf []complex128) {
	if len(buf) != f.n {
		panic("mel: fft input length mismatch")
	}
	for i, r := range f.reverse {
		if i < r {
			buf[i], buf[r] = buf[r], buf[i]
		}
	}
	for size := 2; size <= f.n; size <<= 1 {
		half := size / 2
		step := f.n / size
		for start := 0; start < f.n; start += size {
			for k := 0; k < half; k++ {
				even := buf[start+k]
				odd := buf[start+k+half] * f.twiddle[k*step]
				buf[start+k] = even + odd
				buf[start+k+half] = even - odd
			}
		}
	}
}
