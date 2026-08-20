//go:build windows

package ortlib

import _ "embed"

//go:embed lib/win-x64/onnxruntime.dll
var libraryBytes []byte

const libraryName = "onnxruntime.dll"
