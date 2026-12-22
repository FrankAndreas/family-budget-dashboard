package api_test

// The whole requests the AI service gets, byte for byte Python's (testdata/ai_requests.json, scripts/python-values.py).

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

type requestsTable struct {
	Categories [][]*string
	Tags       [][]string
	Mail       []struct {
		Raw       []byte
		BankTexts []string `json:"bank_texts"`
		Articles  []string
	}
	Cases []struct {
		Name   string
		Lang   i18n.Lang
		Sent   []string
		Answer json.RawMessage
	}
}

func decoded(t *testing.T, raw []byte) any {
	t.Helper()
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return out
}

func TestTheAiGetsWhatPythonSends(t *testing.T) {
	var table requestsTable
	viewsTable(t, "ai_requests.json", &table)
	answers := map[string]string{
		"read": `{"shop": "Muster", "date": "2026-10-23", "total": 7, "items": [{"name": "Brot", "amount": 3.5, ` +
			`"category": "Lebensmittel", "tags": ["velo"]}]}`,
		"ask": `{"kind": "expense", "category": "groceries", "tag": null, "from": "2026-09", "to": "2026-10", ` +
			`"compare": true}`,
		"suggest":  `{"Coop Stans": "lebensmittel"}`,
		"articles": `{"Brot": {"category": "Lebensmittel", "tags": ["velo"]}}`,
	}
	if len(table.Cases) != 8 {
		t.Fatal(len(table.Cases))
	}
	for _, c := range table.Cases {
		t.Run(c.Name+" "+string(c.Lang), func(t *testing.T) {
			var sent []string
			serve := aiTransport(func(r *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(r.Body)
				sent = append(sent, string(body))
				raw, err := json.Marshal(M{"choices": []M{{"message": M{"content": answers[c.Name]}}}})
				return aiAnswer(200, string(raw)), err
			})
			var service *ai.Service
			w := apitest.New(t, aiOn(30), func(deps *api.Deps) {
				deps.AITransport = serve
				service = api.NewAIService(*deps)
			})
			w.Clock.Set(time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC))
			mum := w.Register("mum", "PARENT").Headers
			w.SetLanguage(mum, string(c.Lang))
			w.Exec("DELETE FROM categories")
			w.Exec("DELETE FROM tags")
			for _, row := range table.Categories {
				w.Exec("INSERT INTO categories (id, name, type, system_key, default_key, is_global) VALUES (?, ?, ?, ?, ?, 1)",
					row[0], row[1], row[2], row[3], row[4])
			}
			for _, tag := range table.Tags {
				w.Exec("INSERT INTO tags (id, name) VALUES (?, ?)", tag[0], tag[1])
			}
			me := auth.FromRow(w.Row("mum"))
			ctx := i18n.With(context.Background(), c.Lang)
			var got any
			switch c.Name {
			case "read":
				got = w.Client(mum).Upload(readPath, "m.eml", table.Mail[0].Raw).Want(200).JSON()["draft"]
			case "ask":
				got = w.Client(mum).Post(askPath, M{"question": "  Wie viel für Äpfel & «Velos»?  "}).Want(200).JSON()
			case "suggest":
				found, status, message, err := service.Suggest(ctx, me, table.Mail[0].BankTexts,
					[]string{"Lohn März", "Zahlung von Zoë"})
				if err != nil {
					t.Fatal(err)
				}
				got = []any{found, status, message}
			case "articles":
				found, status, message, err := service.SuggestArticles(ctx, me, table.Mail[0].Articles)
				if err != nil {
					t.Fatal(err)
				}
				got = []any{found, status, message}
			}
			if !slices.Equal(sent, c.Sent) {
				t.Errorf("sent\n%q\nwant\n%q", sent, c.Sent)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decoded(t, raw), decoded(t, c.Answer)) {
				t.Errorf("answered %s, want %s", raw, c.Answer)
			}
		})
	}
}
