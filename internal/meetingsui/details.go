package meetingsui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/meetings"
)

// detailsPane is the Details tab: the record of the meeting, in groups a
// person scans for -- when, who, how it was recorded, where it lives.
type detailsPane struct {
	body *fyne.Container
}

func (v *view) buildDetails() fyne.CanvasObject {
	v.details.body = container.NewVBox()
	return container.NewVScroll(newColumn(v.details.body))
}

func (v *view) showDetails(m meetings.Meeting) {
	info, err := m.Details()
	var sections []fyne.CanvasObject
	section := func(title string, rows ...fyne.CanvasObject) {
		if len(rows) == 0 {
			return
		}
		if len(sections) > 0 {
			sections = append(sections, gap(18))
		}
		sections = append(sections, heading(title), gap(2))
		sections = append(sections, rows...)
	}

	when := facts(
		"Date", m.Started.Format("Monday 2 January 2006"),
		"Time", timeRange(m, info, err),
		"Length", length(info, err),
	)
	section("When", when)

	if err == nil && len(info.Participants) > 0 {
		chips := make([]fyne.CanvasObject, 0, len(info.Participants))
		for _, p := range info.Participants {
			chips = append(chips, chip(p))
		}
		note := participantNote(info)
		rows := []fyne.CanvasObject{container.NewHBox(chips...)}
		if note != "" {
			rows = append(rows, caption(note))
		}
		section("People", rows...)
	}

	if err != nil {
		section("Recording", secondary(err.Error()))
	} else {
		rows := []string{
			"Utterances", fmt.Sprintf("%d", info.Utterances),
			"Captured", strings.Join(info.Sources, " and "),
		}
		if !info.Estimated {
			rows = append(rows,
				"Speakers identified", yesNo(info.Diarised),
				"Audio kept", yesNo(info.AudioSaved))
		}
		recording := []fyne.CanvasObject{facts(rows...)}
		if len(info.Problems) > 0 {
			problems := secondary(strings.Join(info.Problems, "\n"))
			problems.Importance = widget.WarningImportance
			recording = append(recording, problems)
		}
		if info.Estimated {
			recording = append(recording, caption("Recorded before this app kept a record of each meeting, "+
				"so these figures are read back from the transcript."))
		}
		section("Recording", recording...)
	}

	section("Summary", facts("Status", summaryLine(m)))

	path := widget.NewLabel(m.Dir)
	path.Wrapping = fyne.TextWrapBreak
	path.TextStyle = fyne.TextStyle{Monospace: true}
	path.SizeName = theme.SizeNameCaptionText
	open := iconButton("Open folder", theme.FolderOpenIcon(), v.openFolder)
	section("Folder", path, container.NewHBox(open, layout.NewSpacer()))

	v.details.body.Objects = sections
	v.details.body.Refresh()
}

// facts lays out label/value pairs, skipping empty values. The labels are
// secondary and left-aligned: a ragged right edge of bold labels, which is
// what Fyne's form draws, is the look this window is moving away from.
func facts(pairs ...string) fyne.CanvasObject {
	grid := container.New(layout.NewFormLayout())
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			continue
		}
		value := widget.NewLabel(pairs[i+1])
		value.Wrapping = fyne.TextWrapWord
		grid.Add(withWidth(150, secondary(pairs[i])))
		grid.Add(value)
	}
	return grid
}

func timeRange(m meetings.Meeting, info meetings.Info, err error) string {
	if err == nil && !info.Ended.IsZero() {
		return fmt.Sprintf("%s – %s", info.Started.Format("15:04"), info.Ended.Format("15:04"))
	}
	return m.Started.Format("15:04")
}

func length(info meetings.Info, err error) string {
	if err != nil {
		return ""
	}
	d := info.Duration.Duration()
	if d <= 0 {
		return ""
	}
	if info.Estimated {
		return "about " + meetings.Length(d)
	}
	return meetings.Length(d)
}

// participantNote explains the one label that is not a person.
func participantNote(info meetings.Info) string {
	for _, p := range info.Participants {
		if p == "Others" {
			return "“Others” is everyone on the call: speaker identification was off, so they share one label."
		}
	}
	return ""
}

func summaryLine(m meetings.Meeting) string {
	s := m.Summary
	switch s.State {
	case meetings.SummaryRunning:
		return "in progress with " + s.Model
	case meetings.SummaryFailed:
		return fmt.Sprintf("failed %s: %s", s.Updated.Format("2 Jan, 15:04"), s.Error)
	case meetings.SummaryDone:
		return fmt.Sprintf("written by %s, %s", s.Model, s.Updated.Format("2 Jan 2006, 15:04"))
	}
	if m.HasSummary {
		return "written"
	}
	return "not summarised"
}

func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}
