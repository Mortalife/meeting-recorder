// Command meeting-recorder captures your microphone and system audio and
// transcribes both locally with Parakeet TDT 0.6b v3. Nothing leaves the
// machine except the one-time model download.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"meeting-recorder/internal/app"
	"meeting-recorder/internal/audio"
	"meeting-recorder/internal/meetingsui"
	"meeting-recorder/internal/paths"
	"meeting-recorder/internal/recorder"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/settingsui"
	"meeting-recorder/internal/trayui"
)

// version is stamped at build time with -ldflags "-X main.version=...".
// It is kept in step with the Windows resource version by the Makefile.
var version = "dev"

func main() {
	// Subcommands are matched before the flags are parsed: "ask" has its own
	// options, and none of the recorder's -mic/-diarise flags mean anything to
	// it.
	if len(os.Args) > 1 {
		var run func([]string) error
		switch os.Args[1] {
		case "ask":
			run = runAsk
		case "summarise", "summarize":
			run = runSummarise
		}
		if run != nil {
			if err := run(os.Args[2:]); err != nil {
				fatal(err)
			}
			return
		}
	}

	var (
		showVersion = flag.Bool("version", false, "print the version and exit")
		headless    = flag.Bool("headless", false, "record from the terminal instead of the system tray")
		settingsWin = flag.Bool("settings", false, "open the settings window and exit")
		meetingsWin = flag.Bool("meetings", false, "open the meetings window and exit")
		askWin      = flag.Bool("ask-window", false, "same as -meetings (kept for older launchers)")
		meetingDir  = flag.String("meeting", "", "meeting folder for -meetings to open on")
		title       = flag.String("title", "Meeting", "name for the recording (headless mode)")
		outDir      = flag.String("out", "", "where to save recordings (default: ~/Meetings)")
		modelDir    = flag.String("models", "", "model directory (default: user cache)")
		threads     = flag.Int("threads", 0, "transcription threads (0 = automatic)")
		mic         = flag.Bool("mic", true, "capture the microphone")
		system      = flag.Bool("system", true, "capture system audio")
		diarise     = flag.Bool("diarise", false, "identify who is speaking in the system audio")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println("meeting-recorder", version)
		return
	}

	// The settings and meetings windows are their own processes -- these are
	// the modes the tray re-executes itself in. Neither touches an audio
	// device or a model, so they run before the engine is opened, and either
	// can be launched by hand on a machine with no tray at all.
	if *settingsWin || *meetingsWin || *askWin {
		configDir, err := paths.ConfigDir()
		if err != nil {
			fatal(err)
		}
		if *settingsWin {
			settingsui.Run(configDir)
		} else {
			meetingsui.Run(configDir, *meetingDir)
		}
		return
	}

	// Only flags the user actually typed override the saved settings, so the
	// defaults above never silently undo a tray menu choice.
	explicit := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })

	log.SetFlags(log.Ltime)

	cfg, err := buildConfig(*modelDir, *threads)
	if err != nil {
		fatal(err)
	}

	a, err := app.New(cfg)
	if err != nil {
		fatal(err)
	}
	if explicit["mic"] {
		a.OverrideSettings(func(s *settings.Settings) { s.UseMic = *mic })
	}
	if explicit["system"] {
		a.OverrideSettings(func(s *settings.Settings) { s.UseSystem = *system })
	}
	if explicit["diarise"] {
		a.OverrideSettings(func(s *settings.Settings) { s.Diarise = *diarise })
	}
	if *outDir != "" {
		abs, err := filepath.Abs(*outDir)
		if err != nil {
			fatal(err)
		}
		a.OverrideSettings(func(s *settings.Settings) { s.OutputDir = abs })
	}

	if *headless {
		if err := runHeadless(a, *title); err != nil {
			a.Close()
			fatal(err)
		}
		a.Close()
		return
	}

	trayui.Run(a)
}

func buildConfig(modelDir string, threads int) (app.Config, error) {
	cache, err := paths.CacheDir()
	if err != nil {
		return app.Config{}, err
	}
	configDir, err := paths.ConfigDir()
	if err != nil {
		return app.Config{}, err
	}
	if modelDir == "" {
		modelDir = paths.ModelDir(cache)
	}
	return app.Config{
		ModelDir:  modelDir,
		CacheDir:  cache,
		ConfigDir: configDir,
		Threads:   threads,
	}, nil
}

// runHeadless records until the user interrupts, printing lines as they are
// recognised. It exists for machines without a tray and for debugging.
func runHeadless(a *app.App, title string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a.OnNotice(func(msg string) { log.Println("note:", msg) })
	a.OnLine(func(line recorder.Line) {
		fmt.Printf("[%s] %s: %s\n", formatClock(line.Start), speaker(line), line.Text)
	})

	log.Println("preparing model…")
	a.OnStatus(func(s app.Status) {
		if s.State == app.StatePreparing {
			log.Println(s.Detail)
		}
	})
	if err := a.Prepare(ctx); err != nil {
		return err
	}
	a.OnStatus(nil)

	if err := a.Start(title); err != nil {
		return err
	}
	log.Println("recording — press Ctrl-C to stop")

	<-ctx.Done()
	log.Println("stopping…")

	res, err := a.Stop()
	if err != nil {
		log.Println("note:", err)
	}
	if res.TranscriptPath != "" {
		log.Printf("wrote %d lines covering %s to %s", res.Lines, formatClock(res.Duration), res.TranscriptPath)
	}

	// Synchronous, unlike the tray: this process is about to exit, so a
	// summary left running in the background would simply never finish. ctx is
	// already cancelled by the interrupt that stopped the recording, hence a
	// fresh one -- the request has its own timeout from the settings.
	if res.TranscriptPath != "" && a.SummaryEnabled() {
		log.Println("summarising…")
		out, err := a.Summarise(context.Background(), res)
		if err != nil {
			log.Println("note:", err)
		} else {
			log.Println("wrote summary to", out.Path)
		}
	}
	return nil
}

func speaker(line recorder.Line) string {
	if line.Source == audio.SourceMic {
		return "You"
	}
	return "Others"
}

func formatClock(d time.Duration) string {
	d = d.Round(time.Second)
	if h := int(d / time.Hour); h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, int(d%time.Hour/time.Minute), int(d%time.Minute/time.Second))
	}
	return fmt.Sprintf("%02d:%02d", int(d/time.Minute), int(d%time.Minute/time.Second))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "meeting-recorder:", err)
	os.Exit(1)
}
