package messages

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

// tests/test_messages.py (the rest of it needs routes)

var field = regexp.MustCompile(`\{\{|\}\}|\{(\w*)\}`)

func placeholders(text string) []string {
	found := []string{}
	for _, m := range field.FindAllStringSubmatch(text, -1) {
		if m[1] != "" {
			found = append(found, m[1])
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

func keys(lang i18n.Lang) []string { return slices.Sorted(maps.Keys(catalog[lang])) }

func TestEveryMessageExistsInBothLanguagesWithTheSamePlaceholders(t *testing.T) {
	if !slices.Equal(keys(i18n.DE), keys(i18n.EN)) {
		t.Fatal("the languages have different keys")
	}
	for key, de := range catalog[i18n.DE] {
		if !slices.Equal(placeholders(de), placeholders(catalog[i18n.EN][key])) {
			t.Errorf("%s: %v, %v", key, placeholders(de), placeholders(catalog[i18n.EN][key]))
		}
	}
}

func TestGermanTextsUseSwissSpelling(t *testing.T) {
	for key, text := range catalog[i18n.DE] {
		if strings.Contains(text, "ß") {
			t.Error(key)
		}
	}
}

func TestPluralKeysComeInPairs(t *testing.T) {
	for _, key := range keys(i18n.EN) {
		if stem, ok := strings.CutSuffix(key, "_one"); ok {
			if _, found := catalog[i18n.EN][stem+"_other"]; !found {
				t.Error(key)
			}
		}
	}
}

// calls walks the backend's own code (no tests) and gives every call of pkg.name.
func calls(t *testing.T, visit func(where, pkg, name string, call *ast.CallExpr)) {
	t.Helper()
	root := filepath.Join("..", "..")
	files := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, path, nil, 0)
		if err != nil {
			return err
		}
		files++
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := selector.X.(*ast.Ident); ok {
				visit(set.Position(call.Pos()).String(), pkg.Name, selector.Sel.Name, call)
			}
			return true
		})
		return nil
	})
	if err != nil || files < 10 {
		t.Fatalf("%d files read: %v", files, err)
	}
}

func literal(arg ast.Expr) (string, bool) {
	lit, ok := arg.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	text, err := strconv.Unquote(lit.Value)
	return text, err == nil
}

// built says whether the text is put together on the spot: with + or fmt.Sprintf.
func built(arg ast.Expr) bool {
	found := false
	ast.Inspect(arg, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.BinaryExpr:
			found = found || n.Op == token.ADD
		case *ast.SelectorExpr:
			if pkg, ok := n.X.(*ast.Ident); ok && pkg.Name == "fmt" && strings.HasPrefix(n.Sel.Name, "Sprint") {
				found = true
			}
		}
		return true
	})
	return found
}

func TestATextBuiltOnTheSpotIsSeen(t *testing.T) {
	for source, want := range map[string]bool{
		`fmt.Sprintf("no %s", x)`: true, `fmt.Sprint(x)`: true, `"a " + x`: true, `(x + "b")`: true,
		`text`: false, `e.Detail`: false, `text(x)`: false,
	} {
		expr, err := parser.ParseExpr(source)
		if err != nil {
			t.Fatal(err)
		}
		if built(expr) != want {
			t.Errorf("built(%s) = %v", source, !want)
		}
	}
}

func TestNoErrorTextOutsideTheCatalog(t *testing.T) {
	calls(t, func(where, pkg, name string, call *ast.CallExpr) {
		if pkg == "apierr" && (name == "New" || name == "Coded") && len(call.Args) > 1 {
			if text, ok := literal(call.Args[1]); ok {
				t.Errorf("%s: %q written in the code instead of messages.Error", where, text)
			}
			// Python refuses f-strings too
			if built(call.Args[1]) {
				t.Errorf("%s: a text built in the code instead of messages.Error", where)
			}
		}
	})
}

