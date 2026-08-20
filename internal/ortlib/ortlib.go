// Package ortlib embeds the ONNX Runtime shared library and makes it available
// to onnxruntime_go, so the shipped executable has no external dependency.
package ortlib

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

var initOnce struct {
	sync.Once
	err error
}

// Init extracts the embedded runtime into cacheDir (once per process) and
// initialises the global ONNX environment. Every later Init call is a no-op.
func Init(cacheDir string) error {
	initOnce.Do(func() {
		path, err := extract(cacheDir)
		if err != nil {
			initOnce.err = err
			return
		}
		ort.SetSharedLibraryPath(path)
		if err := ort.InitializeEnvironment(); err != nil {
			initOnce.err = fmt.Errorf("initialise onnxruntime: %w", err)
		}
	})
	return initOnce.err
}

// Shutdown tears down the ONNX environment. Call it once, at exit.
func Shutdown() { ort.DestroyEnvironment() }

// extract writes the embedded library to a content-addressed path, so a
// rebuilt binary carrying a newer runtime never reuses a stale file.
func extract(cacheDir string) (string, error) {
	sum := sha256.Sum256(libraryBytes)
	dir := filepath.Join(cacheDir, "runtime", hex.EncodeToString(sum[:])[:16])
	path := filepath.Join(dir, libraryName)

	if info, err := os.Stat(path); err == nil && info.Size() == int64(len(libraryBytes)) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create runtime dir: %w", err)
	}

	// Write to a temp file and rename, so a second instance starting
	// concurrently never observes a half-written library.
	tmp, err := os.CreateTemp(dir, libraryName+".*")
	if err != nil {
		return "", fmt.Errorf("create runtime temp file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(libraryBytes); err != nil {
		tmp.Close()
		return "", fmt.Errorf("write runtime: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close runtime: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return "", fmt.Errorf("chmod runtime: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("install runtime: %w", err)
	}
	return path, nil
}
