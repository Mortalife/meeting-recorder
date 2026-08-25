package main

// Command genicons renders every icon the project ships: the tray icons for
// each state, the settings window's icon, and the multi-resolution application
// icon that gets linked into the Windows executable.
//
// Run it by hand (`make icons`) when the design changes. The output is
// committed, so an ordinary build needs no extra tooling.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

const (
	// supersample renders at N times the target size and box-filters down,
	// which is what gives the curves their antialiasing.
	supersample = 4

	// trayPNGSize is what Linux and macOS tray hosts consume. They scale it
	// themselves, so one generous size is enough.
	trayPNGSize = 64

	// trayAssetDir must sit inside the trayui package: go:embed cannot reach
	// outside its own directory.
	trayAssetDir = "internal/trayui/assets"

	// winresDir holds the inputs for the Windows resource compiler.
	winresDir = "winres"

	// windowAssetDir must sit inside the appicon package, for the same
	// go:embed reason as trayAssetDir. Every window this program opens takes
	// its icon from there.
	windowAssetDir = "internal/appicon/assets"

	// windowIconSize is what a window hands to Fyne, which scales it for the
	// title bar, the taskbar and the window switcher. One large size covers
	// every one of those.
	windowIconSize = 256
)

// appIconSizes are the resolutions Windows Explorer picks between for the
// executable: 16 and 32 for list and taskbar views, 48 for "medium icons",
// 256 for the extra-large view.
var appIconSizes = []int{16, 24, 32, 48, 64, 128, 256}

// trayICOSizes are what the notification area asks for, including the 20 and
// 24 pixel variants that appear at 125% and 150% display scaling. Sizes above
// 64 are pointless here and would only bloat the embedded icon.
var trayICOSizes = []int{16, 20, 24, 32, 48, 64}

var (
	idleTint      = color.RGBA{0x9a, 0xa0, 0xa6, 0xff} // muted grey: armed, not capturing
	recordingTint = color.RGBA{0xe5, 0x48, 0x4d, 0xff} // red: capturing
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "genicons:", err)
		os.Exit(1)
	}
}

func run() error {
	states := map[string]color.RGBA{
		"idle":      idleTint,
		"recording": recordingTint,
	}
	for name, tint := range states {
		if err := writePNG(filepath.Join(trayAssetDir, name+".png"), renderMic(trayPNGSize, tint)); err != nil {
			return err
		}
		if err := writeICO(filepath.Join(trayAssetDir, name+".ico"), renderSizes(trayICOSizes, tint)); err != nil {
			return err
		}
	}

	// The executable's own icon uses the recording red: a red microphone is
	// the universally understood glyph for a recorder, and it stays legible
	// against both light and dark Explorer backgrounds.
	//
	// The Windows resource compiler decodes these itself and cannot read ICO,
	// so each size goes out as its own PNG. Supplying every size explicitly
	// also stops it resizing one master image, which is what the per-size
	// rendering above exists to avoid.
	if err := os.MkdirAll(winresDir, 0o755); err != nil {
		return err
	}
	for _, px := range appIconSizes {
		name := fmt.Sprintf("icon%d.png", px)
		if err := writePNG(filepath.Join(winresDir, name), renderMic(px, recordingTint)); err != nil {
			return err
		}
	}

	// The settings window carries the same red microphone as the executable,
	// so the window, its taskbar button and the .exe all read as one app.
	if err := os.MkdirAll(windowAssetDir, 0o755); err != nil {
		return err
	}
	if err := writePNG(filepath.Join(windowAssetDir, "icon.png"),
		renderMic(windowIconSize, recordingTint)); err != nil {
		return err
	}

	fmt.Printf("wrote tray icons to %s, the window icon to %s and the application icon to %s\n",
		trayAssetDir, windowAssetDir, winresDir)
	return nil
}

func renderSizes(sizes []int, tint color.RGBA) []*image.RGBA {
	out := make([]*image.RGBA, 0, len(sizes))
	for _, px := range sizes {
		// Rendered natively at each size rather than downscaled from one
		// master, so the small variants stay crisp.
		out = append(out, renderMic(px, tint))
	}
	return out
}

