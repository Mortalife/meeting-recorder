package meetingsui

import (
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
	"meeting-recorder/internal/uitheme"
)

type forced struct {
	fyne.Theme
	v fyne.ThemeVariant
}

func (f forced) Color(n fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	return f.Theme.Color(n, f.v)
}

const richScript = `# Pricing review

- Started: 14 Dec 2026 10:00

---

**You** _[00:00]_
Okay, let's get going. The main thing today is whether we move the Team plan to per-seat pricing before the January launch.

**Speaker 1** _[00:12]_
I've run the numbers on the last quarter. About seventy percent of our Team accounts have fewer than eight seats, so per-seat would actually be a price cut for most of them.

**Speaker 2** _[00:41]_
That's the bit I'm worried about. If we cut revenue on the small accounts we need the large ones to make it up, and we only have a handful of those.

**You** _[01:05]_
What if we set a floor? Five seats minimum, then per-seat above that.

**Speaker 1** _[01:14]_
That works. It keeps the small accounts roughly where they are today.
`

const richSummary = `## Summary
The team agreed to move the Team plan to per-seat pricing with a five-seat minimum, shipping with the January launch.

## Decisions
- Per-seat pricing for Team, with a **five-seat floor**.
- Existing customers keep their current price until renewal.

## Action items
- **Speaker 1** — model revenue impact for accounts above 20 seats, by Friday.
- **You** — draft the customer email announcing the change.
- **Speaker 2** — check billing can prorate mid-cycle seat changes.

## Open questions
- Do annual plans get the same floor?
`

func relayoutAll(o fyne.CanvasObject) {
	if o == nil || !o.Visible() {
		return
	}
	switch x := o.(type) {
	case *fyne.Container:
		if x.Layout != nil {
			x.Layout.Layout(x.Objects, x.Size())
		}
		for _, c := range x.Objects {
			relayoutAll(c)
		}
	case fyne.Widget:
		r := test.WidgetRenderer(x)
		r.Layout(x.Size())
		for _, c := range r.Objects() {
			relayoutAll(c)
		}
	}
}

// TestRenderScreens writes screenshots of the window, light and dark, to
// $RENDER_DIR for a design review. It is skipped otherwise.
func TestRenderScreens(t *testing.T) {
	out := os.Getenv("RENDER_DIR")
	if out == "" {
		t.Skip("RENDER_DIR not set")
	}
	for _, variant := range []struct {
		name string
		v    fyne.ThemeVariant
	}{{"light", theme.VariantLight}, {"dark", theme.VariantDark}} {
		root, cfgDir := t.TempDir(), t.TempDir()
		cfg := settings.Defaults()
		cfg.OutputDir = root
		settings.Save(settings.Path(cfgDir), cfg)
		mk := func(name, sum, head string, info meetings.Info) string {
			d := filepath.Join(root, name)
			os.MkdirAll(d, 0o755)
			os.WriteFile(filepath.Join(d, meetings.TranscriptFile), []byte(richScript), 0o644)
			if sum != "" {
				os.WriteFile(filepath.Join(d, meetings.SummaryFile), []byte(meetings.FrontMatter(head)+sum+"\n---\n_Summarised by `qwen3:14b` via http://localhost:11434/v1 on 14 Dec 2026 from the transcript in this folder._\n"), 0o644)
			}
			meetings.WriteInfo(d, info)
			return d
		}
		now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local)
		done := mk("2026-12-14 1000 Pricing review", richSummary, "Team plan moves to per-seat pricing with a five-seat floor", meetings.Info{
			Title: "Pricing review", Started: now, Ended: now.Add(32 * time.Minute), Duration: 1920, Utterances: 41,
			Participants: []string{"You", "Speaker 1", "Speaker 2"}, Sources: []string{"microphone", "system audio"}, Diarised: true,
			Summary: meetings.SummaryStatus{State: meetings.SummaryDone, Model: "qwen3:14b", Updated: now.Add(34 * time.Minute)}})
		failed := mk("2026-12-14 0915 Standup", "", "", meetings.Info{Title: "Standup", Duration: 840, Utterances: 12,
			Participants: []string{"You", "Others"}, Sources: []string{"microphone", "system audio"},
			Summary: meetings.SummaryStatus{State: meetings.SummaryFailed, Error: "401 Unauthorized: invalid api key", Model: "gpt-5", Updated: now.Add(-30 * time.Minute)}})
		none := mk("2026-12-11 1400 Retro", "", "", meetings.Info{Title: "Retro", Duration: 2700, Participants: []string{"You", "Speaker 1"}})
		mk("2026-12-13 1100 Hiring sync", "## Summary\nShort.", "Two candidates through to final round", meetings.Info{Title: "Hiring sync", Duration: 1500,
			Summary: meetings.SummaryStatus{State: meetings.SummaryDone, Model: "qwen3:14b", Updated: now}})
		mk("2026-11-20 1600 Board prep", "## Summary\nShort.", "Board deck narrative settled around retention", meetings.Info{Title: "Board prep", Duration: 3900,
			Summary: meetings.SummaryStatus{State: meetings.SummaryDone, Model: "qwen3:14b", Updated: now}})

		a := test.NewApp()
		a.Settings().SetTheme(forced{uitheme.New(), variant.v})
		w := a.NewWindow("Meetings")
		w.SetPadded(false)
		v := newView(a, w, settings.Path(cfgDir))
		v.now = func() time.Time { return now.Add(7 * time.Hour) }
		w.SetContent(v.build())
		w.Resize(fyne.NewSize(1100, 740))

		shot := func(name string) {
			// The real driver re-lays out anything whose minimum size changed,
			// every frame; the test canvas does not, so do it here.
			for i := 0; i < 4; i++ {
				relayoutAll(w.Content())
			}
			f, _ := os.Create(filepath.Join(out, variant.name+"-"+name+".png"))
			png.Encode(f, w.Canvas().Capture())
			f.Close()
		}
		v.reload(done)
		shot("summary")
		v.tabs.SelectIndex(1)
		shot("transcript")
		v.tabs.SelectIndex(3)
		shot("details")
		v.tabs.SelectIndex(2)
		v.question.entry.SetText("")
		v.showAnswer("The floor is **five seats**. Anything above that is billed per seat.")
		shot("ask")
		v.tabs.SelectIndex(0)
		v.reload(failed)
		shot("failed")
		v.reload(none)
		shot("empty")
		a.Quit()
	}
}
