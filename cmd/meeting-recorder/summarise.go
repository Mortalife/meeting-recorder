package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/paths"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/summary"
)

const summariseUsage = `usage: meeting-recorder summarise [options]

Summarise a recorded meeting with the configured AI endpoint, replacing any
summary it already has. With no -meeting, the most recent one is used. This
works whether or not automatic summaries are switched on: asking for one is
the consent.

  meeting-recorder summarise
  meeting-recorder summarise -meeting pricing

Options:
`

// runSummarise is the "summarise" subcommand: the terminal's way to retry a
// summary that failed, or to redo one with a better model or prompt.
func runSummarise(args []string) error {
	fs := flag.NewFlagSet("summarise", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, summariseUsage)
		fs.PrintDefaults()
	}
	var (
		which = fs.String("meeting", "", "which meeting: a folder name, or part of one (default: the most recent)")
		root  = fs.String("out", "", "where recordings are saved (default: the configured folder)")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}

	configDir, err := paths.ConfigDir()
	if err != nil {
		return err
	}
	cfg := settings.Load(settings.Path(configDir))
	if *root == "" {
		*root = cfg.OutputDir
	}
	dir, err := meetings.Root(*root)
	if err != nil {
		return err
	}
	meeting, err := meetings.Find(dir, *which)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintf(os.Stderr, "summarising %s with %s…\n", meeting.Name(), cfg.LLM.Resolved().Model)
	res, err := summary.Write(ctx, cfg, meeting.Dir, nil)
	if res.Path == "" {
		return err
	}
	if res.Headline != "" {
		fmt.Fprintln(os.Stderr, res.Headline)
	}
	fmt.Println(res.Path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "note:", err)
	}
	return nil
}