func TestEveryUsedKeyIsInTheCatalog(t *testing.T) {
	at := map[string]int{"Text": 1, "Plural": 1, "Error": 2, "Coded": 2}
	calls(t, func(where, pkg, name string, call *ast.CallExpr) {
		i, ok := at[name]
		if pkg != "messages" || !ok || len(call.Args) <= i {
			return
		}
		key, ok := literal(call.Args[i])
		if !ok {
			return
		}
		needed := []string{key}
		if name == "Plural" {
			needed = []string{key + "_one", key + "_other"}
		}
		for _, k := range needed {
			if _, found := catalog[i18n.EN][k]; !found {
				t.Errorf("%s: no message %q", where, k)
			}
		}
	})
}

type table struct {
	Args []struct {
		Name string
		Int  *int
		Text string
	}
	Catalog, Filled []struct {
		Lang      i18n.Lang
		Key, Text string
	}
	Plurals []struct {
		Lang      i18n.Lang
		Key, Text string
		N         int
	}
}

func TestAllMessagesAsPython(t *testing.T) {
	var python table
	raw, err := os.ReadFile("testdata/messages.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &python); err != nil {
		t.Fatal(err)
	}
	args := Args{}
	for _, a := range python.Args {
		switch {
		case a.Int != nil:
			args[a.Name] = *a.Int
		case a.Name == "date": // as Python passes a date: str() of it
			parsed, err := time.Parse("2006-01-02", a.Text)
			if err != nil {
				t.Fatal(err)
			}
			args[a.Name] = stored.Date{Time: parsed}
		default:
			args[a.Name] = a.Text
		}
	}
	seen := map[i18n.Lang]int{}
	for _, c := range python.Catalog {
		seen[c.Lang]++
		if got, ok := catalog[c.Lang][c.Key]; !ok || got != c.Text {
			t.Errorf("%s %s: %q, want %q", c.Lang, c.Key, got, c.Text)
		}
	}
	for _, lang := range []i18n.Lang{i18n.DE, i18n.EN} {
		if seen[lang] == 0 || seen[lang] != len(catalog[lang]) {
			t.Errorf("%s: %d messages, Python has %d", lang, len(catalog[lang]), seen[lang])
		}
	}
	if len(catalog) != 2 {
		t.Errorf("%d languages", len(catalog))
	}
	for _, c := range python.Filled {
		if got := Text(c.Lang, c.Key, args); got != c.Text {
			t.Errorf("Text(%s, %s) = %q, want %q", c.Lang, c.Key, got, c.Text)
		}
	}
	rest := maps.Clone(args)
	delete(rest, "count")
	for _, c := range python.Plurals {
		if got := Plural(c.Lang, c.Key, c.N, rest); got != c.Text {
			t.Errorf("Plural(%s, %s, %d) = %q, want %q", c.Lang, c.Key, c.N, got, c.Text)
		}
	}
	if _, has := rest["count"]; has {
		t.Error("Plural changed the arguments it was given")
	}
}

func TestErrorsAnswerInTheContextsLanguage(t *testing.T) {
	ctx := i18n.With(context.Background(), i18n.DE)
	for _, c := range []struct {
		err          error
		status       int
		detail, code string
	}{
		{Error(ctx, 404, "account_not_found", nil), 404, "Konto nicht gefunden", ""},
		{Error(ctx, 400, "max_rows", Args{"count": 1000}), 400, "Höchstens 1000 Buchungen pro Datei", ""},
		{Coded(i18n.With(ctx, i18n.EN), http.StatusForbidden, "csrf"), 403, "This request needs the app's own header.", "csrf"},
	} {
		var e *apierr.Error
		if !errors.As(c.err, &e) || e.Status != c.status || e.Detail != c.detail || e.Code != c.code {
			t.Errorf("%#v", c.err)
		}
	}
}

// A key or an argument that isn't there is a programmer's mistake: Python's KeyError, here a panic (a 500).
func TestAMistakeInACallIsNoText(t *testing.T) {
	for name, call := range map[string]func(){
		"unknown key":      func() { Text(i18n.DE, "no_such_key", nil) },
		"missing argument": func() { Text(i18n.DE, "max_rows", nil) },
		"a float":          func() { Text(i18n.DE, "max_rows", Args{"count": 1.5}) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			call()
		}()
	}
}
