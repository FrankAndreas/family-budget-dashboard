package ai

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// Fake answers with a fixed receipt, for the browser tests (RECEIPT_AI_FAKE=1); never used in production. Bank texts:
// money out is Groceries, money in Salary. A question (package ask): this month's groceries.
type Fake struct {
	// Now is the clock the question's month is taken from (nil: the real one).
	Now func() time.Time
}

const fakeReceipt = `{"shop": "Migros", "date": "2026-10-20", "total": 83.4, "items": [` +
	`{"name": "Brot", "amount": 3.5, "category": "Groceries", "tags": []}, ` +
	`{"name": "Velo-Hose", "amount": 79.9, "category": "Clothing", "tags": []}]}`

// Complete answers without asking anybody.
func (f Fake) Complete(_ context.Context, parts []Part, _ *Schema) (string, error) {
	question := ""
	if len(parts) > 0 {
		question = parts[0].Text
	}
	after := func(marker string, into any) error {
		_, rest, _ := strings.Cut(question, marker)
		return json.Unmarshal([]byte(rest), into)
	}
	switch {
	case strings.Contains(question, QuestionMarker):
		now := time.Now
		if f.Now != nil {
			now = f.Now
		}
		month := swisstime.Today(now()).Format("2006-01")
		return stored.Dumps(struct {
			Kind     string  `json:"kind"`
			Category string  `json:"category"`
			Tag      *string `json:"tag"`
			From     string  `json:"from"`
			To       string  `json:"to"`
			Compare  bool    `json:"compare"`
		}{"expense", "Groceries", nil, month, month, false})
	case strings.Contains(question, ArticleMarker):
		var names []string
		if err := after(ArticleMarker, &names); err != nil {
			return "", ErrUnavailable
		}
		type article struct {
			Category string   `json:"category"`
			Tags     []string `json:"tags"`
		}
		answer := map[string]article{}
		for _, name := range names {
			category := "Groceries"
			if strings.Contains(pytext.Casefold(name), "zahn") {
				category = "Healthcare"
			}
			answer[name] = article{category, []string{}}
		}
		raw, err := json.Marshal(answer)
		return string(raw), err
	case strings.Contains(question, TextMarker):
		var texts struct{ Out, In []string }
		if err := after(TextMarker, &texts); err != nil {
			return "", ErrUnavailable
		}
		answer := map[string]string{}
		for _, text := range texts.Out {
			answer[text] = "Groceries"
		}
		for _, text := range texts.In {
			answer[text] = "Salary"
		}
		raw, err := json.Marshal(answer)
		return string(raw), err
	}
	return fakeReceipt, nil
}
