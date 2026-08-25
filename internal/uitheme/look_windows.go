package uitheme

import (
	"encoding/binary"
	"image/color"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"

	"fyne.io/fyne/v2"
)

// Corner radii from the Windows 11 design language: 4dp on controls, 8dp on
// the surfaces that float above them. Fyne's defaults are 5 and 5/10/3, close
// enough to look deliberate but not close enough to look like Windows.
const (
	winControlRadius = 4
	winSurfaceRadius = 8
)

// systemFontFiles maps each style onto its file in the Windows font
// directory. Segoe UI has shipped with every supported release, so these are
// expected to exist -- but a missing one is survivable, not fatal.
var systemFontFiles = struct {
	regular, bold, italic, boldItalic, monospace string
}{
	regular:    "segoeui.ttf",
	bold:       "segoeuib.ttf",
	italic:     "segoeuii.ttf",
	boldItalic: "segoeuiz.ttf",
	monospace:  "consola.ttf",
}

func systemLook() *look {
	dir := fontDir()
	l := &look{
		regular:       loadFont(dir, systemFontFiles.regular),
		bold:          loadFont(dir, systemFontFiles.bold),
		italic:        loadFont(dir, systemFontFiles.italic),
		boldItalic:    loadFont(dir, systemFontFiles.boldItalic),
		monospace:     loadFont(dir, systemFontFiles.monospace),
		accent:        systemAccent(),
		controlRadius: winControlRadius,
		surfaceRadius: winSurfaceRadius,
	}
	return l
}

// fontDir is where Windows keeps the fonts every user shares. SystemRoot is
// set in every process environment; the literal is only a backstop.
func fontDir() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "Fonts")
}

// loadFont reads one font file into a Fyne resource, returning nil if it is
// absent or is not actually a font. Fyne has no way to report a font it could
// not parse -- text simply stops appearing -- so the check happens here, while
// falling back is still possible.
func loadFont(dir, name string) fyne.Resource {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || !isTrueType(data) {
		return nil
	}
	return fyne.NewStaticResource(name, data)
}

// isTrueType checks the sfnt version tag that opens every TrueType and
// OpenType file. It rejects the .ttc collections and .fon bitmaps that also
// live in the font directory, which Fyne cannot read.
func isTrueType(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	switch binary.BigEndian.Uint32(data[:4]) {
	case 0x00010000, 0x74727565: // 'true'
		return true
	case 0x4f54544f: // 'OTTO', OpenType with CFF outlines
		return true
	}
	return false
}

const dwmRegKey = `SOFTWARE\Microsoft\Windows\DWM`

// systemAccent reads the accent colour the user picked in Settings. The value
// is absent on a machine that has never had one set.
func systemAccent() color.Color {
	k, err := registry.OpenKey(registry.CURRENT_USER, dwmRegKey, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()

	v, _, err := k.GetIntegerValue("AccentColor")
	if err != nil {
		return nil
	}
	return accentFromBGR(v)
}
