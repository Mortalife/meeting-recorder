package meetings

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// InfoFile is the meeting's own record of itself: the facts known when the
// recording stopped, and what has happened to it since. It is JSON rather than
// front matter because two processes update it -- the tray when a summary
// finishes, the meetings window when one is retried -- and a field-by-field
// read-modify-write is only safe on a format with a real parser.
const InfoFile = "meeting.json"

// logFile is the per-utterance log the recorder writes as it goes. It is read
// here only to describe meetings recorded before InfoFile existed.
const logFile = "transcript.jsonl"

// SummaryState says where a meeting's summary is in its life.
type SummaryState string

const (
	// SummaryNone means nobody has asked for one.
	SummaryNone SummaryState = ""
	// SummaryRunning means a request is in flight, in this process or another.
	SummaryRunning SummaryState = "running"
	// SummaryDone means summary.md was written.
	SummaryDone SummaryState = "done"
	// SummaryFailed means the last attempt failed; SummaryStatus.Error says why.
	SummaryFailed SummaryState = "failed"
)

// SummaryStatus is the outcome of the most recent attempt to summarise.
type SummaryStatus struct {
	State SummaryState `json:"state,omitempty"`
	// Error is the reason the last attempt failed.
	Error string `json:"error,omitempty"`
	// Model is what wrote, or was asked to write, the summary.
	Model string `json:"model,omitempty"`
	// Updated is when the state last changed. A "running" state older than
	// any request could last is a process that died mid-request, not a
	// summary still on its way.
	Updated time.Time `json:"updated,omitzero"`
}

// Info is what is known about one recording beyond its transcript.
type Info struct {
	Title    string    `json:"title,omitempty"`
	Started  time.Time `json:"started,omitzero"`
	Ended    time.Time `json:"ended,omitzero"`
	Duration Seconds   `json:"duration_seconds,omitempty"`
	// Utterances counts transcribed lines.
	Utterances int `json:"utterances"`
	// Participants names every distinct voice in the transcript, as it is
	// labelled there: "You", "Others", "Speaker 1"...
	Participants []string `json:"participants,omitempty"`
	// Sources lists what was captured: "microphone", "system audio".
	Sources []string `json:"sources,omitempty"`
	// Diarised reports that speaker identification ran on the call audio.
	Diarised bool `json:"diarised,omitempty"`
	// AudioSaved reports that WAV files were kept alongside the transcript.
	AudioSaved bool `json:"audio_saved,omitempty"`
	// Problems are non-fatal faults during recording, such as dropped audio.
	Problems []string `json:"problems,omitempty"`

	Summary SummaryStatus `json:"summary,omitzero"`

	// Estimated is true when this was pieced together from an older
	// meeting's transcript log rather than written when it stopped, so the
	// UI can avoid presenting a guess as a fact. It is stored, because adding
	// a summary status to such a meeting saves the estimate as its record.
	Estimated bool `json:"estimated,omitempty"`
}

// Seconds is a duration stored as a plain number, which is what anyone
// reading the file by hand expects to see.
type Seconds float64

// Duration converts back.
func (s Seconds) Duration() time.Duration { return time.Duration(float64(s) * float64(time.Second)) }

// ReadInfo loads a session folder's record. A folder from before the record
// existed is described from its transcript log instead, so every meeting has
// something to show; only a folder with neither is an error.
func ReadInfo(dir string) (Info, error) {
	data, err := os.ReadFile(filepath.Join(dir, InfoFile))
	if err == nil {
		var info Info
		if err := json.Unmarshal(data, &info); err != nil {
			return Info{}, fmt.Errorf("read %s: %w", InfoFile, err)
		}
		return info, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Info{}, fmt.Errorf("read %s: %w", InfoFile, err)
	}
	return infoFromLog(dir)
}

