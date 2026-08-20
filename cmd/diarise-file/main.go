// Command diarise-file runs speaker diarisation over a WAV file and prints the
// speaker turns it finds. It exists to check the diariser against known audio
// without recording a meeting.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"meeting-recorder/internal/audio"
	"meeting-recorder/internal/diar"
	"meeting-recorder/internal/ortlib"
	"meeting-recorder/internal/paths"
)

func main() {
	model := flag.String("model", "", "path to sortformer.onnx")
	threads := flag.Int("threads", 4, "intra-op threads")
	preset := flag.String("preset", "callhome", "post-processing preset: callhome or dihard3")
	chunkMS := flag.Int("chunk", 0, "feed audio in chunks of this many milliseconds (0 = all at once)")
	flag.Parse()
	if flag.NArg() != 1 || *model == "" {
		fmt.Fprintln(os.Stderr, "usage: diarise-file -model sortformer.onnx [flags] <audio.wav>")
		os.Exit(2)
	}
	if err := run(*model, flag.Arg(0), *threads, *chunkMS, *preset); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(modelPath, wavPath string, threads, chunkMS int, preset string) error {
	cfg := diar.CallhomeConfig()
	if preset == "dihard3" {
		cfg = diar.DIHARD3Config()
	}

	pcm, rate, err := audio.ReadWAV(wavPath)
	if err != nil {
		return err
	}
	if rate != diar.SampleRate {
		pcm = audio.Resample(pcm, rate, diar.SampleRate)
	}
	duration := time.Duration(len(pcm)) * time.Second / diar.SampleRate

	cache, err := paths.CacheDir()
	if err != nil {
		return err
	}
	if err := ortlib.Init(cache); err != nil {
		return err
	}
	defer ortlib.Shutdown()

	d, err := diar.Open(modelPath, threads, cfg)
	if err != nil {
		return err
	}
	defer d.Close()
	fmt.Printf("audio: %s   diariser latency: %s\n\n", duration.Round(time.Millisecond), d.Latency())

	start := time.Now()
	var segments []diar.Segment

	// Feeding in small pieces exercises the same buffering path a live
	// recording uses; feeding everything at once is the file case.
	step := len(pcm)
	if chunkMS > 0 {
		step = chunkMS * diar.SampleRate / 1000
	}
	for offset := 0; offset < len(pcm); offset += step {
		found, err := d.Feed(pcm[offset:min(offset+step, len(pcm))])
		if err != nil {
			return err
		}
		segments = append(segments, found...)
	}
	tail, err := d.Flush()
	if err != nil {
		return err
	}
	segments = append(segments, tail...)
	elapsed := time.Since(start)

	speakers := map[int]time.Duration{}
	for _, seg := range segments {
		fmt.Printf("  [%s -> %s]  Speaker %d\n",
			clock(seg.Start), clock(seg.End), seg.Speaker+1)
		speakers[seg.Speaker] += seg.End - seg.Start
	}

	fmt.Printf("\n%d turns, %d speakers\n", len(segments), len(speakers))
	for s := 0; s < diar.Speakers; s++ {
		if d, ok := speakers[s]; ok {
			fmt.Printf("  Speaker %d: %s of speech\n", s+1, d.Round(time.Millisecond))
		}
	}
	fmt.Printf("\ndiarised in %s (%.1fx realtime)\n",
		elapsed.Round(time.Millisecond), duration.Seconds()/elapsed.Seconds())
	return nil
}

func clock(d time.Duration) string {
	return fmt.Sprintf("%02d:%05.2f", int(d/time.Minute), (d % time.Minute).Seconds())
}
