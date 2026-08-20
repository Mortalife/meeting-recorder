//go:build linux

package ortlib

import _ "embed"

//go:embed lib/linux-x64/libonnxruntime.so
var libraryBytes []byte

const libraryName = "libonnxruntime.so"
