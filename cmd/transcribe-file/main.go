// Command transcribe-file decodes a WAV file with the local Parakeet model.
// It exists to sanity-check the ASR stack independently of audio capture.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"meeting-recorder/internal/asr"
	"meeting-recorder/internal/audio"
	"meeting-recorder/internal/ortlib"
	"meeting-recorder/internal/paths"
)

func main() {
	modelDir := flag.String("models", "", "model directory (default: user cache)")
	threads := flag.Int("threads", 0, "intra-op threads (0 = onnxruntime default)")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: transcribe-file [flags] <file.wav>")
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *modelDir, *threads); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(wavPath, modelDir string, threads int) error {
	cache, err := paths.CacheDir()
	if err != nil {
		return err
	}
	if modelDir == "" {
		modelDir = paths.ModelDir(cache)
	}

	if err := ortlib.Init(cache); err != nil {
		return err
	}
	defer ortlib.Shutdown()

	samples, rate, err := audio.ReadWAV(wavPath)
	if err != nil {
		return err
	}
	if rate != asr.SampleRate {
		samples = audio.Resample(samples, rate, asr.SampleRate)
	}

	model, err := asr.Open(modelDir, threads)
	if err != nil {
		return err
	}
	defer model.Close()

	start := time.Now()
	res, err := model.Transcribe(samples)
	if err != nil {
		return err
	}
	elapsed := time.Since(start)

	fmt.Println(res.Text)
	fmt.Fprintf(os.Stderr, "\n[%s audio in %s, %.1fx realtime]\n",
		res.Duration.Round(time.Millisecond), elapsed.Round(time.Millisecond),
		res.Duration.Seconds()/elapsed.Seconds())
	return nil
}
