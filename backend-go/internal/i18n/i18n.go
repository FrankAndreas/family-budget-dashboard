// Package i18n is i18n.py: the language of a request, German or English, and the category names that are shown in it.
//
// A person's own setting once their login is checked; before that, the browser's Accept-Language; otherwise
// DEFAULT_LANGUAGE. It travels with the request's context.
package i18n

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Lang is a language of the app.
type Lang string

// The languages.
const (
	DE Lang = "de"
	EN Lang = "en"
)

func supported(value string) (Lang, bool) {
	lang := Lang(value)
	return lang, lang == DE || lang == EN
}

// The language of a context without one; nil: German
var fallback atomic.Pointer[Lang]

// SetDefault sets DEFAULT_LANGUAGE, once at the start: anything but "de" or "en" is German. It is one setting for the
// whole process: set it once per process, or once per test package, and never from parallel tests.
func SetDefault(value string) {
	lang, ok := supported(value)
	if !ok {
		lang = DE
	}
	fallback.Store(&lang)
}

// Default is default_language(): DEFAULT_LANGUAGE, whatever the person at hand speaks.
func Default() Lang {
	if lang := fallback.Load(); lang != nil {
		return *lang
	}
	return DE
}

type key struct{}

// With is ctx in this language; "" or another value: the default.
func With(ctx context.Context, lang Lang) context.Context { return context.WithValue(ctx, key{}, lang) }

// Of is the context's language.
func Of(ctx context.Context) Lang {
	set, _ := ctx.Value(key{}).(Lang)
	if lang, ok := supported(string(set)); ok {
		return lang
	}
	return Default()
}

// FromHeader is the supported language the browser prefers most in an Accept-Language header
// ("de-CH,de;q=0.9,en;q=0.8" is German); false when it names none.
func FromHeader(value string) (Lang, bool) {
	var best Lang
	var bestWeight float64
	for _, part := range strings.Split(value, ",") {
		tag, params, _ := strings.Cut(pytext.Strip(part), ";")
		weight := 1.0
		if params = pytext.Strip(params); strings.HasPrefix(params, "q=") {
			var ok bool
			if weight, ok = pytext.Float(params[2:]); !ok {
				continue
			}
		}
		name, _, _ := strings.Cut(pytext.Strip(tag), "-")
		lang, ok := supported(strings.ToLower(name))
		// Python takes the smallest (-weight, position): a later one only with more weight
		if ok && (best == "" || weight > bestWeight) {
			best, bestWeight = lang, weight
		}
	}
	return best, best != ""
}

// names are a category's name in both languages.
type names struct{ en, de string }

// categoryNames are the categories that are shown in each person's language: the locked ones by categories.system_key (the English
// name is the stored one), the default ones by categories.default_key until a parent renames them.
var categoryNames = map[string]names{
	"UNSORTED":        {"Unsorted", "Unsortiert"},
	"UNKNOWN_EXPENSE": {"Unknown expense", "Unbekannte Ausgabe"},
	"OTHER_INCOME":    {"Other Income", "Übrige Einnahmen"},
	"SETTLE_UP":       {"Settle up", "Ausgleich"},
	"TRANSFER":        {"Transfer", "Umbuchung"},

	"SALARY":         {"Salary", "Lohn"},
	"FREELANCE":      {"Freelance", "Nebenerwerb"},
	"INVESTMENT":     {"Investment", "Kapitalertrag"},
	"GIFT":           {"Gift", "Geschenk"},
	"GROCERIES":      {"Groceries", "Lebensmittel"},
	"RENT":           {"Rent", "Miete"},
	"UTILITIES":      {"Utilities", "Nebenkosten"},
	"TRANSPORTATION": {"Transportation", "Mobilität"},
	"ENTERTAINMENT":  {"Entertainment", "Freizeit"},
	"HEALTHCARE":     {"Healthcare", "Gesundheit"},
	"EDUCATION":      {"Education", "Bildung"},
	"CLOTHING":       {"Clothing", "Kleidung"},
	"DINING_OUT":     {"Dining Out", "Auswärts essen"},
	"OTHER_EXPENSE":  {"Other Expense", "Übrige Ausgaben"},
	"REIMBURSEMENTS": {"Reimbursements", "Rückerstattungen"},
	"SPORT":          {"Sport", "Sport"},
	"COMMUNICATION":  {"Communication", "Kommunikation"},
}

// Category is what of a category its name depends on; "" for a column that is NULL.
type Category struct {
	Name, SystemKey, DefaultKey string
}

func (c Category) names() (names, bool) {
	key := c.SystemKey
	if key == "" {
		key = c.DefaultKey
	}
	n, ok := categoryNames[key]
	return n, ok
}

// CategoryName is the name to show: a locked or untouched default category's in the language, any other its stored one.
func CategoryName(lang Lang, c Category) string {
	n, ok := c.names()
	switch {
	case !ok:
		return c.Name
	case lang == EN:
		return n.en
	}
	return n.de
}

// AllNames are all names an import file may use for the category (and that no other category may take): the stored one
// first, each name once.
func AllNames(c Category) []string {
	all := []string{c.Name}
	if n, ok := c.names(); ok {
		for _, name := range []string{n.en, n.de} {
			if !slices.Contains(all, name) {
				all = append(all, name)
			}
		}
	}
	return all
}
