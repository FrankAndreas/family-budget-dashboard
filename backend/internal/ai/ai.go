// Package ai is receipt_ai.py: reading a receipt and sorting bank texts and articles with the Infomaniak AI service
// (issue #56). The AI is sent the family's category and tag names with the receipt or the texts, and nothing else of the
// family's. Its answer is untrusted: it becomes a draft or suggestions that a person checks; nothing is booked here.
//
// The token and the product ID come from the environment and never appear in a response or a log line: errors name
// only the API path.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const (
	// Timeout is how long the service may take (TIMEOUT_SECONDS).
	Timeout = 60 * time.Second
	// Endpoint is the service's path, the only thing a log line says about it.
	Endpoint = "/chat/completions"

	// TextMarker is where the bank texts start in the prompt (the fake finds them by it), ArticleMarker where the
	// receipt articles start, QuestionMarker where a question about spending starts (package ask).
	TextMarker     = "TEXTS:"
	ArticleMarker  = "ARTICLES:"
	QuestionMarker = "QUESTION:"

	maxItems = 100
	maxName  = 120
	// Distinct bank texts per upload; more are left to the fallback
	maxTexts = 200
)

// Part is one part of what is asked: a text, or a picture (ImageURL is a data: URL).
type Part struct {
	Text     string
	ImageURL string
}

// MarshalJSON writes the part as the service takes it, keys in Python's order.
func (p Part) MarshalJSON() ([]byte, error) {
	if p.ImageURL != "" {
		return json.Marshal(struct {
			Type     string            `json:"type"`
			ImageURL map[string]string `json:"image_url"`
		}{"image_url", map[string]string{"url": p.ImageURL}})
	}
	return json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{"text", p.Text})
}

// Schema is a JSON schema the answer is to have, sent with its keys in this order.
type Schema = json.RawMessage

// Client asks the service one question (AiClient.complete). schema may be nil. Its failure is ErrUnavailable.
type Client interface {
	Complete(ctx context.Context, parts []Part, schema *Schema) (string, error)
}

// ErrUnavailable is AiUnavailable: the service didn't answer usefully.
var ErrUnavailable = errors.New("ai: " + Endpoint + " unavailable")

// Settings are the AI's (receipt_ai.Settings): from the environment.
type Settings struct {
	Token        string
	ProductID    string
	Model        string
	ReadsPerHour int
}

// Enabled says whether the AI is switched on.
func (s Settings) Enabled() bool { return s.Token != "" && s.ProductID != "" && s.ReadsPerHour > 0 }
