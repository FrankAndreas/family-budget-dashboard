package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

// maxAnswer is how much of an answer is read.
const maxAnswer = 8 << 20

// Infomaniak is Infomaniak's OpenAI-compatible chat API. A schema is asked for with response_format json_schema; once
// the service refuses that, it is left out from then on (the answer is checked by the caller either way). Keep one for
// as long as the app runs.
type Infomaniak struct {
	Settings Settings
	// Transport carries the requests (nil: the default); a test gives its own.
	Transport http.RoundTripper

	noSchema atomic.Bool
}

type message struct {
	Role    string `json:"role"`
	Content []Part `json:"content"`
}

type responseFormat struct {
	Type       string `json:"type"`
	JSONSchema struct {
		Name   string `json:"name"`
		Schema Schema `json:"schema"`
		Strict bool   `json:"strict"`
	} `json:"json_schema"`
}

type request struct {
	Model          string          `json:"model"`
	Temperature    int             `json:"temperature"`
	Messages       []message       `json:"messages"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

// status is an answer that is none: its status alone, never its text.
type status int

func (s status) Error() string { return fmt.Sprintf("HTTP %d", int(s)) }

// Complete sends the question and returns the answer's text.
func (c *Infomaniak) Complete(ctx context.Context, parts []Part, schema *Schema) (string, error) {
	body := request{Model: c.Settings.Model, Messages: []message{{Role: "user", Content: parts}}}
	if schema != nil && !c.noSchema.Load() {
		format := &responseFormat{Type: "json_schema"}
		format.JSONSchema.Name, format.JSONSchema.Schema, format.JSONSchema.Strict = "answer", *schema, true
		body.ResponseFormat = format
	}
	answer, err := c.post(ctx, body)
	var refused status
	if errors.As(err, &refused) && (refused == 400 || refused == 422) && body.ResponseFormat != nil {
		slog.Warn("AI service " + Endpoint + " refused response_format")
		c.noSchema.Store(true)
		body.ResponseFormat = nil
		answer, err = c.post(ctx, body)
	}
	if errors.As(err, &refused) {
		// Neither the URL (product ID) nor the error body goes into the log
		slog.Warn(fmt.Sprintf("AI service %s answered HTTP %d", Endpoint, int(refused)))
	}
	if err != nil {
		return "", ErrUnavailable
	}
	return answer, nil
}

// post sends one request. A refusal comes back as its status; every other failure is logged here, by its kind alone.
func (c *Infomaniak) post(ctx context.Context, body request) (string, error) {
	// The request's bytes are Python's: json.dumps
	text, err := stored.Dumps(body)
	if err != nil {
		slog.Warn("AI service " + Endpoint + " not reachable: request")
		return "", ErrUnavailable
	}
	url := "https://api.infomaniak.com/2/ai/" + c.Settings.ProductID + "/openai/v1" + Endpoint
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(text))
	if err != nil {
		slog.Warn("AI service " + Endpoint + " not reachable: address")
		return "", ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+c.Settings.Token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{
		Transport: c.Transport, Timeout: Timeout,
		// A redirect would carry the token to wherever it points
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(req)
	if err != nil {
		unreachable(err)
		return "", ErrUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		return "", status(response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer+1))
	if err != nil {
		unreachable(err)
		return "", ErrUnavailable
	}
	if content, ok := contentOf(raw); ok && len(raw) <= maxAnswer {
		return content, nil
	}
	slog.Warn("AI service " + Endpoint + " sent an unexpected answer")
	return "", ErrUnavailable
}

// unreachable logs the kind of a failure: its text has the address in it.
func unreachable(err error) {
	kind := "OSError"
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout() {
		kind = "TimeoutError"
	}
	slog.Warn("AI service " + Endpoint + " not reachable: " + kind)
}

// contentOf is str(answer["choices"][0]["message"]["content"]).
func contentOf(raw []byte) (string, bool) {
	var answer struct {
		Choices []struct {
			Message map[string]any `json:"message"`
		} `json:"choices"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&answer) != nil || len(answer.Choices) == 0 {
		return "", false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return "", false
	}
	content, ok := answer.Choices[0].Message["content"]
	return pyStr(content), ok
}
