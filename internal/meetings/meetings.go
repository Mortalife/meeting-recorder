// Package meetings finds recorded meetings on disk.
//
// The recorder writes one folder per session, named "2006-01-02 1504 Title",
// holding transcript.md, transcript.jsonl and optionally summary.md and the
// audio. That convention is written by internal/recorder and read here, and
// this package is the only place that knows how to read it back.
package meetings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"meeting-recorder/internal/paths"
)

// dirLayout is the timestamp prefix the recorder gives a session folder.
const dirLayout = "2006-01-02 1504"

// TranscriptFile and SummaryFile are the documents inside a session folder.
const (
	TranscriptFile = "transcript.md"
	SummaryFile    = "summary.md"
)

// ErrNoMeetings means the recordings folder holds nothing to ask about.
var ErrNoMeetings = errors.New("there are no recorded meetings yet")

// ErrNotFound means no meeting matched a query.
var ErrNotFound = errors.New("no meeting matches that")

// Meeting is one recorded session.
type Meeting struct {
	// Dir is the absolute path to the session folder.
	Dir string
	// Title is the name the meeting was recorded under, without the date.
	Title string
	// Started is when the recording began, taken from the folder name, or
	// from the folder's modification time when it has been renamed.
	Started time.Time
	// HasSummary reports that summary.md was written.
	HasSummary bool
	// Headline is the one-line description of what the meeting was about,
	// written into summary.md's front matter when it was summarised. It is
	// empty for a meeting that has not been summarised, or was summarised by
	// a version that did not write one.
	Headline string
	// Summary is the state of the last attempt to summarise, from InfoFile.
	// List reads only this and Duration from that file; Details reads the
	// rest.
	Summary SummaryStatus
	// Duration is the recording's length, or zero for a meeting recorded
	// before InfoFile existed.
	Duration time.Duration
}

// Details reads everything known about the meeting: its record if it has one,
// or what its transcript log says if it predates them.
func (m Meeting) Details() (Info, error) { return ReadInfo(m.Dir) }

// Name is the session folder's name, which is what a user types to select it.
func (m Meeting) Name() string { return filepath.Base(m.Dir) }

// Path locates a file inside the session folder.
func (m Meeting) Path(name string) string { return filepath.Join(m.Dir, name) }

// Label is a one-line description for a menu or a list.
//
// The headline is preferred over the title because the title is usually just
// "Meeting": a list of times against what each meeting was actually about is
// the only version of this list anyone can pick from without opening folders.
func (m Meeting) Label() string {
	return fmt.Sprintf("%s — %s", m.Started.Format("2 Jan 2006, 15:04"), m.Describe())
}

// Describe is the headline if the meeting has one, and the title otherwise.
func (m Meeting) Describe() string {
	if m.Headline != "" {
		return m.Headline
	}
	return m.Title
}

// Transcript reads the readable transcript.
func (m Meeting) Transcript() (string, error) {
	data, err := os.ReadFile(m.Path(TranscriptFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%q has no transcript to read", m.Name())
		}
		return "", fmt.Errorf("read transcript: %w", err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return "", fmt.Errorf("the transcript of %q is empty", m.Name())
	}
	return string(data), nil
}

// List returns every meeting under root, newest first.
//
// A folder qualifies by containing a transcript, not by being named correctly:
// a user who renames "2026-08-25 1430 Standup" to "Pricing call" has not
// stopped it being a meeting, so the name is parsed when it can be and the
// folder's own timestamp is used when it cannot.
func List(root string) ([]Meeting, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoMeetings
		}
		return nil, fmt.Errorf("read recordings folder: %w", err)
	}

	var found []Meeting
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(dir, TranscriptFile)); err != nil {
			continue
		}
		found = append(found, describe(dir, e.Name()))
	}
	if len(found) == 0 {
		return nil, ErrNoMeetings
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].Started.Equal(found[j].Started) {
			return found[i].Name() > found[j].Name()
		}
		return found[i].Started.After(found[j].Started)
	})
	return found, nil
}

// describe reads what the folder name and its contents say about a session.
func describe(dir, name string) Meeting {
	m := Meeting{Dir: dir, Title: name}

	if len(name) >= len(dirLayout) {
		if started, err := time.ParseInLocation(dirLayout, name[:len(dirLayout)], time.Local); err == nil {
			m.Started = started
			m.Title = strings.TrimSpace(name[len(dirLayout):])
			if m.Title == "" {
				m.Title = "Meeting"
			}
		}
	}
	if m.Started.IsZero() {
		if info, err := os.Stat(dir); err == nil {
			m.Started = info.ModTime()
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, SummaryFile)); err == nil {
		m.HasSummary = true
		m.Headline = Headline(string(data))
	}
	// Only the recorded file, never the fallback: List runs on every refresh
	// of the meetings window, and parsing every old transcript log to find a
	// status none of them has would make that refresh scale with history.
	if data, err := os.ReadFile(filepath.Join(dir, InfoFile)); err == nil {
		var info Info
		if json.Unmarshal(data, &info) == nil {
			m.Summary = info.Summary
			m.Duration = info.Duration.Duration()
		}
	}
	return m
}

