package recorder

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"meeting-recorder/internal/audio"
)

// blockGap is the pause that starts a fresh timestamped block even when the
// same speaker continues.
const blockGap = 30 * time.Second

// sourceLabels name the two capture sources when nothing more specific is
// known about who was talking.
var sourceLabels = map[audio.Source]string{
	audio.SourceMic:    "You",
	audio.SourceSystem: "Others",
}

// label names the speaker of one line. Diarisation only ever refines the
// system audio source, so the microphone stays "You" -- it is one person, and
// that person is the user.
func label(line Line) string {
	if line.Source == audio.SourceSystem && line.Speaker != UnknownSpeaker {
		return fmt.Sprintf("Speaker %d", line.Speaker)
	}
	return sourceLabels[line.Source]
}

// transcriptWriter owns one session's output folder. Lines are appended to a
// JSONL log as they are recognised, so a crash mid-meeting still leaves every
// utterance on disk; the readable transcript is rendered at the end.
type transcriptWriter struct {
	dir     string
	title   string
	started time.Time

	log    *os.File
	logBuf *bufio.Writer
	enc    *json.Encoder
}

func newTranscriptWriter(opts Options) (*transcriptWriter, error) {
	started := time.Now()
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = "Meeting"
	}

	dir := filepath.Join(opts.OutputDir, fmt.Sprintf("%s %s",
		started.Format("2006-01-02 1504"), sanitise(title)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create session dir: %w", err)
	}

	log, err := os.Create(filepath.Join(dir, "transcript.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("create transcript log: %w", err)
	}
	buf := bufio.NewWriter(log)
	return &transcriptWriter{
		dir:     dir,
		title:   title,
		started: started,
		log:     log,
		logBuf:  buf,
		enc:     json.NewEncoder(buf),
	}, nil
}

func (w *transcriptWriter) audioPath(src audio.Source) string {
	name := "microphone.wav"
	if src == audio.SourceSystem {
		name = "system.wav"
	}
	return filepath.Join(w.dir, name)
}

type logEntry struct {
	Start   float64 `json:"start_seconds"`
	End     float64 `json:"end_seconds"`
	Speaker string  `json:"speaker"`
	Text    string  `json:"text"`
}

func newLogEntry(line Line) logEntry {
	return logEntry{
		Start:   line.Start.Seconds(),
		End:     line.End.Seconds(),
		Speaker: label(line),
		Text:    line.Text,
	}
}

// append records one line to the crash-safe log. It flushes every time:
// meetings are long and utterances are rare enough that the cost is nothing
// next to losing an hour of transcript.
func (w *transcriptWriter) append(line Line) error {
	if w.log == nil {
		return nil
	}
	if err := w.enc.Encode(newLogEntry(line)); err != nil {
		return fmt.Errorf("write transcript log: %w", err)
	}
	if err := w.logBuf.Flush(); err != nil {
		return fmt.Errorf("flush transcript log: %w", err)
	}
	return nil
}

// finish renders the human-readable transcript and closes the log.
func (w *transcriptWriter) finish(lines []Line, duration time.Duration) (string, error) {
	if err := w.closeLog(); err != nil {
		return "", err
	}
	// Speakers are only known once the session ends, so the live log was
	// written before anyone had a name. Rewrite it now that they do.
	if err := w.rewriteLog(lines); err != nil {
		return "", err
	}

	// Utterances are appended in recognition order, which can differ from
	// speaking order when two sources finish out of step.
	ordered := slices.Clone(lines)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Start < ordered[j].Start })

	path := filepath.Join(w.dir, "transcript.md")
	f, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("create transcript: %w", err)
	}
	defer f.Close()

	out := bufio.NewWriter(f)
	fmt.Fprintf(out, "# %s\n\n", w.title)
	fmt.Fprintf(out, "- **Date:** %s\n", w.started.Format("Monday, 2 January 2006 at 15:04"))
	fmt.Fprintf(out, "- **Duration:** %s\n", formatClock(duration))
	fmt.Fprintf(out, "- **Transcribed locally** with Parakeet TDT 0.6b v3\n")
	if speakers := countSpeakers(lines); speakers > 0 {
		fmt.Fprintf(out, "- **Speakers identified** with Sortformer: %d in the call audio\n", speakers)
	}
	fmt.Fprint(out, "\n---\n\n")

	if len(ordered) == 0 {
		fmt.Fprintln(out, "_No speech was detected during this recording._")
	}

	// Consecutive utterances from one speaker read better merged into a
	// paragraph than split into a line each -- but only while they are close
	// together. Without the gap check, a speaker holding the floor for ten
	// minutes produces one wall of text under a single timestamp.
	var (
		lastSpeaker string
		lastEnd     time.Duration
	)
	for _, line := range ordered {
		speaker := label(line)
		if speaker != lastSpeaker || line.Start-lastEnd > blockGap {
			if lastSpeaker != "" {
				fmt.Fprintln(out)
			}
			fmt.Fprintf(out, "**%s** _[%s]_\n", speaker, formatClock(line.Start))
			lastSpeaker = speaker
		}
		fmt.Fprintf(out, "%s\n", line.Text)
		lastEnd = line.Start
	}

	if err := out.Flush(); err != nil {
		return "", fmt.Errorf("write transcript: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close transcript: %w", err)
	}
	return path, nil
}

