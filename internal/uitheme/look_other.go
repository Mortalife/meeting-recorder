//go:build !windows

package uitheme

// systemLook reports that this platform has nothing to contribute. On Linux
// there is no one desktop font or accent colour to read -- GTK, Qt and the
// tiling window managers all answer differently -- so the windows keep Fyne's
// own appearance, which is what they have always looked like here.
func systemLook() *look { return nil }