// renderMic draws a microphone capsule with a cradle and stand, in tint on a
// transparent background.
func renderMic(px int, tint color.RGBA) *image.RGBA {
	hi := px * supersample
	big := image.NewRGBA(image.Rect(0, 0, hi, hi))

	// All geometry is expressed against a 64-unit design grid.
	unit := float64(hi) / 64

	// The glyph sheds detail as it shrinks. Keeping every element at 16px
	// just merges them into an unreadable blob, so each tier drops whatever
	// no longer survives and grows the rest to fill the space.
	g := geometryFor(px, unit)

	for y := range hi {
		for x := range hi {
			p := point{float64(x) + 0.5, float64(y) + 0.5}
			on := g.capsule.contains(p)
			if g.arc && !on {
				on = inArc(p, g.arcCentre, g.arcRadius, g.arcWidth)
			}
			if g.stand && !on {
				on = inStand(p, g.standTop, g.standBase, unit)
			}
			if on {
				big.SetRGBA(x, y, tint)
			}
		}
	}
	return downsample(big, px)
}

// geometry is the glyph laid out on the 64-unit design grid, at one level of
// detail.
type geometry struct {
	capsule   capsuleShape
	arc       bool
	arcCentre point
	arcRadius float64
	arcWidth  float64
	stand     bool
	standTop  float64
	standBase float64
}

func geometryFor(px int, unit float64) geometry {
	switch {
	case px < 20:
		// Cradle and stand both vanish at this size. A bold capsule over a
		// single base bar still reads unmistakably as a microphone.
		return geometry{
			capsule:   capsuleShape{cx: 32 * unit, top: 8 * unit, bottom: 42 * unit, halfWidth: 12 * unit},
			stand:     true,
			standTop:  44,
			standBase: 52,
		}
	case px < 32:
		// Room for the cradle, but the stand below it would still smear.
		return geometry{
			capsule:   capsuleShape{cx: 32 * unit, top: 9 * unit, bottom: 38 * unit, halfWidth: 10.5 * unit},
			arc:       true,
			arcCentre: point{32 * unit, 36 * unit},
			arcRadius: 18 * unit,
			arcWidth:  4.5 * unit,
		}
	default:
		return geometry{
			capsule:   capsuleShape{cx: 32 * unit, top: 10 * unit, bottom: 36 * unit, halfWidth: 9 * unit},
			arc:       true,
			arcCentre: point{32 * unit, 34 * unit},
			arcRadius: 16 * unit,
			arcWidth:  3.5 * unit,
			stand:     true,
			standTop:  50,
			standBase: 53,
		}
	}
}

type point struct{ x, y float64 }

// capsuleShape is a rectangle with fully rounded ends.
type capsuleShape struct {
	cx, top, bottom, halfWidth float64
}

func (c capsuleShape) contains(p point) bool {
	dx := math.Abs(p.x - c.cx)
	switch {
	case p.y < c.top+c.halfWidth:
		return math.Hypot(dx, p.y-(c.top+c.halfWidth)) <= c.halfWidth
	case p.y > c.bottom-c.halfWidth:
		return math.Hypot(dx, p.y-(c.bottom-c.halfWidth)) <= c.halfWidth
	default:
		return dx <= c.halfWidth
	}
}

// inArc draws the lower half of a ring: the microphone's cradle.
func inArc(p, centre point, radius, width float64) bool {
	if p.y < centre.y-radius*0.35 {
		return false
	}
	d := math.Hypot(p.x-centre.x, p.y-centre.y)
	return math.Abs(d-radius) <= width/2 && p.y <= centre.y+radius
}

// inStand draws the post and the base bar beneath it. postTop is where the
// post starts and baseTop where it widens into the foot.
func inStand(p point, postTop, baseTop, unit float64) bool {
	post := math.Abs(p.x-32*unit) <= 2.5*unit && p.y >= postTop*unit && p.y <= 56*unit
	base := math.Abs(p.x-32*unit) <= 11*unit && p.y >= baseTop*unit && p.y <= 56.5*unit
	return post || base
}

// downsample box-filters the supersampled image.
func downsample(src *image.RGBA, out int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, out, out))
	n := src.Bounds().Dx() / out
	samples := float64(n * n)

	for y := range out {
		for x := range out {
			var r, g, b, a float64
			for sy := range n {
				for sx := range n {
					c := src.RGBAAt(x*n+sx, y*n+sy)
					// Weight colour by coverage so transparent pixels do not
					// darken the edges.
					alpha := float64(c.A) / 255
					r += float64(c.R) * alpha
					g += float64(c.G) * alpha
					b += float64(c.B) * alpha
					a += float64(c.A)
				}
			}
			if a == 0 {
				continue
			}
			// image.RGBA is alpha-premultiplied, so the stored colour must
			// already be scaled by coverage. Dividing it back out here would
			// leave R greater than A, which the PNG encoder then "corrects"
			// into wildly wrong colours at every antialiased edge.
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(r / samples),
				G: uint8(g / samples),
				B: uint8(b / samples),
				A: uint8(a / samples),
			})
		}
	}
	return dst
}

