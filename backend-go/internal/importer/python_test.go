package importer_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/importer"
)

func read(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

// The values of JSON and CSV files become the texts Python's str() makes of them, and the same files are refused.
func TestTextsAsPython(t *testing.T) {
	var table struct {
		Files []struct {
			Name, Text, Fails string
			Rows              [][]any
			Detail            *string
		}
	}
	read(t, "texts.json", &table)
	// The script runs with DEFAULT_LANGUAGE=de
	ctx := i18n.With(context.Background(), i18n.DE)
	for _, c := range table.Files {
		rows, _, err := importer.Parse(ctx, importer.File{Name: c.Name, Data: []byte(c.Text)})
		var refusal *apierr.Error
		switch {
		case c.Detail != nil:
			if !errors.As(err, &refusal) || refusal.Detail != *c.Detail {
				t.Errorf("%q: %v, Python %s", c.Text, err, *c.Detail)
			}
		case c.Fails != "":
			if err == nil || errors.As(err, &refusal) {
				t.Errorf("%q: %v, Python fails with %s", c.Text, err, c.Fails)
			}
		case err != nil:
			t.Errorf("%q: %v", c.Text, err)
		default:
			got := [][]any{}
			for _, r := range rows {
				got = append(got, []any{float64(r.Line), r.Date, r.Account, r.Owner, r.Category, r.Amount, r.Direction,
					r.Description, r.For, r.Shared, r.Item, r.Reference})
			}
			if !reflect.DeepEqual(got, c.Rows) {
				t.Errorf("%q:\n%q\nPython:\n%q", c.Text, got, c.Rows)
			}
		}
	}
}

func TestSchemaAsPython(t *testing.T) {
	var table struct {
		Setup []string
		Users []struct{ User, Schema string }
	}
	read(t, "schema.json", &table)
	w := apitest.New(t)
	for _, statement := range table.Setup {
		w.Exec(statement)
	}
	for _, c := range table.Users {
		row, err := q.New(w.DB).UserByID(context.Background(), c.User)
		if err != nil {
			t.Fatal(err)
		}
		got, err := importer.Service{DB: w.DB}.Schema(context.Background(), auth.FromRow(row))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.Schema {
			t.Errorf("%s:\n%s\nPython:\n%s", c.User, got, c.Schema)
		}
	}
}
