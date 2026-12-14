package uitheme

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// The palette is restrained: two neutral layers, one accent, and a state
// vocabulary. The accent is a teal rather than the icon's red, because red is
// what a button that deletes something looks like, and a primary action in
// this app never does.
//
// Fyne draws every low-importance label in ColorNameDisabled, so that colour
// doubles as the secondary text colour and is tuned to stay readable (above
// 4.5:1 on both neutral layers) rather than faded out of sight.

// Custom colour names, answered by this theme and by nothing else.
const (
	// ColorNameSidebar is the second neutral layer: the meeting list.
	ColorNameSidebar fyne.ThemeColorName = "meetingRecorder.sidebar"
	// ColorNameBrand is the icon's recording red, for the brand mark only.
	ColorNameBrand fyne.ThemeColorName = "meetingRecorder.brand"
)

// speakerColorPrefix names the per-speaker colours: speaker0 is the user.
const speakerColorPrefix = "meetingRecorder.speaker"

// SpeakerColors is how many distinct speaker colours there are before they
// repeat. Diarisation finds at most four voices, plus the user and "Others".
const SpeakerColors = 6

// SpeakerColor names the colour for one speaker slot.
func SpeakerColor(i int) fyne.ThemeColorName {
	return fyne.ThemeColorName(speakerColorPrefix + string(rune('0'+i%SpeakerColors)))
}

func hex(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 24), G: uint8(v >> 16), B: uint8(v >> 8), A: uint8(v)}
}

type palette map[fyne.ThemeColorName]color.NRGBA

var light = palette{
	theme.ColorNameBackground:          hex(0xFFFFFFFF),
	ColorNameSidebar:                   hex(0xF4F5F7FF),
	theme.ColorNameForeground:          hex(0x1C1F24FF),
	theme.ColorNameDisabled:            hex(0x5F656EFF),
	theme.ColorNamePlaceHolder:         hex(0x6B717AFF),
	theme.ColorNameButton:              hex(0xECEEF1FF),
	theme.ColorNameDisabledButton:      hex(0xF1F2F4FF),
	theme.ColorNameInputBackground:     hex(0xFFFFFFFF),
	theme.ColorNameInputBorder:         hex(0xD3D7DCFF),
	theme.ColorNameHeaderBackground:    hex(0xF4F5F7FF),
	theme.ColorNameMenuBackground:      hex(0xFFFFFFFF),
	theme.ColorNameOverlayBackground:   hex(0xFFFFFFFF),
	theme.ColorNameHover:               hex(0x1C1F2410),
	theme.ColorNamePressed:             hex(0x1C1F2420),
	theme.ColorNameSelection:           hex(0x0E7C7022),
	theme.ColorNameSeparator:           hex(0xE4E6E9FF),
	theme.ColorNamePrimary:             hex(0x0E7C70FF),
	theme.ColorNameForegroundOnPrimary: hex(0xFFFFFFFF),
	theme.ColorNameHyperlink:           hex(0x0E7C70FF),
	theme.ColorNameFocus:               hex(0x0E7C7066),
	theme.ColorNameError:               hex(0xC4352EFF),
	theme.ColorNameForegroundOnError:   hex(0xFFFFFFFF),
	theme.ColorNameWarning:             hex(0xA85A06FF),
	theme.ColorNameForegroundOnWarning: hex(0xFFFFFFFF),
	theme.ColorNameSuccess:             hex(0x2B8A3EFF),
	theme.ColorNameForegroundOnSuccess: hex(0xFFFFFFFF),
	theme.ColorNameScrollBar:           hex(0x1C1F2440),
	theme.ColorNameScrollBarBackground: hex(0x00000000),
	theme.ColorNameShadow:              hex(0x10182833),
	theme.ColorNameInnerWindowBorder:   hex(0xD3D7DCFF),
	ColorNameBrand:                     hex(0xE5484DFF),
	SpeakerColor(0):                    hex(0x0E7C70FF),
	SpeakerColor(1):                    hex(0x4C5BD4FF),
	SpeakerColor(2):                    hex(0xA8590AFF),
	SpeakerColor(3):                    hex(0x9B3F93FF),
	SpeakerColor(4):                    hex(0x2F7FB8FF),
	SpeakerColor(5):                    hex(0x5F656EFF),
}

