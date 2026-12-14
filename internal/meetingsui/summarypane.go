package meetingsui

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/summary"
)

// summaryPane is the Summary tab. It has three faces: the summary itself, an
// empty state that says what summarising will do, and a callout above either
// when an attempt is running, failed or was interrupted.
type summaryPane struct {
	callout *callout

	// Shown with a summary: who wrote it, and what can be done with it.
	toolbar     *fyne.Container
	provenance  *widget.Label
	copy        *widget.Button
	resummarise *widget.Button
	text        *widget.RichText
	raw         string

	// Shown without one.
	empty     *fyne.Container
	emptyBody *widget.Label
	start     *widget.Button
}

func (v *view) buildSummary() fyne.CanvasObject {
	p := &v.summary
	p.callout = newCallout(v.summarise)

	p.provenance = caption("")
	p.copy = iconButton("Copy", theme.ContentCopyIcon(), func() {
		v.copyText(p.raw, "Summary copied to clipboard")
	})
	p.resummarise = iconButton("Re-summarise", theme.ViewRefreshIcon(), v.summarise)
	p.toolbar = container.NewBorder(nil, nil, nil, container.NewHBox(p.copy, p.resummarise),
		container.NewVBox(layout.NewSpacer(), p.provenance, layout.NewSpacer()))
	p.text = markdown("")

	p.emptyBody = secondary("")
	p.emptyBody.Alignment = fyne.TextAlignCenter
	p.start = widget.NewButtonWithIcon("Summarise this meeting", theme.MailComposeIcon(), v.summarise)
	p.start.Importance = widget.HighImportance
	title := heading("No summary yet")
	title.Alignment = fyne.TextAlignCenter
	p.empty = container.NewVBox(
		gap(48),
		container.NewCenter(widget.NewIcon(theme.NewDisabledResource(theme.DocumentIcon()))),
		title,
		p.emptyBody,
		gap(8),
		container.NewCenter(p.start),
	)

	return container.NewVScroll(newColumn(p.callout.box, p.empty, p.toolbar, p.text))
}

func (v *view) showSummary(m meetings.Meeting) {
	p := &v.summary
	cfg := settings.Load(v.settingsPath)
	endpoint := cfg.LLM.Resolved()
	busy := v.busy[m.Dir] || m.Summary.Busy(time.Now(), endpoint.Timeout())

	text, err := m.ReadSummary()
	if err != nil {
		text = ""
	}
	body := withoutFooter(text)
	p.raw = body
	p.text.ParseMarkdown(body)

	model := m.Summary.Model
	if model == "" {
		model = endpoint.Model
	}

	switch {
	case busy:
		p.callout.show(calloutInfo, "Summarising",
			fmt.Sprintf("Sending the transcript to %s. Against a local model this can take a few minutes.", model),
			"", true)
	case m.Summary.State == meetings.SummaryFailed:
		msg := m.Summary.Error
		if text != "" {
			msg += "\n\nThe summary below is from an earlier attempt."
		}
		p.callout.show(calloutWarning,
			fmt.Sprintf("The summary couldn't be written (%s)", m.Summary.Updated.Format("2 Jan, 15:04")),
			msg, "Try again", false)
	case m.Summary.State == meetings.SummaryRunning:
		// Not busy, yet running: whatever was summarising died mid-request.
		p.callout.show(calloutWarning, "The summary was interrupted",
			fmt.Sprintf("It started at %s but never finished.", m.Summary.Updated.Format("15:04")),
			"Try again", false)
	default:
		p.callout.hide()
	}

	if text == "" {
		p.toolbar.Hide()
		p.text.Hide()
		// The failure callout already offers the retry; a second button
		// for the same thing would be noise.
		if m.Summary.State == meetings.SummaryFailed || m.Summary.State == meetings.SummaryRunning || busy {
			p.empty.Hide()
		} else {
			p.emptyBody.SetText(fmt.Sprintf("Summarising sends this meeting's transcript to %s at %s, "+
				"and saves the reply beside it.", endpoint.Model, host(endpoint.BaseURL)))
			p.empty.Show()
		}
	} else {
		p.empty.Hide()
		p.toolbar.Show()
		p.text.Show()
		p.provenance.SetText(provenance(m))
	}

	if busy {
		p.resummarise.Disable()
		p.start.Disable()
	} else {
		p.resummarise.Enable()
		p.start.Enable()
	}
}

// provenance says which model wrote the summary, and when.
func provenance(m meetings.Meeting) string {
	s := m.Summary
	if s.Model == "" || s.State == meetings.SummaryFailed {
		return "AI summary"
	}
	return fmt.Sprintf("Written by %s · %s", s.Model, s.Updated.Format("2 Jan 2006, 15:04"))
}

// withoutFooter drops the "Summarised by …" line summary.Document appends,
// which the toolbar already says. It is kept in the file, where nothing else
// records it.
func withoutFooter(doc string) string {
	idx := strings.LastIndex(doc, "\n---\n")
	if idx < 0 {
		return doc
	}
	tail := strings.TrimSpace(doc[idx+len("\n---\n"):])
	if strings.HasPrefix(tail, "_Summarised by") && !strings.Contains(tail, "\n") {
		return strings.TrimSpace(doc[:idx])
	}
	return doc
}

// host is the endpoint as a person would name it: the server, not the path.
func host(base string) string {
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}

// summarise runs a summary of the selected meeting, confirming first when it
// would replace one that exists.
func (v *view) summarise() {
	if !v.selected {
		return
	}
	m := v.current
	if v.summary.raw == "" {
		v.startSummary(m)
		return
	}
	dialog.ShowConfirm("Replace the summary?",
		"The current summary is kept until the new one has been written,\nso nothing is lost if this fails.",
		func(ok bool) {
			if ok {
				v.startSummary(m)
			}
		}, v.window)
}

func (v *view) startSummary(m meetings.Meeting) {
	// Reloaded per attempt rather than at startup: the settings window is a
	// sibling process, and the usual reason to summarise again is that the
	// key or endpoint was just fixed there.
	cfg := settings.Load(v.settingsPath)

	v.busy[m.Dir] = true
	v.setStatus(fmt.Sprintf("Summarising “%s” with %s…", m.Describe(), cfg.LLM.Resolved().Model))
	v.list.Refresh()
	if v.current.Dir == m.Dir {
		v.showSummary(v.current)
	}

	go func() {
		res, err := summary.Write(context.Background(), cfg, m.Dir, nil)
		fyne.Do(func() {
			delete(v.busy, m.Dir)
			switch {
			case err != nil && res.Path == "":
				v.setStatus("Summary failed: " + err.Error())
			case err != nil:
				v.setStatus("Summary written, with a problem: " + err.Error())
			default:
				v.setStatus("Summary written")
			}
			// Reloaded from disk rather than patched in place: the status
			// file is the single account of what happened.
			v.reload("")
			if v.current.Dir == m.Dir {
				v.showHeader(v.current)
				v.showSummary(v.current)
				v.showDetails(v.current)
				v.tabs.SelectIndex(0)
			}
		})
	}()
}