// countSpeakers reports how many distinct diarised speakers appear.
func countSpeakers(lines []Line) int {
	seen := map[int]bool{}
	for _, line := range lines {
		if line.Source == audio.SourceSystem && line.Speaker != UnknownSpeaker {
			seen[line.Speaker] = true
		}
	}
	return len(seen)
}

// rewriteLog replaces the live log with the attributed lines. It writes a
// temp file and renames, so an interrupted rewrite leaves the original log
// intact rather than a half-written one.
func (w *transcriptWriter) rewriteLog(lines []Line) error {
	path := filepath.Join(w.dir, "transcript.jsonl")
	tmp, err := os.CreateTemp(w.dir, ".transcript.*.jsonl")
	if err != nil {
		return fmt.Errorf("rewrite transcript log: %w", err)
	}
	defer os.Remove(tmp.Name())

	buf := bufio.NewWriter(tmp)
	enc := json.NewEncoder(buf)
	for _, line := range lines {
		if err := enc.Encode(newLogEntry(line)); err != nil {
			tmp.Close()
			return fmt.Errorf("rewrite transcript log: %w", err)
		}
	}
	if err := buf.Flush(); err != nil {
		tmp.Close()
		return fmt.Errorf("rewrite transcript log: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("rewrite transcript log: %w", err)
	}
	return os.Rename(tmp.Name(), path)
}

// abort closes the log for a session that never started properly.
func (w *transcriptWriter) abort() error {
	if err := w.closeLog(); err != nil {
		return err
	}
	return os.RemoveAll(w.dir)
}

func (w *transcriptWriter) closeLog() error {
	if w.log == nil {
		return nil
	}
	f := w.log
	w.log = nil
	if err := w.logBuf.Flush(); err != nil {
		f.Close()
		return fmt.Errorf("flush transcript log: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close transcript log: %w", err)
	}
	return nil
}

func formatClock(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d / time.Hour)
	m := int(d % time.Hour / time.Minute)
	s := int(d % time.Minute / time.Second)
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// unsafeChars covers the union of what Windows and POSIX reject in a filename.
var unsafeChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

func sanitise(name string) string {
	cleaned := strings.TrimSpace(unsafeChars.ReplaceAllString(name, "-"))
	cleaned = strings.Trim(cleaned, ". ")
	if cleaned == "" {
		return "Meeting"
	}
	if len(cleaned) > 60 {
		cleaned = strings.TrimSpace(cleaned[:60])
	}
	return cleaned
}
