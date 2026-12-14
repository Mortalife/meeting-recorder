package trayui

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"meeting-recorder/internal/app"
	"meeting-recorder/internal/appicon"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/notify"
	"meeting-recorder/internal/paths"
)

// processedMessage is what the user is told when a meeting finishes
// processing: a notification, and the menu entry that outlasts it.
type processedMessage struct {
	note notify.Notification
	menu string
}

// noteLimit keeps an error readable in a notification bubble. The full text
// is in the meetings window and the log.
const noteLimit = 160

// describeProcessed turns an outcome into words. It is separate from the tray
// so the wording -- the only part of this anyone reads -- can be tested
// without a desktop.
func describeProcessed(p app.Processed) processedMessage {
	res := p.Result
	if res.TranscriptPath == "" {
		reason := "nothing was recorded"
		if p.StopErr != nil {
			reason = p.StopErr.Error()
		}
		return processedMessage{
			note: notify.Notification{
				Title: "The meeting could not be saved",
				Body:  shorten(reason),
			},
		}
	}

	facts := []string{meetings.Length(res.Duration)}
	if res.Lines == 1 {
		facts = append(facts, "1 line")
	} else {
		facts = append(facts, fmt.Sprintf("%d lines", res.Lines))
	}
	if res.Speakers > 0 {
		facts = append(facts, fmt.Sprintf("%d speakers identified", res.Speakers))
	}
	about := strings.Join(facts, " · ")

	var warning string
	if p.StopErr != nil {
		warning = "\nNote: " + shorten(p.StopErr.Error())
	}

	switch {
	case !p.Summarised:
		return processedMessage{
			note: notify.Notification{Title: "Meeting saved", Body: about + warning},
			menu: "Last meeting: saved — open",
		}
	case p.SummaryErr != nil:
		return processedMessage{
			note: notify.Notification{
				Title: "Meeting saved, but the summary failed",
				Body:  shorten(p.SummaryErr.Error()) + "\nOpen it from Meetings to try again." + warning,
			},
			menu: "Last meeting: summary failed — open to retry",
		}
	default:
		body := about
		if p.Summary.Headline != "" {
			body = p.Summary.Headline + "\n" + about
		}
		return processedMessage{
			note: notify.Notification{Title: "Meeting summary ready", Body: body + warning},
			menu: "Last meeting: summary ready — open",
		}
	}
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > noteLimit {
		return string(r[:noteLimit-1]) + "…"
	}
	return s
}

// iconFile writes the application icon somewhere the notification daemon can
// read it, and returns the path, or "" if it could not. Rewritten every
// launch, so a new version's icon replaces the old one.
func iconFile() string {
	cache, err := paths.CacheDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(cache, "meeting-recorder.png")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return ""
	}
	if err := os.WriteFile(path, appicon.Resource().Content(), 0o644); err != nil {
		log.Println("notification icon:", err)
		return ""
	}
	return path
}
