// Package llm asks an OpenAI-compatible chat completions endpoint a question
// about a body of text -- summarising a meeting, or answering something asked
// of one.
//
// It deliberately speaks the plain HTTP API rather than pulling in a vendor
// SDK: the /chat/completions shape is the one thing OpenAI, Ollama,
// llama.cpp, vLLM, LM Studio and the various gateways all agree on, and
// depending on none of them is what lets the user point this at a model
// running on their own machine.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Config describes the endpoint. What to say to it is per-request, in Request:
// one endpoint answers summaries and questions alike, and binding a prompt to
// the client would mean rebuilding it to change the subject.
type Config struct {
	// BaseURL is the API root, with or without a trailing slash.
	BaseURL string
	Model   string
	// APIKey is sent as a bearer token, or omitted entirely when empty --
	// local servers usually want no Authorization header at all.
	APIKey string
	// Timeout bounds the whole request, including reading the response.
	Timeout time.Duration
	// MaxRunes caps Request.Context. Zero means DefaultMaxRunes.
	MaxRunes int
	// HTTPClient overrides the transport, for tests.
	HTTPClient *http.Client
}

// Request is one turn: instructions, the material they apply to, and an
// optional question about that material.
type Request struct {
	// System is the system prompt.
	System string
	// Context is the bulk material, normally a transcript. It is the only
	// part that is shortened when the whole is too long to send.
	Context string
	// Question is asked of Context. It is sent after Context, separated by a
	// horizontal rule, and is never shortened -- a truncated question would
	// be answered confidently and wrongly. Empty means the system prompt
	// alone says what to do, which is how summarising works.
	Question string
}

// questionSeparator divides the context from the question in the user message.
// The system prompt is expected to describe this layout to the model.
const questionSeparator = "\n\n---\n\n"

// DefaultMaxRunes bounds the context sent so a very long meeting fails with a
// shortened answer rather than a context-length error from the server. It is
// roughly 50k tokens of English, which every model worth pointing this at can
// take.
const DefaultMaxRunes = 200_000

// ErrNotConfigured means the endpoint was used without enough settings to
// attempt a request.
var ErrNotConfigured = errors.New("the AI endpoint is not configured")

// Client talks to one endpoint.
type Client struct {
	cfg  Config
	http *http.Client
}

// New validates the configuration and builds a client.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, fmt.Errorf("%w: no endpoint set", ErrNotConfigured)
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("%w: no model set", ErrNotConfigured)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	if cfg.MaxRunes <= 0 {
		cfg.MaxRunes = DefaultMaxRunes
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: cfg.Timeout}
	}
	return &Client{cfg: cfg, http: httpClient}, nil
}

// Endpoint is the URL requests are sent to. It is exported so the settings
// window can show the user exactly where their transcript would go.
func (c *Client) Endpoint() string { return chatURL(c.cfg.BaseURL) }

func chatURL(base string) string {
	return strings.TrimRight(strings.TrimSpace(base), "/") + "/chat/completions"
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Ask sends the request and returns the model's reply.
func (c *Client) Ask(ctx context.Context, req Request) (string, error) {
	user := userMessage(req, c.cfg.MaxRunes)
	if strings.TrimSpace(user) == "" {
		return "", errors.New("there is nothing to ask about")
	}

	// The timeout lives on the context as well as the client so a caller that
	// supplied its own HTTPClient still gets bounded work.
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()

	body, err := json.Marshal(chatRequest{
		Model: c.cfg.Model,
		Messages: []chatMessage{
			{Role: "system", Content: req.System},
			{Role: "user", Content: user},
		},
	})
	if err != nil {
		return "", fmt.Errorf("encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint(), bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(c.cfg.APIKey); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("call %s: %w", c.Endpoint(), err)
	}
	defer resp.Body.Close()

	// Cap the read: a misconfigured endpoint pointed at something that is not
	// an API should not stream gigabytes into memory.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}

	var parsed chatResponse
	// A non-JSON body is normal for the interesting failures -- an HTML error
	// page from a proxy, say -- so parse errors are only reported when the
	// status said the request succeeded.
	jsonErr := json.Unmarshal(raw, &parsed)

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", resp.Status, serverMessage(parsed, raw))
	}
	if jsonErr != nil {
		return "", fmt.Errorf("decode response: %w", jsonErr)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return "", errors.New(parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("the model returned no choices")
	}

	text := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if text == "" {
		return "", errors.New("the model returned an empty reply")
	}
	return text, nil
}

// userMessage lays out the user turn: the shortened context, then the question
// after a rule. Only the context is shortened.
func userMessage(req Request, maxRunes int) string {
	context, question := strings.TrimSpace(req.Context), strings.TrimSpace(req.Question)
	switch {
	case question == "":
		return clamp(context, maxRunes)
	case context == "":
		return question
	default:
		return clamp(context, maxRunes) + questionSeparator + question
	}
}

// serverMessage digs the most useful line out of a failed response.
func serverMessage(parsed chatResponse, raw []byte) string {
	if parsed.Error != nil && parsed.Error.Message != "" {
		return parsed.Error.Message
	}
	snippet := strings.TrimSpace(string(raw))
	if snippet == "" {
		return "the server gave no explanation"
	}
	return clamp(snippet, 300)
}

// clamp shortens text to at most max runes, keeping the beginning and the end.
// The end matters: decisions and action items are what a meeting closes with,
// and trimming only the tail would drop exactly the part worth summarising.
func clamp(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	const notice = "\n\n[… middle of the transcript omitted because it was too long to send …]\n\n"
	head := max * 2 / 3
	tail := max - head
	return string(runes[:head]) + notice + string(runes[len(runes)-tail:])
}
