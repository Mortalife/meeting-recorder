package uitheme

import (
	"image/color"
	"testing"
)

func TestAccentFromBGR(t *testing.T) {
	// The Windows 10/11 default accent is #0078D4; the registry holds it
	// byte-reversed, so a decoder that got the order wrong would return the
	// orange #D47800 instead and the mistake would be easy to miss.
	got := accentFromBGR(0xFFD47800)
	want := color.NRGBA{R: 0x00, G: 0x78, B: 0xD4, A: 0xff}
	if got != want {
		t.Errorf("accentFromBGR = %v, want %v", got, want)
	}
}

func TestContrastingText(t *testing.T) {
	tests := []struct {
		name    string
		accent  color.Color
		wantLit bool // true when the text should be white
	}{
		{"windows blue", color.NRGBA{R: 0x00, G: 0x78, B: 0xD4, A: 0xff}, true},
		{"near black", color.NRGBA{A: 0xff}, true},
		{"pale yellow", color.NRGBA{R: 0xff, G: 0xf1, B: 0x9c, A: 0xff}, false},
		{"white", color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, g, b, _ := contrastingText(tt.accent).RGBA()
			lit := r+g+b > 0
			if lit != tt.wantLit {
				t.Errorf("contrastingText(%v) light = %v, want %v", tt.accent, lit, tt.wantLit)
			}
		})
	}
}

func TestLightenMovesTowardsWhiteWithoutReachingIt(t *testing.T) {
	dark := color.NRGBA{R: 0x10, G: 0x20, B: 0x30, A: 0xff}
	r, g, b, a := lighten(dark).RGBA()
	if r <= 0x10<<8 || g <= 0x20<<8 || b <= 0x30<<8 {
		t.Errorf("lighten did not brighten: got %v %v %v", r, g, b)
	}
	if r == 0xffff || a != 0xffff {
		t.Errorf("lighten should stay short of white and opaque: got %v alpha %v", r, a)
	}
}
