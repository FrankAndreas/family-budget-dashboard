package ai_test

// Suggest and SuggestArticles: what test_bank_ai.py and test_article_suggestions_ai.py ask of receipt_ai.suggest and
// suggest_articles (the article route comes with task 12). The bank import's own cases are in package api.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

type answers struct {
	mu     sync.Mutex
	answer string
	err    error
	asked  []string
}

func (a *answers) Complete(_ context.Context, parts []ai.Part, _ *ai.Schema) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, parts[0].Text)
	return a.answer, a.err
}

func suggesting(t *testing.T, reads int) (context.Context, *ai.Service, *answers, *auth.User, *apitest.World) {
	t.Helper()
	w := apitest.New(t)
	id := w.UserID(w.Register("mum", "PARENT").Headers, "mum")
	row, err := q.New(w.DB).UserByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	fake := &answers{answer: "{}"}
	service := &ai.Service{
		DB: w.DB, Client: fake, Now: time.Now,
		Settings: ai.Settings{Token: "invented", ProductID: "0", ReadsPerHour: reads},
	}
	return i18n.With(context.Background(), i18n.EN), service, fake, auth.FromRow(row), w
}

func articles(n int) []string {
	out := []string{}
	for i := range n {
		out = append(out, fmt.Sprintf("Artikel %03d", i))
	}
	return out
}

func TestSuggestArticlesGivesIDs(t *testing.T) {
	ctx, s, fake, me, w := suggesting(t, 5)
	velo := w.Client(w.AdminHeaders()).Post("/api/v1/tags", map[string]any{"name": "Velo"}).Want(200).JSON()["id"]
	answer, err := json.Marshal(map[string]any{
		"Brot":     map[string]any{"category": "groceries", "tags": []string{"VELO", "none", "Velo"}},
		"Unknown":  map[string]any{"category": "Groceries"},
		"Lohn":     map[string]any{"category": "Salary"},
		"Sperrgut": map[string]any{"category": "Unsorted"},
	})
	if err != nil {
		t.Fatal(err)
	}
	fake.answer = string(answer)
	found, status, message, err := s.SuggestArticles(ctx, me, []string{"Brot", "Lohn", "Sperrgut"})
	if err != nil || status != ai.StatusOK || message != nil || len(found) != 1 {
		t.Fatalf("%v %s %v %v", found, status, message, err)
	}
	got := found["Brot"]
	if got.CategoryID != w.CategoryID("Groceries") || len(got.TagIDs) != 1 || got.TagIDs[0] != velo {
		t.Errorf("%v", got)
	}
}

func TestSuggestArticlesCapsAt200(t *testing.T) {
	ctx, s, fake, me, _ := suggesting(t, 5)
	_, status, message, err := s.SuggestArticles(ctx, me, articles(201))
	if err != nil || status != ai.StatusCapped || message == nil || !strings.Contains(*message, "200") {
		t.Fatalf("%s %v %v", status, message, err)
	}
	_, list, _ := strings.Cut(fake.asked[0], ai.ArticleMarker)
	var sent []string
	if err := json.Unmarshal([]byte(list), &sent); err != nil || len(sent) != 200 {
		t.Errorf("%d sent, %v", len(sent), err)
	}
	_, status, message, err = s.SuggestArticles(ctx, me, articles(200))
	if err != nil || status != ai.StatusOK || message != nil {
		t.Errorf("%s %v %v", status, message, err)
	}
}

func TestSuggestArticlesLimitFailedAndOff(t *testing.T) {
	ctx, s, fake, me, _ := suggesting(t, 1)
	fake.err = ai.ErrUnavailable
	found, status, message, err := s.SuggestArticles(ctx, me, articles(2))
	if err != nil || status != ai.StatusFailed || message == nil || len(found) != 0 {
		t.Errorf("%v %s %v %v", found, status, message, err)
	}
	// The read is spent: no second call within the minute
	_, status, message, err = s.SuggestArticles(ctx, me, articles(2))
	if err != nil || status != ai.StatusLimit || message == nil || len(fake.asked) != 1 {
		t.Errorf("%s %v %v, %d calls", status, message, err, len(fake.asked))
	}
	// Nothing to ask costs no read and no call
	_, status, _, err = s.SuggestArticles(ctx, me, nil)
	if err != nil || status != ai.StatusOK || len(fake.asked) != 1 {
		t.Errorf("%s %v", status, err)
	}
	s.Settings.Token = ""
	if _, status, _, err = s.SuggestArticles(ctx, me, articles(2)); err != nil || status != ai.StatusOff {
		t.Errorf("%s %v", status, err)
	}
}

func TestSuggestCapsAt200TextsAndSaysFailed(t *testing.T) {
	ctx, s, fake, me, _ := suggesting(t, 5)
	_, status, message, err := s.Suggest(ctx, me, articles(150), articles(150))
	if err != nil || status != ai.StatusCapped || message == nil {
		t.Fatalf("%s %v %v", status, message, err)
	}
	_, asked, _ := strings.Cut(fake.asked[0], ai.TextMarker)
	var texts struct{ Out, In []string }
	if err := json.Unmarshal([]byte(asked), &texts); err != nil || len(texts.Out) != 150 || len(texts.In) != 50 {
		t.Errorf("%d out, %d in, %v", len(texts.Out), len(texts.In), err)
	}
	fake.answer = "no idea"
	found, status, _, err := s.Suggest(ctx, me, []string{"Kiosk"}, nil)
	if err != nil || status != ai.StatusFailed || len(found) != 0 {
		t.Errorf("%v %s %v", found, status, err)
	}
}