var dark = palette{
	theme.ColorNameBackground:          hex(0x15171AFF),
	ColorNameSidebar:                   hex(0x1C1F23FF),
	theme.ColorNameForeground:          hex(0xE7E9ECFF),
	theme.ColorNameDisabled:            hex(0x9CA2ABFF),
	theme.ColorNamePlaceHolder:         hex(0x8E949DFF),
	theme.ColorNameButton:              hex(0x272B31FF),
	theme.ColorNameDisabledButton:      hex(0x202328FF),
	theme.ColorNameInputBackground:     hex(0x1C1F23FF),
	theme.ColorNameInputBorder:         hex(0x343941FF),
	theme.ColorNameHeaderBackground:    hex(0x1C1F23FF),
	theme.ColorNameMenuBackground:      hex(0x212429FF),
	theme.ColorNameOverlayBackground:   hex(0x212429FF),
	theme.ColorNameHover:               hex(0xFFFFFF10),
	theme.ColorNamePressed:             hex(0xFFFFFF20),
	theme.ColorNameSelection:           hex(0x3DBDAE30),
	theme.ColorNameSeparator:           hex(0x2A2E34FF),
	theme.ColorNamePrimary:             hex(0x3DBDAEFF),
	theme.ColorNameForegroundOnPrimary: hex(0x0A1A18FF),
	theme.ColorNameHyperlink:           hex(0x5FD0C2FF),
	theme.ColorNameFocus:               hex(0x3DBDAE80),
	theme.ColorNameError:               hex(0xF0625AFF),
	theme.ColorNameForegroundOnError:   hex(0x1A0B0AFF),
	theme.ColorNameWarning:             hex(0xE6A24CFF),
	theme.ColorNameForegroundOnWarning: hex(0x1A1205FF),
	theme.ColorNameSuccess:             hex(0x5BC07AFF),
	theme.ColorNameForegroundOnSuccess: hex(0x0A1A0EFF),
	theme.ColorNameScrollBar:           hex(0xFFFFFF40),
	theme.ColorNameScrollBarBackground: hex(0x00000000),
	theme.ColorNameShadow:              hex(0x00000066),
	theme.ColorNameInnerWindowBorder:   hex(0x343941FF),
	ColorNameBrand:                     hex(0xEF5A5FFF),
	SpeakerColor(0):                    hex(0x3DBDAEFF),
	SpeakerColor(1):                    hex(0x8B97F2FF),
	SpeakerColor(2):                    hex(0xE6A24CFF),
	SpeakerColor(3):                    hex(0xD683CEFF),
	SpeakerColor(4):                    hex(0x6CB4EAFF),
	SpeakerColor(5):                    hex(0x9CA2ABFF),
}

// sizes tighten Fyne's defaults into a product UI: a 1.2-ish type scale, one
// pixel borders rather than two, gentler radii, more room inside controls.
var sizes = map[fyne.ThemeSizeName]float32{
	theme.SizeNameText:               14,
	theme.SizeNameCaptionText:        12,
	theme.SizeNameSubHeadingText:     17,
	theme.SizeNameHeadingText:        22,
	theme.SizeNamePadding:            4,
	theme.SizeNameInnerPadding:       9,
	theme.SizeNameLineSpacing:        5,
	theme.SizeNameSeparatorThickness: 1,
	theme.SizeNameInputBorder:        1,
	theme.SizeNameInputRadius:        6,
	theme.SizeNameButtonRadius:       6,
	theme.SizeNameSelectionRadius:    6,
	theme.SizeNameCardRadius:         10,
	theme.SizeNameDialogRadius:       12,
	theme.SizeNamePopupRadius:        8,
	theme.SizeNameMenuRadius:         8,
	theme.SizeNameScrollBar:          8,
	theme.SizeNameScrollBarSmall:     3,
	theme.SizeNameScrollBarRadius:    4,
}
