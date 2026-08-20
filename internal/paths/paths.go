// Package paths resolves the per-user directories the recorder writes to.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// ModelName is the subdirectory holding the ASR model artifacts.
const ModelName = "parakeet-tdt-0.6b-v3-int8"

// CacheDir is where the extracted runtime and downloaded models live.
func CacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate cache dir: %w", err)
	}
	dir := filepath.Join(base, "meeting-recorder")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create cache dir: %w", err)
	}
	return dir, nil
}

// ModelDir is the default model location inside the cache.
func ModelDir(cacheDir string) string {
	return filepath.Join(cacheDir, "models", ModelName)
}

// RecordingsDir is where transcripts and audio are saved.
func RecordingsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home dir: %w", err)
	}
	dir := filepath.Join(home, "Meetings")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create recordings dir: %w", err)
	}
	return dir, nil
}

// ConfigDir is where user settings are stored.
func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate config dir: %w", err)
	}
	dir := filepath.Join(base, "meeting-recorder")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create config dir: %w", err)
	}
	return dir, nil
}
