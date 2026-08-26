package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"meeting-recorder/internal/ask"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/paths"
	"meeting-recorder/internal/settings"
)

// askUsage is printed for -h and for a call with nothing to ask.
const askUsage = `usage: meeting-recorder ask [options] <question>

Ask the configured AI endpoint a question about a recorded meeting. With no
-meeting, the most recent one is used.

  meeting-recorder ask "what did we decide about pricing?"
  meeting-recorder ask -meeting pricing "who is sending the contract?"
  meeting-recorder ask -list

Options:
`

// runAsk is the "ask" subcommand. It is deliberately separate from the
// recorder's own flags: asking touches no audio device and loads no model, so
// it must not pay for -mic, -diarise or the ONNX runtime to answer a question.
func runAsk(args []string) error {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, askUsage)
		fs.PrintDefaults()
	}
	var (
		which = fs.String("meeting", "", "which meeting to ask about: a folder name, or part of one (default: the most recent)")
		root  = fs.String("out", "", "where recordings are saved (default: the configured folder)")
		list  = fs.Bool("list", false, "list the recorded meetings and exit")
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

	if *list {
		return listMeetings(dir)
	}

	question := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if question == "" {
		fs.Usage()
		return errors.New("no question given")
	}

	meeting, err := meetings.Find(dir, *which)
	if err != nil {
		return err
	}

	// Ctrl-C cancels the request rather than killing the process mid-write, so
	// a half-written questions.md is never left behind.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintf(os.Stderr, "asking about %s…\n", meeting.Name())
	answer, err := ask.Answer(ctx, cfg, meeting, question)
	if answer == "" {
		return err
	}
	// The answer goes to stdout so it can be piped; anything that went wrong
	// while logging it is a warning on stderr, not a lost answer.
	fmt.Println(answer)
	if err != nil {
		fmt.Fprintln(os.Stderr, "note:", err)
	}
	return nil
}

func listMeetings(dir string) error {
	all, err := meetings.List(dir)
	if err != nil {
		return err
	}
	for _, m := range all {
		marker := " "
		if m.HasSummary {
			marker = "*"
		}
		// The folder name comes first because it is what -meeting takes; the
		// headline is what says which one you want.
		if m.Headline != "" {
			fmt.Printf("%s %s — %s\n", marker, m.Name(), m.Headline)
			continue
		}
		fmt.Printf("%s %s\n", marker, m.Name())
	}
	fmt.Fprintf(os.Stderr, "\n%d meetings in %s (* has a summary)\n", len(all), dir)
	return nil
}
