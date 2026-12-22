package ai_test

// The prompts, the request bodies and what is taken from an answer, against Python's (testdata/ai.json,
// scripts/python-values.py).

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ask"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

type values struct {
	Prompts []struct {
		Lang             i18n.Lang
		Categories, Tags []string
		Out              string
	}
	TextPrompts []struct {
		Lang            i18n.Lang
		Expense, Income []string
		TextsOut        []string `json:"texts_out"`
		TextsIn         []string `json:"texts_in"`
		Out             string
	} `json:"text_prompts"`
	ArticlePrompts []struct {
		Lang                    i18n.Lang
		Categories, Tags, Names []string
		Out                     string
	} `json:"article_prompts"`
	Parse []struct {
		Answer  string
		Draft   *string
		Refused bool
	}
	Amounts []struct {
		Value  string
		Amount *float64
	}
	ParseTexts []struct {
		Answer  string
		Found   map[string]string
		Refused bool
	} `json:"parse_texts"`
	ParseArticles []struct {
		Answer string
		Names  []string
		Found  map[string]struct {
			CategoryID string   `json:"category_id"`
			TagIDs     []string `json:"tag_ids"`
		}
		Refused bool
	} `json:"parse_articles"`
	People []struct {
		Text  string
		Found bool
	}
	Requests []struct {
		Content []struct {
			Type, Text string
			ImageURL   struct{ URL string } `json:"image_url"`
		}
		Schema bool
		Sent   []string
	}
}

func table(t *testing.T) (v values) {
	t.Helper()
	raw, err := os.ReadFile("testdata/ai.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPromptsAsPython(t *testing.T) {
	v := table(t)
	for _, c := range v.Prompts {
		if got := ai.Prompt(c.Categories, c.Tags, c.Lang); got != c.Out {
			t.Errorf("%s: %q, want %q", c.Lang, got, c.Out)
		}
	}
	for _, c := range v.TextPrompts {
		if got := ai.TextPrompt(c.Expense, c.Income, c.TextsOut, c.TextsIn, c.Lang); got != c.Out {
			t.Errorf("%s: %q, want %q", c.Lang, got, c.Out)
		}
	}
	for _, c := range v.ArticlePrompts {
		if got := ai.ArticlePrompt(c.Categories, c.Tags, c.Names, c.Lang); got != c.Out {
			t.Errorf("%s: %q, want %q", c.Lang, got, c.Out)
		}
	}
}

var categories = map[string]string{"groceries": "c-food", "lebensmittel": "c-food", "clothing": "c-clothes", "äpfel": "c-own"}
var tags = map[string]string{"velo": "t-velo", "äpfel": "t-apple"}

func TestDraftsAsPython(t *testing.T) {
	for _, c := range table(t).Parse {
		d, err := ai.Parse(c.Answer, categories, tags, "c-unsorted")
		if c.Refused {
			if err == nil {
				t.Errorf("%q: taken, Python refuses it", c.Answer)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", c.Answer, err)
			continue
		}
		raw, _ := json.Marshal(d)
		var got, want any
		if json.Unmarshal(raw, &got) != nil || json.Unmarshal([]byte(*c.Draft), &want) != nil ||
			!reflect.DeepEqual(got, want) {
			t.Errorf("%q: %s, want %s", c.Answer, raw, *c.Draft)
		}
	}
}

func TestAmountsAsPython(t *testing.T) {
	for _, c := range table(t).Amounts {
		var value any
		decoder := json.NewDecoder(strings.NewReader(c.Value))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		if got := ai.Amount(value); !reflect.DeepEqual(got, c.Amount) {
			t.Errorf("%s: %v, want %v", c.Value, deref(got), deref(c.Amount))
		}
	}
}

func deref(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}

func TestTextAndArticleAnswersAsPython(t *testing.T) {
	v := table(t)
	allowedOut := map[string]string{"groceries": "Lebensmittel", "lebensmittel": "Lebensmittel"}
	allowedIn := map[string]string{"salary": "Lohn", "lohn": "Lohn"}
	for _, c := range v.ParseTexts {
		got, err := ai.ParseTexts(c.Answer, allowedOut, allowedIn,
			[]string{"Coop", "Kiosk", "A", "B", "C"}, []string{"Arbeit", "Coop"})
		if c.Refused != (err != nil) || !c.Refused && !reflect.DeepEqual(got, c.Found) {
			t.Errorf("%q: %v %v, want %v", c.Answer, got, err, c.Found)
		}
	}
	for _, c := range v.ParseArticles {
		got, err := ai.ParseArticles(c.Answer, categories, tags, c.Names)
		if c.Refused != (err != nil) || len(got) != len(c.Found) {
			t.Errorf("%q: %v %v, want %v", c.Answer, got, err, c.Found)
			continue
		}
		for name, want := range c.Found {
			if got[name].CategoryID != want.CategoryID || strings.Join(got[name].TagIDs, " ") != strings.Join(want.TagIDs, " ") {
				t.Errorf("%q %s: %v, want %v", c.Answer, name, got[name], want)
			}
		}
	}
}

func TestMoneyBetweenPeopleAsPython(t *testing.T) {
	for _, c := range table(t).People {
		if got := ai.PersonToPerson(c.Text); got != c.Found {
			t.Errorf("%q: %v, want %v", c.Text, got, c.Found)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestRequestsAsPython(t *testing.T) {
	for _, c := range table(t).Requests {
		var sent []string
		client := &ai.Infomaniak{
			Settings: ai.Settings{Token: "tok", ProductID: "pid", Model: "google/gemma-4-31B-it", ReadsPerHour: 30},
			Transport: transport(func(r *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(r.Body)
				sent = append(sent, string(body))
				if r.URL.String() != "https://api.infomaniak.com/2/ai/pid/openai/v1/chat/completions" ||
					r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Content-Type") != "application/json" {
					t.Error(r.URL, r.Header)
				}
				if strings.Contains(string(body), "response_format") {
					return answer(400, "{}"), nil
				}
				return answer(200, `{"choices": [{"message": {"content": "{}"}}]}`), nil
			}),
		}
		var parts []ai.Part
		for _, part := range c.Content {
			parts = append(parts, ai.Part{Text: part.Text, ImageURL: part.ImageURL.URL})
		}
		var schema *ai.Schema
		if c.Schema {
			schema = &ask.Schema
		}
		if got, err := client.Complete(t.Context(), parts, schema); got != "{}" || err != nil {
			t.Error(got, err)
		}
		if !reflect.DeepEqual(sent, c.Sent) {
			t.Errorf("sent\n%q\nwant\n%q", sent, c.Sent)
		}
	}
}
