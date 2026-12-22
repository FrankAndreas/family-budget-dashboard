package i18n

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// tests/test_language.py (the rest of it needs routes)
func TestUnsupportedDefaultFallsBackToGerman(t *testing.T) {
	defer SetDefault("")
	SetDefault("fr")
	if got := Of(context.Background()); got != DE {
		t.Errorf("fr: %s", got)
	}
	SetDefault("")
	if got := Of(context.Background()); got != DE {
		t.Errorf("unset: %s", got)
	}
}

func TestAcceptLanguageParsing(t *testing.T) {
	for header, want := range map[string]Lang{
		"de-CH,de;q=0.9,en;q=0.8":   DE,
		"en-US,en;q=0.9":            EN,
		"fr-CH, en;q=0.5, de;q=0.7": DE,
		"fr":                        "",
		"":                          "",
		"de;q=garbage, en":          EN,
	} {
		got, ok := FromHeader(header)
		if got != want || ok != (want != "") {
			t.Errorf("FromHeader(%q) = %q, %v; want %q", header, got, ok, want)
		}
	}
}

func TestTheContextsLanguageBeatsTheDefault(t *testing.T) {
	defer SetDefault("")
	SetDefault("en")
	if Of(context.Background()) != EN || Of(With(context.Background(), DE)) != DE {
		t.Error("the context's language, else the default")
	}
	// i18n.set_current(None): the default again
	if Of(With(With(context.Background(), DE), "")) != EN {
		t.Error("an empty language is the default")
	}
}

func load(t *testing.T, file string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

func TestHeadersAsPython(t *testing.T) {
	var table struct {
		Headers []struct {
			Header *string
			Lang   Lang
		}
	}
	load(t, "languages.json", &table)
	for _, c := range table.Headers {
		header := ""
		if c.Header != nil {
			header = *c.Header
		}
		if got, _ := FromHeader(header); got != c.Lang {
			t.Errorf("FromHeader(%q) = %q, want %q", header, got, c.Lang)
		}
	}
}

func TestCategoryNamesAsPython(t *testing.T) {
	var table struct {
		Categories []struct {
			Name       string
			SystemKey  string `json:"system_key"`
			DefaultKey string `json:"default_key"`
			DE, EN     string
			All        []string
		}
	}
	load(t, "names.json", &table)
	if len(table.Categories) < 20 {
		t.Fatalf("%d categories", len(table.Categories))
	}
	for _, c := range table.Categories {
		category := Category{Name: c.Name, SystemKey: c.SystemKey, DefaultKey: c.DefaultKey}
		if de, en := CategoryName(DE, category), CategoryName(EN, category); de != c.DE || en != c.EN {
			t.Errorf("%+v: %q %q, want %q %q", category, de, en, c.DE, c.EN)
		}
		all := AllNames(category)
		slices.Sort(all)
		if !slices.Equal(all, c.All) {
			t.Errorf("AllNames(%+v) = %q, want %q", category, all, c.All)
		}
	}
}
