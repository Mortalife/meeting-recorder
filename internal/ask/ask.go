// Package ask answers a question about a recorded meeting.
//
// It is deliberately independent of internal/app: answering needs the settings
// file, a transcript and an HTTP request, and none of the audio engine, the
// ONNX runtime or the speech models. That is what lets the question window
// open instantly in its own process while the tray keeps recording.
package ask

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"meeting-recorder/internal/llm"
	"meeting-recorder/internal/meetings"
	"meeting-recorder/internal/settings"
)

// QuestionsFile logs every question asked of a meeting, inside that meeting's
// own folder. Answers are worth keeping for the same reason the summary is:
// the folder is the record of the meeting, and an answer read once and thrown
// away is one someone else has to pay for again.
const QuestionsFile = "questions.md"

// History reads what has already been asked of a meeting, as the Markdown it
// was logged in. A meeting with no questions yet is not an error: it is the
// normal state of a meeting nobody has asked about, and returns "".
func History(m meetings.Meeting) (string, error) {
	data, err := os.ReadFile(m.Path(QuestionsFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("read %s: %w", QuestionsFile, err)
	}
	return strings.TrimSpace(string(data)), nil
}

// Answer asks the configured endpoint a question about one meeting, appends
// the exchange to that meeting's questions.md, and returns the reply.
//
// It blocks, and against a local model can legitimately take a minute.
func Answer(ctx context.Context, cfg settings.Settings, m meetings.Meeting, question string) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", errors.New("there is no question to ask")
	}

	endpoint := cfg.LLM.Resolved()
	client, err := llm.New(llm.Config{
		BaseURL: endpoint.BaseURL,
		Model:   endpoint.Model,
		APIKey:  endpoint.APIKey,
		Timeout: cfg.LLM.Timeout(),
	})
	if err != nil {
		return "", err
	}

	transcript, err := m.Transcript()
	if err != nil {
		return "", err
	}

	answer, err := client.Ask(ctx, llm.Request{
		System:   cfg.Ask.ResolvedPrompt(),
		Context:  transcript,
		Question: question,
	})
	if err != nil {
		return "", err
	}

	// The answer is returned even when the log cannot be written: the caller
	// asked a question, not for a file, and losing the reply over a read-only
	// folder would be the worse failure.
	if err := record(m, endpoint, question, answer); err != nil {
		return answer, err
	}
	return answer, nil
}

// record appends one exchange to the meeting's questions log.
func record(m meetings.Meeting, endpoint settings.LLM, question, answer string) error {
	path := m.Path(QuestionsFile)
	_, statErr := os.Stat(path)
	fresh := statErr != nil

	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", QuestionsFile, err)
	}
	defer f.Close()

	var b strings.Builder
	if fresh {
		fmt.Fprintf(&b, "# Questions about %s\n\n", m.Title)
	}
	// The model and endpoint are recorded per answer, not once per file: the
	// user can change either between questions, and six months later it
	// matters which one produced a given answer.
	fmt.Fprintf(&b, "## %s\n\n_Asked %s._\n\n%s\n\n_Answered by `%s` via %s._\n\n",
		question, time.Now().Format("2 Jan 2006, 15:04"), answer, endpoint.Model, endpoint.BaseURL)

	if _, err := f.WriteString(b.String()); err != nil {
		return fmt.Errorf("write %s: %w", QuestionsFile, err)
	}
	return nil
}

// Exchange is one logged question and the answer it received, as the Markdown
// the pair was recorded in.
type Exchange struct {
	// Question is the heading text, which is what names the exchange on
	// screen.
	Question string
	// Markdown is the whole section, heading included, so an exchange copied
	// out of the window still says what was asked and what answered it.
	Markdown string
}

// Exchanges splits a questions log into the exchanges it records, in the order
// they were asked. Anything before the first question -- the file's title --
// belongs to no exchange and is dropped.
//
// The split is by heading because record writes one "## question" section per
// exchange, and that heading is the only structure the log is guaranteed to
// have: an answer may contain anything a model chose to write, blank lines and
// its own headings included.
func Exchanges(history string) []Exchange {
	var found []Exchange
	var current *strings.Builder

	flush := func() {
		if current == nil {
			return
		}
		section := strings.TrimSpace(current.String())
		found = append(found, Exchange{
			Question: strings.TrimSpace(strings.TrimPrefix(strings.SplitN(section, "\n", 2)[0], "## ")),
			Markdown: section,
		})
	}

	for _, line := range strings.Split(history, "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			current = &strings.Builder{}
		}
		if current == nil {
			continue
		}
		current.WriteString(line)
		current.WriteString("\n")
	}
	flush()
	return found
}
