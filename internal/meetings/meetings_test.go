package meetings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// write creates a session folder with a transcript, and optionally a summary.
func write(t *testing.T, root, name, transcript string, summary bool) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	if transcript != "" {
		if err := os.WriteFile(filepath.Join(dir, TranscriptFile), []byte(transcript), 0o644); err != nil {
			t.Fatalf("write transcript: %v", err)
		}
	}
	if summary {
		if err := os.WriteFile(filepath.Join(dir, SummaryFile), []byte("## Summary"), 0o644); err != nil {
			t.Fatalf("write summary: %v", err)
		}
	}
	return dir
}

func TestListReturnsNewestFirst(t *testing.T) {
	root := t.TempDir()
	write(t, root, "2026-08-20 0900 Standup", "morning", false)
	write(t, root, "2026-08-25 1430 Pricing call", "pricing", true)
	write(t, root, "2026-08-22 1100 Retro", "retro", false)

	all, err := List(root)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("found %d meetings, want 3", len(all))
	}

	want := []string{"Pricing call", "Retro", "Standup"}
	for i, w := range want {
		if all[i].Title != w {
			t.Errorf("meeting %d = %q, want %q", i, all[i].Title, w)
		}
	}
	if !all[0].HasSummary || all[1].HasSummary {
		t.Error("HasSummary does not follow the presence of summary.md")
	}
	if got := all[0].Started.Format("2006-01-02 15:04"); got != "2026-08-25 14:30" {
		t.Errorf("Started = %s, want the time from the folder name", got)
	}
}

// A folder with no transcript is not a meeting anyone can ask about, and a
// half-written session folder must not appear in the picker.
func TestListSkipsFoldersWithoutTranscripts(t *testing.T) {
	root := t.TempDir()
	write(t, root, "2026-08-25 1430 Real", "words", false)
	if err := os.MkdirAll(filepath.Join(root, "2026-08-26 0900 Crashed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	all, err := List(root)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 1 || all[0].Title != "Real" {
		t.Errorf("List = %v, want only the folder holding a transcript", names(all))
	}
}

// Renaming a folder must not hide the meeting: it still holds a transcript.
func TestListKeepsRenamedFolders(t *testing.T) {
	root := t.TempDir()
	dir := write(t, root, "Pricing call", "pricing", false)

	all, err := List(root)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("found %d meetings, want the renamed one", len(all))
	}
	if all[0].Title != "Pricing call" {
		t.Errorf("Title = %q, want the whole folder name", all[0].Title)
	}
	if all[0].Started.IsZero() {
		t.Error("Started is zero; want the folder's own timestamp as a fallback")
	}
	if all[0].Dir != dir {
		t.Errorf("Dir = %q, want %q", all[0].Dir, dir)
	}
}

func TestListReportsAnEmptyLibrary(t *testing.T) {
	if _, err := List(t.TempDir()); !errors.Is(err, ErrNoMeetings) {
		t.Errorf("List err = %v, want ErrNoMeetings", err)
	}
	missing := filepath.Join(t.TempDir(), "never-created")
	if _, err := List(missing); !errors.Is(err, ErrNoMeetings) {
		t.Errorf("List of a missing folder err = %v, want ErrNoMeetings", err)
	}
}

func TestFindByFragmentAndName(t *testing.T) {
	root := t.TempDir()
	write(t, root, "2026-08-20 0900 Standup", "morning", false)
	write(t, root, "2026-08-25 1430 Pricing call", "pricing", false)

	for _, tc := range []struct{ query, want string }{
		{"2026-08-25 1430 Pricing call", "Pricing call"},
		{"pricing", "Pricing call"},
		{"PRICING", "Pricing call"},
		{"08-20", "Standup"},
		{"", "Pricing call"},
		{"latest", "Pricing call"},
	} {
		got, err := Find(root, tc.query)
		if err != nil {
			t.Errorf("Find(%q): %v", tc.query, err)
			continue
		}
		if got.Title != tc.want {
			t.Errorf("Find(%q) = %q, want %q", tc.query, got.Title, tc.want)
		}
	}
}

// A wrong meeting answered confidently is worse than no answer, because the
// reply never says which meeting it came from.
func TestFindRefusesAmbiguousQueries(t *testing.T) {
	root := t.TempDir()
	write(t, root, "2026-08-20 0900 Pricing call", "one", false)
	write(t, root, "2026-08-25 1430 Pricing review", "two", false)

	_, err := Find(root, "pricing")
	if err == nil {
		t.Fatal("Find picked one of two equally good matches")
	}
	for _, want := range []string{"Pricing call", "Pricing review"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it to name %q", err, want)
		}
	}
}

func TestFindReportsNoMatch(t *testing.T) {
	root := t.TempDir()
	write(t, root, "2026-08-20 0900 Standup", "morning", false)

	if _, err := Find(root, "budget"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Find err = %v, want ErrNotFound", err)
	}
}

