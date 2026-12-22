package api

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

func table(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

func TestNamesAsPython(t *testing.T) {
	var names struct {
		Stripped []rune
		Names    []struct {
			In  string
			Out *string
		}
	}
	table(t, "names.json", &names)
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		if stripped := strip(string(r)+"a"+string(r)) == "a"; stripped != slices.Contains(names.Stripped, r) {
			t.Errorf("U+%04X: stripped %v", r, stripped)
		}
	}
	for _, c := range names.Names {
		got := categoryName(c.In)
		valid := len(got.Resolve(nil, nil)) == 0
		if valid != (c.Out != nil) || valid && string(got) != *c.Out {
			t.Errorf("%q: %q %v", c.In, got, valid)
		}
	}
	if strip(strings.Repeat(" ", 3)) != "" {
		t.Error("spaces left")
	}
}

func TestUsedByAsPython(t *testing.T) {
	var cases struct {
		Cases []struct {
			Lang   i18n.Lang
			Counts CategoryUsage
			Text   string
		}
	}
	table(t, "used_by.json", &cases)
	if len(cases.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases.Cases {
		if got := describe(c.Lang, c.Counts); got != c.Text {
			t.Errorf("%s %+v: %q, want %q", c.Lang, c.Counts, got, c.Text)
		}
	}
}
