package api_test

// tests/test_rule_presets.py: suggested import rules for Swiss shops, and the categories Sport and Communication.
// test_new_database_gets_presets is in package seed, test_new_categories_in_both_languages in categories_test.go
// (task 4).

import (
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

const presetsPath = importRulesPath + "/presets"

// olderFamily is one from before Sport and Communication were default categories.
func olderFamily(w *apitest.World) {
	w.Exec("DELETE FROM categories WHERE default_key IN ('SPORT', 'COMMUNICATION')")
}

func ruleCategories(w *apitest.World, headers apitest.Headers) map[string]any {
	w.T.Helper()
	out := map[string]any{}
	for _, r := range ruleList(w, headers) {
		out[r["text"].(string)] = r["category"]
	}
	return out
}

func TestPresetsButton(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	olderFamily(w)
	got := w.Client(mum).Post(presetsPath, nil).Want(200).JSON()
	wantValues(t, got, M{"rules": float64(len(seed.Presets)), "categories": 2.0})
	texts := ruleCategories(w, mum)
	wantValues(t, texts, M{"DOSENBACH SPORT": "Sport", "SWISSCOM": "Communication", "GARAGE WINDLING": "Transportation"})
	wantValues(t, w.Client(mum).Post(presetsPath, nil).Want(200).JSON(), M{"rules": 0.0, "categories": 0.0})
}

// A category made again is named in DEFAULT_LANGUAGE, not in the language of who presses the button (rule_presets.add).
func TestPresetsNameCategoriesInTheDefaultLanguage(t *testing.T) {
	w := apitest.New(t)
	mum := german(w, "mum")
	olderFamily(w)
	w.Client(mum).Post(presetsPath, nil).Want(200)
	var n int
	err := w.DB.QueryRow("SELECT count(*) FROM categories WHERE name IN ('Sport', 'Communication')").Scan(&n)
	if err != nil || n != 2 {
		t.Errorf("%d, %v", n, err)
	}
}

func TestPresetsForANewFamily(t *testing.T) {
	w := apitest.New(t)
	// Sport and Communication are defaults already
	got := w.Client(w.Register("mum", "PARENT").Headers).Post(presetsPath, nil).Want(200).JSON()
	wantValues(t, got, M{"categories": 0.0})
}

func TestPresetsSkipExistingText(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Client(mum).Post(importRulesPath, M{"text": "coop", "category_id": w.CategoryID("Dining Out")}).Want(200)
	got := w.Client(mum).Post(presetsPath, nil).Want(200).JSON()
	wantValues(t, got, M{"rules": float64(len(seed.Presets) - 1)})
	texts := ruleCategories(w, mum)
	if texts["coop"] != "Dining Out" || texts["COOP"] != nil {
		t.Errorf("%v", texts)
	}
}

func TestPresetsReuseCategoryByName(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	olderFamily(w)
	w.Exec("INSERT INTO categories (id, name, type, is_global) VALUES ('sport', 'Sport', 'EXPENSE', 1)")
	wantValues(t, w.Client(mum).Post(presetsPath, nil).Want(200).JSON(), M{"categories": 1.0})
	keys := []string{}
	rows, err := w.DB.Query("SELECT default_key FROM categories WHERE name = 'Sport'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	if !slices.Equal(keys, []string{"SPORT"}) {
		t.Errorf("%v", keys)
	}
}

func TestPresetsSkipMissingDefault(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Exec("DELETE FROM categories WHERE default_key = 'CLOTHING'")
	clothing := 0
	for _, p := range seed.Presets {
		if p.Key == "CLOTHING" {
			clothing++
		}
	}
	got := w.Client(mum).Post(presetsPath, nil).Want(200).JSON()
	wantValues(t, got, M{"rules": float64(len(seed.Presets) - clothing)})
}

func TestPresetsParentsOnly(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	w.Client(w.Register("kid", "CHILD").Headers).Post(presetsPath, nil).Want(403)
}

func TestPresetsCategoriseBankTexts(t *testing.T) {
	w, mum := importMum(t)
	w.Client(mum).Post(presetsPath, nil).Want(200)
	rows := ruleRows(w, mum, ruleCSV(
		"2026-09-01,Bank,Unsorted,80.00,,Einkauf TWINT Dosenbach Sport Stans,p:1",
		"2026-09-02,Bank,Unsorted,320.00,,LSV CSS Versicherung,p:2",
		"2026-09-03,Bank,Unsorted,59.00,,Dosenbach Kriens,p:3",
		"2026-09-04,Bank,Unsorted,49.00,,Ochsner Shoes Stans,p:4",
	), nil)
	wantCategories(t, rowColumn(rows, "category"), "Sport", "Healthcare", "Clothing", "Clothing")
}