// headlineKey is the front matter field holding the one-line summary.
const headlineKey = "summary:"

// Headline pulls the one-line summary out of a summary document's front
// matter, or returns "" when there is none.
//
// The front matter is the YAML-looking block some Markdown tools expect --
// "---", lines of "key: value", "---" -- but this reads only the one field it
// wrote, rather than pretending to be a YAML parser: an unrecognised document
// must degrade to no headline, never to a wrong one.
func Headline(doc string) string {
	rest, ok := strings.CutPrefix(strings.TrimLeft(doc, "\uFEFF \t\r\n"), "---")
	if !ok {
		return ""
	}
	rest = strings.TrimLeft(rest, " \t\r")
	if !strings.HasPrefix(rest, "\n") {
		return ""
	}
	for _, line := range strings.Split(rest, "\n") {
		line = strings.TrimSpace(line)
		if line == "---" {
			return ""
		}
		if value, ok := strings.CutPrefix(line, headlineKey); ok {
			return strings.TrimSpace(strings.Trim(strings.TrimSpace(value), `"`))
		}
	}
	return ""
}

// FrontMatter renders a headline as a front matter block to sit at the top of
// a summary document, or "" when there is no headline to record.
func FrontMatter(headline string) string {
	headline = tidy(headline)
	if headline == "" {
		return ""
	}
	// Quoted, and with any quotes in the text dropped, so a headline
	// containing a colon cannot turn the block into something a real YAML
	// reader would parse differently from Headline above.
	return fmt.Sprintf("---\n%s %q\n---\n\n", headlineKey, strings.ReplaceAll(headline, `"`, ""))
}

// tidy reduces a model's reply to the one line it was asked for. A model told
// to answer in a single line usually does, but the ones that do not add a
// heading marker or a bullet, and a stray second paragraph must not end up
// inside the front matter block.
func tidy(headline string) string {
	for _, line := range strings.Split(headline, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#*->\t "))
		if line != "" {
			return strings.Join(strings.Fields(line), " ")
		}
	}
	return ""
}

// Latest is the most recent meeting.
func Latest(root string) (Meeting, error) {
	all, err := List(root)
	if err != nil {
		return Meeting{}, err
	}
	return all[0], nil
}

// Find selects one meeting by folder name or by a fragment of it -- a date, a
// title, or both. An empty query, or "latest", means the most recent.
//
// An ambiguous fragment is an error naming the candidates rather than a guess.
// Answering a question about the wrong meeting is worse than not answering it,
// because nothing in the answer says which meeting it came from.
func Find(root, query string) (Meeting, error) {
	query = strings.TrimSpace(query)
	if query == "" || strings.EqualFold(query, "latest") || strings.EqualFold(query, "last") {
		return Latest(root)
	}

	all, err := List(root)
	if err != nil {
		return Meeting{}, err
	}

	for _, m := range all {
		if strings.EqualFold(m.Name(), query) {
			return m, nil
		}
	}

	var matched []Meeting
	needle := strings.ToLower(query)
	for _, m := range all {
		if strings.Contains(strings.ToLower(m.Name()), needle) {
			matched = append(matched, m)
		}
	}
	switch len(matched) {
	case 0:
		return Meeting{}, fmt.Errorf("%w: %q", ErrNotFound, query)
	case 1:
		return matched[0], nil
	default:
		return Meeting{}, fmt.Errorf("%q matches %d meetings: %s",
			query, len(matched), strings.Join(names(matched), ", "))
	}
}

func names(ms []Meeting) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Name()
	}
	return out
}

// Root is where recordings live: the folder the user configured, or the
// default. It is here rather than in each caller so the tray, the question
// window and the command line can never disagree about where to look.
func Root(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		return configured, nil
	}
	return paths.RecordingsDir()
}

// Body is a summary document without its front matter: the part a person
// reads. A document with no front matter is returned unchanged.
func Body(doc string) string {
	trimmed := strings.TrimLeft(doc, "\uFEFF \t\r\n")
	rest, ok := strings.CutPrefix(trimmed, "---")
	if !ok {
		return doc
	}
	rest = strings.TrimLeft(rest, " \t\r")
	if !strings.HasPrefix(rest, "\n") {
		return doc
	}
	rest = rest[1:]
	for {
		line, after, found := strings.Cut(rest, "\n")
		if strings.TrimSpace(line) == "---" {
			return strings.TrimLeft(after, "\r\n")
		}
		if !found {
			// Never closed: not front matter after all.
			return doc
		}
		rest = after
	}
}

// ReadSummary returns the summary's readable body, or "" when there is none.
func (m Meeting) ReadSummary() (string, error) {
	data, err := os.ReadFile(m.Path(SummaryFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("read summary: %w", err)
	}
	return strings.TrimSpace(Body(string(data))), nil
}