func TestTranscriptReadsAndRejectsEmpty(t *testing.T) {
	root := t.TempDir()
	write(t, root, "2026-08-25 1430 Good", "You [00:00]\nHello", false)
	write(t, root, "2026-08-24 1430 Blank", "   \n ", false)
	write(t, root, "2026-08-23 1430 Missing", "", false)

	good, err := Find(root, "Good")
	if err != nil {
		t.Fatal(err)
	}
	text, err := good.Transcript()
	if err != nil {
		t.Fatalf("Transcript: %v", err)
	}
	if !strings.Contains(text, "Hello") {
		t.Errorf("transcript = %q, want the file's contents", text)
	}

	blank, err := Find(root, "Blank")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blank.Transcript(); err == nil {
		t.Error("Transcript accepted a blank transcript file")
	}

	// Missing has no transcript file at all, so it is not listed; reading one
	// directly must still explain itself rather than leaking an ENOENT.
	absent := Meeting{Dir: filepath.Join(root, "2026-08-23 1430 Missing")}
	if _, err := absent.Transcript(); err == nil || !strings.Contains(err.Error(), "no transcript") {
		t.Errorf("Transcript err = %v, want a readable explanation", err)
	}
}

func TestLabelReadsAsADate(t *testing.T) {
	m := Meeting{Title: "Pricing call", Started: time.Date(2026, 8, 25, 14, 30, 0, 0, time.Local)}
	if got := m.Label(); got != "25 Aug 2026, 14:30 — Pricing call" {
		t.Errorf("Label = %q", got)
	}
}

// The picker shows what a meeting was about, falling back to its title.
func TestLabelPrefersHeadline(t *testing.T) {
	started := time.Date(2026, 8, 25, 14, 30, 0, 0, time.Local)
	plain := Meeting{Dir: "/r/2026-08-25 1430 Meeting", Title: "Meeting", Started: started}
	if got := plain.Label(); !strings.Contains(got, "Meeting") {
		t.Errorf("Label() = %q, want the title when there is no headline", got)
	}

	plain.Headline = "Pricing agreed for the Q4 launch"
	got := plain.Label()
	if !strings.Contains(got, "Pricing agreed for the Q4 launch") {
		t.Errorf("Label() = %q, want the headline", got)
	}
	if !strings.Contains(got, "14:30") {
		t.Errorf("Label() = %q, want the time kept alongside the headline", got)
	}
}

func TestHeadlineReadsFrontMatter(t *testing.T) {
	cases := map[string]struct{ doc, want string }{
		"quoted":                {"---\nsummary: \"Pricing agreed\"\n---\n\n## Summary\n", "Pricing agreed"},
		"unquoted":              {"---\nsummary: Pricing agreed\n---\n", "Pricing agreed"},
		"other keys":            {"---\nmodel: llama3.1\nsummary: Pricing agreed\n---\n", "Pricing agreed"},
		"none":                  {"## Summary\nIt went well.\n", ""},
		"empty block":           {"---\nmodel: llama3.1\n---\n", ""},
		"rule not front matter": {"Some text\n\n---\n\nsummary: not this\n", ""},
	}
	for name, c := range cases {
		if got := Headline(c.doc); got != c.want {
			t.Errorf("%s: Headline() = %q, want %q", name, got, c.want)
		}
	}
}

// A headline that arrives as several lines, or dressed as a bullet, must not
// break the block it is written into.
func TestFrontMatterSurvivesAMessyHeadline(t *testing.T) {
	block := FrontMatter("- Pricing: \"agreed\" for Q4\n\nand then some more prose")

	if got := Headline(block); got != "Pricing: agreed for Q4" {
		t.Errorf("Headline(FrontMatter(...)) = %q", got)
	}
	if strings.Count(block, "\n---") != 1 {
		t.Errorf("block is not a single front matter section:\n%s", block)
	}
	if FrontMatter("   \n  ") != "" {
		t.Error("a blank headline still produced a block")
	}
}

// The picker reads the headline off disk, which is the only path that matters.
func TestListReadsHeadlineFromSummary(t *testing.T) {
	root := t.TempDir()
	dir := write(t, root, "2026-08-25 1430 Meeting", "words", false)
	if err := os.WriteFile(filepath.Join(dir, SummaryFile),
		[]byte(FrontMatter("Pricing agreed for the Q4 launch")+"## Summary\n"), 0o644); err != nil {
		t.Fatalf("write summary: %v", err)
	}

	all, err := List(root)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !all[0].HasSummary {
		t.Error("HasSummary is false for a meeting with a summary")
	}
	if all[0].Headline != "Pricing agreed for the Q4 launch" {
		t.Errorf("Headline = %q", all[0].Headline)
	}
	if all[0].Describe() != all[0].Headline {
		t.Errorf("Describe() = %q, want the headline", all[0].Describe())
	}
}
