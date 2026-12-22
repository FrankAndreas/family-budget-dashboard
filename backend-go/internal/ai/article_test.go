package ai_test

// tests/test_article_ai.py: the AI suggests a category and tags for receipt articles no rule knows: only names are sent.

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
)

const articleAnswer = `{
	"Zahnpasta": {"category": "Healthcare", "tags": ["Kinder", "Unbekannt"]},
	"Brot": {"category": "Salary", "tags": []},
	"Seife": {"category": "Gibt es nicht", "tags": []},
	"Erfunden": {"category": "Groceries", "tags": []}
}`

func sentArticles(t *testing.T, question string) []string {
	t.Helper()
	_, list, marked := strings.Cut(question, ai.ArticleMarker)
	var sent []string
	if err := json.Unmarshal([]byte(list), &sent); err != nil || !marked {
		t.Fatalf("%v in %q", err, question)
	}
	return sent
}

func TestNamesAndCategoriesOnlyAreSent(t *testing.T) {
	ctx, s, fake, me, w := suggesting(t, 30)
	kinder := w.Client(w.AdminHeaders()).Post("/api/v1/tags", map[string]any{"name": "Kinder"}).Want(200).JSON()["id"]
	fake.answer = articleAnswer
	found, status, _, err := s.SuggestArticles(ctx, me, []string{"Zahnpasta", "Brot", "Seife"})
	if err != nil || status != "ok" {
		t.Fatalf("%s %v", status, err)
	}
	// Unknown or wrong-kind categories, unknown tags and names that weren't asked are dropped
	want := map[string]ai.Article{"Zahnpasta": {CategoryID: w.CategoryID("Healthcare"), TagIDs: []string{kinder.(string)}}}
	if !reflect.DeepEqual(found, want) {
		t.Errorf("%v", found)
	}
	if len(fake.asked) != 1 {
		t.Fatalf("%d calls", len(fake.asked))
	}
	question := fake.asked[0]
	if got := sentArticles(t, question); !reflect.DeepEqual(got, []string{"Zahnpasta", "Brot", "Seife"}) {
		t.Errorf("%v", got)
	}
	if !strings.Contains(question, "Healthcare") || !strings.Contains(question, "Kinder") ||
		strings.Contains(question, "Salary") {
		t.Errorf("%q", question)
	}
}

func TestOffAndFailed(t *testing.T) {
	ctx, s, fake, me, _ := suggesting(t, 30)
	fake.err = ai.ErrUnavailable
	found, status, message, err := s.SuggestArticles(ctx, me, []string{"Zahnpasta"})
	if err != nil || len(found) != 0 || status != "failed" || message == nil || *message == "" {
		t.Errorf("%v %s %v %v", found, status, message, err)
	}
	s.Settings.Token = ""
	found, status, _, err = s.SuggestArticles(ctx, me, []string{"Zahnpasta"})
	if err != nil || len(found) != 0 || status != "off" {
		t.Errorf("%v %s %v", found, status, err)
	}
}

func TestCountsOneRead(t *testing.T) {
	ctx, s, fake, me, _ := suggesting(t, 1)
	fake.answer = articleAnswer
	if _, status, _, err := s.SuggestArticles(ctx, me, []string{"Zahnpasta", "Brot"}); err != nil || status != "ok" {
		t.Fatalf("%s %v", status, err)
	}
	found, status, message, err := s.SuggestArticles(ctx, me, []string{"Zahnpasta"})
	if err != nil || len(found) != 0 || status != "limit" || message == nil || *message == "" || len(fake.asked) != 1 {
		t.Errorf("%v %s %v %v, %d calls", found, status, message, err, len(fake.asked))
	}
}

// Python patches MAX_TEXTS to 2; here it is the constant 200.
func TestArticleCapped(t *testing.T) {
	ctx, s, fake, me, _ := suggesting(t, 30)
	_, status, message, err := s.SuggestArticles(ctx, me, articles(201))
	if err != nil || status != "capped" || message == nil || *message == "" {
		t.Fatalf("%s %v %v", status, message, err)
	}
	if got := sentArticles(t, fake.asked[0]); !reflect.DeepEqual(got, articles(200)) {
		t.Errorf("%d sent", len(got))
	}
}

func TestFakeClientForBrowserTests(t *testing.T) {
	question := ai.ArticlePrompt([]string{"Healthcare", "Groceries"}, nil, []string{"Zahnpasta Kids", "Brot"}, "en")
	answer, err := ai.Fake{}.Complete(t.Context(), []ai.Part{{Text: question}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(answer), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"Zahnpasta Kids": map[string]any{"category": "Healthcare", "tags": []any{}},
		"Brot":           map[string]any{"category": "Groceries", "tags": []any{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}