// encodeDIB writes an icon image as a BITMAPINFOHEADER followed by bottom-up
// 32-bit BGRA pixels and a 1-bit AND mask.
func encodeDIB(img *image.RGBA) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()

	// The AND mask is 1 bit per pixel with each row padded to 4 bytes. It is
	// left all zeroes: for a 32-bit icon the alpha channel is what Windows
	// uses, and the mask only matters to pre-XP fallback paths.
	maskRowBytes := ((w + 31) / 32) * 4

	var out bytes.Buffer
	write := func(v any) { binary.Write(&out, binary.LittleEndian, v) }

	write(uint32(40)) // biSize
	write(int32(w))
	// biHeight covers the colour data and the mask stacked together, so it is
	// twice the real height.
	write(int32(h * 2))
	write(uint16(1))  // biPlanes
	write(uint16(32)) // biBitCount
	write(uint32(0))  // biCompression: BI_RGB
	write(uint32(w*h*4 + maskRowBytes*h))
	write(int32(0)) // biXPelsPerMeter
	write(int32(0)) // biYPelsPerMeter
	write(uint32(0))
	write(uint32(0))

	// DIB rows run bottom to top, and the colour is straight (not
	// premultiplied) BGRA, so the premultiplication applied during
	// downsampling has to be undone here.
	for y := h - 1; y >= 0; y-- {
		for x := range w {
			c := img.RGBAAt(b.Min.X+x, b.Min.Y+y)
			r, g, bl := c.R, c.G, c.B
			if c.A != 0 && c.A != 0xff {
				r = uint8(uint32(c.R) * 255 / uint32(c.A))
				g = uint8(uint32(c.G) * 255 / uint32(c.A))
				bl = uint8(uint32(c.B) * 255 / uint32(c.A))
			}
			out.Write([]byte{bl, g, r, c.A})
		}
	}
	out.Write(make([]byte, maskRowBytes*h))

	return out.Bytes()
}

func writePNG(path string, img image.Image) error {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// writeICO packs the images into a multi-resolution ICO.
//
// Entries are stored as classic device-independent bitmaps rather than PNG.
// PNG-compressed entries are legal since Vista and the shell reads them, but
// the Win32 LoadImage call cannot decode them -- and that is exactly how the
// systray library loads this file, so a PNG-based ICO renders as nothing at
// all in the notification area. Only the 256x256 size, which LoadImage never
// selects and which would cost 256 KB uncompressed, stays PNG.
func writeICO(path string, images []*image.RGBA) error {
	type entry struct {
		width, height int
		data          []byte
	}

	entries := make([]entry, 0, len(images))
	for _, img := range images {
		b := img.Bounds()
		var payload []byte
		if b.Dx() >= 256 {
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				return fmt.Errorf("encode %s: %w", path, err)
			}
			payload = buf.Bytes()
		} else {
			payload = encodeDIB(img)
		}
		entries = append(entries, entry{width: b.Dx(), height: b.Dy(), data: payload})
	}

	var out bytes.Buffer
	write := func(v any) { binary.Write(&out, binary.LittleEndian, v) }

	write(uint16(0)) // reserved
	write(uint16(1)) // type: icon
	write(uint16(len(entries)))

	// Image data follows the 6-byte header and one 16-byte directory entry
	// per image.
	offset := uint32(6 + 16*len(entries))
	for _, e := range entries {
		// A dimension of 256 is encoded as 0; anything larger cannot be
		// represented in the single byte the format allows.
		write(uint8(e.width))
		write(uint8(e.height))
		write(uint8(0))  // palette size: none, this is truecolour
		write(uint8(0))  // reserved
		write(uint16(1)) // colour planes
		write(uint16(32))
		write(uint32(len(e.data)))
		write(offset)
		offset += uint32(len(e.data))
	}
	for _, e := range entries {
		out.Write(e.data)
	}

	return os.WriteFile(path, out.Bytes(), 0o644)
}
