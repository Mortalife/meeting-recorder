// Package uitheme dresses the Fyne windows in the host desktop's own clothes.
//
// Fyne draws every pixel itself, so out of the box its windows look identical
// on every platform -- which on Windows reads as a port of a Linux program.
// The fix is not to fight the renderer but to feed it the system's values: the
// UI font the rest of the desktop is set in, the accent colour the user chose,
// and the corner radii the platform's own controls use.
//
// Only Windows supplies these today; elsewhere Apply leaves Fyne's defaults
// alone, which is what the Linux build already looks like.
package uitheme

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// Apply installs the platform theme on an app, if this platform has one. It is
// called before any window is built so the first frame is already correct --
// swapping the theme afterwards makes the window visibly reflow.
func Apply(a fyne.App) {
	l := systemLook()
	if l == nil {
		return
	}
	a.Settings().SetTheme(&nativeTheme{Theme: theme.DefaultTheme(), look: *l})
}

// look is what a platform managed to read out of the system. Every field is
// optional: a missing font or accent falls back to Fyne's, so a stripped-down
// or unfamiliar Windows install degrades to today's appearance rather than to
// a broken one.
type look struct {
	regular    fyne.Resource
	bold       fyne.Resource
	italic     fyne.Resource
	boldItalic fyne.Resource
	monospace  fyne.Resource

	accent color.Color

	// radii are the platform's corner radii in device-independent pixels:
	// control for buttons and inputs, surface for the larger floating things
	// (dialogs, menus, popups). Zero means "keep Fyne's".
	controlRadius float32
	surfaceRadius float32
}

// nativeTheme overrides the handful of values worth overriding and defers
// everything else -- icons, the colour palette, spacing -- to the embedded
// Fyne theme, including the light/dark variant Fyne already reads from the
// system.
type nativeTheme struct {
	fyne.Theme
	look look
}

func (t *nativeTheme) Font(style fyne.TextStyle) fyne.Resource {
	// Symbol glyphs are Fyne's own and have no system equivalent, so they must
	// keep coming from the bundled font or they render as tofu.
	if style.Symbol {
		return t.Theme.Font(style)
	}

	var res fyne.Resource
	switch {
	case style.Monospace:
		res = t.look.monospace
	case style.Bold && style.Italic:
		res = t.look.boldItalic
	case style.Bold:
		res = t.look.bold
	case style.Italic:
		res = t.look.italic
	default:
		res = t.look.regular
	}
	if res == nil {
		return t.Theme.Font(style)
	}
	return res
}

func (t *nativeTheme) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if t.look.accent != nil {
		accent := t.look.accent
		if v == theme.VariantDark {
			accent = lighten(accent)
		}
		switch name {
		case theme.ColorNamePrimary, theme.ColorNameHyperlink, theme.ColorNameFocus:
			return accent
		case theme.ColorNameForegroundOnPrimary:
			// The user's accent can be anything, pale yellows included, so the
			// text on top of it has to be chosen from the accent rather than
			// assumed to be white.
			return contrastingText(accent)
		}
	}
	return t.Theme.Color(name, v)
}

func (t *nativeTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameButtonRadius, theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		if r := t.look.controlRadius; r > 0 {
			return r
		}
	case theme.SizeNameCardRadius, theme.SizeNameDialogRadius,
		theme.SizeNamePopupRadius, theme.SizeNameMenuRadius:
		if r := t.look.surfaceRadius; r > 0 {
			return r
		}
	}
	return t.Theme.Size(name)
}

// accentFromBGR decodes the packed accent colour Windows stores in the
// registry. It is a DWORD in 0xAABBGGRR order -- byte-reversed from the RGBA
// the number looks like when printed -- and the alpha byte is ignored because
// the accent is always painted opaque.
func accentFromBGR(v uint64) color.NRGBA {
	return color.NRGBA{R: uint8(v), G: uint8(v >> 8), B: uint8(v >> 16), A: 0xff}
}

// lighten mixes a colour a quarter of the way towards white. Windows keeps a
// palette of lighter accent shades for exactly this reason: a deep accent that
// reads well against a light window disappears into a dark one, taking the
// focus ring with it.
func lighten(c color.Color) color.Color {
	r, g, b, _ := c.RGBA()
	mix := func(v uint32) uint8 { return uint8((v + (0xffff-v)/4) >> 8) }
	return color.NRGBA{R: mix(r), G: mix(g), B: mix(b), A: 0xff}
}

// contrastingText picks black or white for text drawn on top of c, using the
// perceptual luminance weights rather than a plain average: the eye reads
// green as far brighter than blue at the same value.
func contrastingText(c color.Color) color.Color {
	r, g, b, _ := c.RGBA()
	lum := (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)) / 65535
	if lum > 0.6 {
		return color.NRGBA{A: 0xff}
	}
	return color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
}
