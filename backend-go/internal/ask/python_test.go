package ask_test

// The prompt, what of the AI's query is believed and the months before, against Python's (testdata/ask.json,
// scripts/python-values.py).

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ask"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

type values struct {
	Categories [][]*string
	Tags       [][]string
	Prompts    []struct {
		Question         string
		Categories, Tags []string
		Lang             i18n.Lang
		Out              string
	}
	Parse []struct {
		Answer string
		Query  *struct {
			Kind          string
			Category, Tag *string
			First, Last   string
			Compare       bool
		}
	}
	Previous []struct {
		First, Last string
		Before      []string
	}
}

func table(t *testing.T) (v values) {
	t.Helper()
	raw, err := os.ReadFile("testdata/ask.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func day(text string) stored.Date {
	d, err := time.Parse("2006-01-02", text)
	if err != nil {
		panic(err)
	}
	return stored.Date{Time: d}
}

func TestPromptAsPython(t *testing.T) {
	for _, c := range table(t).Prompts {
		if got := ask.Prompt(c.Question, c.Categories, c.Tags, day("2026-11-15"), c.Lang); got != c.Out {
			t.Errorf("%s: %q, want %q", c.Lang, got, c.Out)
		}
	}
}

func TestQueriesAsPython(t *testing.T) {
	v := table(t)
	w := apitest.New(t)
	w.Exec("DELETE FROM categories")
	for _, c := range v.Categories {
		w.Exec("INSERT INTO categories (id, name, type, system_key, default_key, is_global) VALUES (?, ?, ?, ?, ?, 1)",
			c[0], c[1], c[2], c[3], c[4])
	}
	for _, tag := range v.Tags {
		w.Exec("INSERT INTO tags (id, name) VALUES (?, ?)", tag[0], tag[1])
	}
	for _, c := range v.Parse {
		var got *ask.Query
		err := db.InTx(t.Context(), w.DB, func(tx *q.Queries) (err error) {
			got, err = ask.Parse(t.Context(), tx, c.Answer, day("2026-11-15"))
			return err
		})
		if err != nil {
			t.Errorf("%q: %v", c.Answer, err)
			continue
		}
		if (got == nil) != (c.Query == nil) {
			t.Errorf("%q: %+v, want %+v", c.Answer, got, c.Query)
			continue
		}
		if got == nil {
			continue
		}
		want := c.Query
		category, tag := "", ""
		if got.Category != nil {
			category = got.Category.ID
		}
		if got.Tag != nil {
			tag = got.Tag.ID
		}
		if got.Kind != want.Kind || category != orEmpty(want.Category) || tag != orEmpty(want.Tag) ||
			got.First != day(want.First) || got.Last != day(want.Last) || got.Compare != want.Compare {
			t.Errorf("%q: %+v, want %+v", c.Answer, got, want)
		}
	}
}

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestPrevious(t *testing.T) {
	cases := table(t).Previous
	for _, c := range cases {
		first, last := ask.Query{First: day(c.First), Last: day(c.Last)}.Previous()
		if got := []string{first.Format("2006-01-02"), last.Format("2006-01-02")}; !slices.Equal(got, c.Before) {
			t.Errorf("%s to %s: %v, want %v", c.First, c.Last, got, c.Before)
		}
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
}