// WriteInfo replaces the folder's record atomically, so a reader in another
// process never sees half a file.
func WriteInfo(dir string, info Info) error {
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", InfoFile, err)
	}
	tmp, err := os.CreateTemp(dir, ".meeting.*.json")
	if err != nil {
		return fmt.Errorf("write %s: %w", InfoFile, err)
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", InfoFile, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", InfoFile, err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, InfoFile)); err != nil {
		return fmt.Errorf("write %s: %w", InfoFile, err)
	}
	return nil
}

// SetSummaryStatus records a summary's progress without disturbing the rest
// of the record. A meeting with no record yet gets one, built from its log, so
// the status has somewhere to live.
func SetSummaryStatus(dir string, status SummaryStatus) error {
	info, err := ReadInfo(dir)
	if err != nil {
		// The status matters more than the facts around it: a record with
		// only a status is still one the UI can act on.
		info = Info{}
	}
	if status.Updated.IsZero() {
		status.Updated = time.Now()
	}
	info.Summary = status
	return WriteInfo(dir, info)
}

// infoFromLog reconstructs what it can from transcript.jsonl.
func infoFromLog(dir string) (Info, error) {
	f, err := os.Open(filepath.Join(dir, logFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Info{}, fmt.Errorf("%q has no record of the meeting", filepath.Base(dir))
		}
		return Info{}, fmt.Errorf("read %s: %w", logFile, err)
	}
	defer f.Close()

	var (
		info = Info{Estimated: true}
		end  float64
		seen = map[string]bool{}
	)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var entry struct {
			End     float64 `json:"end_seconds"`
			Speaker string  `json:"speaker"`
		}
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		info.Utterances++
		if entry.End > end {
			end = entry.End
		}
		if entry.Speaker != "" && !seen[entry.Speaker] {
			seen[entry.Speaker] = true
			info.Participants = append(info.Participants, entry.Speaker)
		}
	}
	if err := scanner.Err(); err != nil {
		return Info{}, fmt.Errorf("read %s: %w", logFile, err)
	}
	SortParticipants(info.Participants)
	// The last utterance ending is a lower bound on the length of the
	// meeting, not the length itself -- but it is the best an old folder can
	// offer, and Estimated tells the UI to say so.
	info.Duration = Seconds(end)
	return info, nil
}

// SortParticipants orders labels the way a reader expects: the user first,
// then numbered speakers in number order, then anyone else.
func SortParticipants(names []string) {
	rank := func(s string) (int, int) {
		switch {
		case s == "You":
			return 0, 0
		case len(s) > 8 && s[:8] == "Speaker ":
			var n int
			fmt.Sscanf(s[8:], "%d", &n)
			return 1, n
		default:
			return 2, 0
		}
	}
	sort.SliceStable(names, func(i, j int) bool {
		ri, ni := rank(names[i])
		rj, nj := rank(names[j])
		if ri != rj {
			return ri < rj
		}
		if ni != nj {
			return ni < nj
		}
		return names[i] < names[j]
	})
}

// Busy reports whether a summary is genuinely in flight. requestTimeout is
// the endpoint's timeout: past twice that -- a summary is two requests -- plus
// a minute's slack, the process that set "running" is assumed to have died
// mid-request, and the meeting can be summarised again rather than showing
// "summarising" forever.
func (s SummaryStatus) Busy(now time.Time, requestTimeout time.Duration) bool {
	return s.State == SummaryRunning && now.Sub(s.Updated) < 2*requestTimeout+time.Minute
}

// Length describes a duration the way a person would say it: "45 sec",
// "32 min", "1 hr 5 min".
func Length(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d <= 0:
		return "0 sec"
	case d < time.Minute:
		return fmt.Sprintf("%d sec", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int((d+30*time.Second)/time.Minute))
	default:
		d = d.Round(time.Minute)
		h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
		if m == 0 {
			return fmt.Sprintf("%d hr", h)
		}
		return fmt.Sprintf("%d hr %d min", h, m)
	}
}
