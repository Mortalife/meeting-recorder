// Package modelstore fetches ONNX model artifacts on first run and caches them
// under the user's cache directory.
package modelstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"meeting-recorder/internal/asr"
	"meeting-recorder/internal/diar"
)

// asrRepo is the Hugging Face repo holding the ONNX export of
// nvidia/parakeet-tdt-0.6b-v3.
const asrRepo = "https://huggingface.co/istupakov/parakeet-tdt-0.6b-v3-onnx/resolve/main"

// diarRepo holds a community ONNX export of NVIDIA's streaming Sortformer
// diariser. NVIDIA publishes only a .nemo checkpoint, which needs PyTorch to
// read, so the ONNX conversion necessarily comes from elsewhere -- and that is
// exactly why the diariser artifact below carries a checksum.
const diarRepo = "https://huggingface.co/Scrybl/diar_streaming_sortformer_4spk-v2.1/resolve/main"

// Artifact is one downloadable file.
type Artifact struct {
	// Name is the file's name on disk.
	Name string
	// URL is where to fetch it.
	URL string
	// SHA256 is the expected digest, or empty to skip verification.
	SHA256 string
}

// ASR lists the speech recognition artifacts.
func ASR() []Artifact {
	out := make([]Artifact, 0, len(asr.ModelFiles))
	for _, name := range asr.ModelFiles {
		out = append(out, Artifact{Name: name, URL: asrRepo + "/" + name})
	}
	return out
}

// Diariser lists the speaker diarisation artifacts. The digest is of the file
// published at the time this was written; a mismatch means the mirror changed
// under us and the download is rejected rather than loaded.
func Diariser() []Artifact {
	return []Artifact{{
		Name:   diar.ModelFile,
		URL:    diarRepo + "/diar_streaming_sortformer_4spk-v2.1.onnx",
		SHA256: "0182539aa7f8ecfc446ec56eb320b6f9131d686f98ca8f40644830af7d4d81c8",
	}}
}

// Progress reports download state for the UI. Total is 0 when the server does
// not advertise a length.
type Progress struct {
	File       string
	Index      int
	FileCount  int
	Downloaded int64
	Total      int64
}

// Ready reports whether every artifact is already present in dir.
func Ready(dir string, artifacts []Artifact) bool {
	for _, a := range artifacts {
		info, err := os.Stat(filepath.Join(dir, a.Name))
		if err != nil || info.Size() == 0 {
			return false
		}
	}
	return true
}

// Fetch downloads any missing artifact into dir. Existing files are kept, so
// an interrupted first run resumes at file granularity.
func Fetch(ctx context.Context, dir string, artifacts []Artifact, onProgress func(Progress)) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create model dir: %w", err)
	}
	client := &http.Client{Timeout: 30 * time.Minute}

	for i, a := range artifacts {
		dst := filepath.Join(dir, a.Name)
		if info, err := os.Stat(dst); err == nil && info.Size() > 0 {
			continue
		}
		p := Progress{File: a.Name, Index: i, FileCount: len(artifacts)}
		if err := download(ctx, client, a, dst, p, onProgress); err != nil {
			return fmt.Errorf("download %s: %w", a.Name, err)
		}
	}
	return nil
}

func download(ctx context.Context, client *http.Client, a Artifact, dst string, p Progress, onProgress func(Progress)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server returned %s", resp.Status)
	}
	p.Total = resp.ContentLength

	// Download beside the target and rename, so a killed process never leaves
	// a truncated file that Ready would accept.
	tmp, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*.part")
	if err != nil {
		return err
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()

	// Hash while downloading rather than re-reading half a gigabyte.
	var digest hash.Hash
	out := io.Writer(tmp)
	if a.SHA256 != "" {
		digest = sha256.New()
		out = io.MultiWriter(tmp, digest)
	}

	if err := copyWithProgress(out, resp.Body, p, onProgress); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if digest != nil {
		if got := hex.EncodeToString(digest.Sum(nil)); got != a.SHA256 {
			return fmt.Errorf("checksum mismatch: got %s, want %s", got, a.SHA256)
		}
	}
	return os.Rename(tmp.Name(), dst)
}

func copyWithProgress(dst io.Writer, src io.Reader, p Progress, onProgress func(Progress)) error {
	buf := make([]byte, 1<<20)
	lastReport := time.Now()
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			p.Downloaded += int64(n)
			// Throttle: a 650 MB file would otherwise fire thousands of
			// updates at the UI.
			if onProgress != nil && time.Since(lastReport) > 250*time.Millisecond {
				onProgress(p)
				lastReport = time.Now()
			}
		}
		if err == io.EOF {
			if onProgress != nil {
				onProgress(p)
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}
