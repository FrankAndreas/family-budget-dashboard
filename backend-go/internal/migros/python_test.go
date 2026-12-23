package migros_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/migros"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
)

func table(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

// A receipt imported under Python has to be recognised: the same keys, the converter's prefix, the stored times (also in
// the hours of the clock changes) and the sums of till corrections and vouchers.
func TestMigrosKeysAsPython(t *testing.T) {
	var data struct {
		Files []struct {
			Text, Fails string
			IsMigros    bool    `json:"is_migros"`
			Detail      *string `json:"detail"`
			Receipts    []struct {
				Key, When, Store, Till, Number, Prefix string
				UTC                                    *string
				Lines                                  [][]any
				Total                                  float64
			}
		}
	}
	table(t, "files.json", &data)
	// The script runs with DEFAULT_LANGUAGE=de
	ctx := i18n.With(context.Background(), i18n.DE)
	receipts := 0
	for _, c := range data.Files {
		if got := migros.IsMigros(c.Text); got != c.IsMigros {
			t.Errorf("%q: migros %v", c.Text, got)
		}
		found, err := migros.Read(ctx, c.Text)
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
		case len(found) != len(c.Receipts):
			t.Errorf("%q: %d receipts, Python %d", c.Text, len(found), len(c.Receipts))
		default:
			for i, want := range c.Receipts {
				got := found[i]
				receipts++
				lines := [][]any{}
				for _, l := range got.Lines {
					lines = append(lines, []any{l.Name, l.Amount})
				}
				var utc *string
				if at, err := got.UTC(); err == nil {
					text := at.Format(time.DateTime)
					utc = &text
				}
				if got.Key != want.Key || got.When.Format(time.DateTime) != want.When || got.Store != want.Store ||
					got.Till != want.Till || got.Number != want.Number || got.Total() != want.Total ||
					got.ConverterPrefix() != want.Prefix || !reflect.DeepEqual(utc, want.UTC) ||
					!reflect.DeepEqual(lines, want.Lines) {
					t.Errorf("%q, receipt %d:\n%+v\nPython:\n%+v", c.Text, i, got, want)
				}
			}
		}
	}
	if receipts < 300 {
		t.Errorf("only %d receipts", receipts)
	}
}

// The same family, file and choices as Python: the same previews, and the same rows written.
func TestMigrosImportAsPython(t *testing.T) {
	var data struct {
		Setup   []string
		Queries []map[string]string
		File    []string
		Steps   []struct {
			Action, Choices string
			Answer          any
			Tables          map[string][]string
		}
	}
	table(t, "imports.json", &data)
	w := apitest.New(t)
	for _, statement := range data.Setup {
		w.Exec(statement)
	}
	row, err := q.New(w.DB).UserByID(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	ctx := i18n.With(context.Background(), i18n.DE)
	service := migros.Service{DB: w.DB}
	me := auth.FromRow(row)
	for n, step := range data.Steps {
		var answer any
		if step.Action == "preview" {
			answer, err = service.Preview(ctx, me, []byte(data.File[0]), step.Choices, false)
		} else {
			answer, err = service.Run(ctx, me, []byte(data.File[0]), step.Choices)
		}
		if err != nil {
			t.Fatalf("step %d: %v", n, err)
		}
		raw, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		var got any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, step.Answer) {
			want, _ := json.Marshal(step.Answer)
			t.Errorf("step %d, %s:\n%s\nPython:\n%s", n, step.Action, raw, want)
		}
		for name, query := range data.Queries[0] {
			rows, err := w.DB.Query(query)
			if err != nil {
				t.Fatal(err)
			}
			found := []string{}
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatal(err)
				}
				found = append(found, line)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(found, step.Tables[name]) {
				t.Errorf("step %d, %s:\n%q\nPython:\n%q", n, name, found, step.Tables[name])
			}
		}
	}
}

// rowsOf are the rows a query of the table's finds.
func rowsOf(t *testing.T, w *apitest.World, query string) []string {
	t.Helper()
	rows, err := w.DB.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	found := []string{}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		found = append(found, line)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	return found
}

// Choices nested too deep fail and book nothing. Python does the same or refuses them, by the size of the machine's
// stack, so this isn't in the tables.
func TestChoicesNestedTooDeep(t *testing.T) {
	var data struct {
		Setup []string
		Odd   []struct{ Text string }
	}
	table(t, "imports.json", &data)
	w := apitest.New(t)
	for _, statement := range data.Setup {
		w.Exec(statement)
	}
	row, err := q.New(w.DB).UserByID(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	service, me := migros.Service{DB: w.DB}, auth.FromRow(row)
	before := rowsOf(t, w, "SELECT id FROM transactions ORDER BY id")
	text, choices := []byte(data.Odd[0].Text), strings.Repeat("[", 100_000)
	if _, err := service.Preview(context.Background(), me, text, choices, false); !errors.Is(err, pyjson.ErrTooDeep) {
		t.Errorf("preview: %v", err)
	}
	if _, err := service.Run(context.Background(), me, text, choices); !errors.Is(err, pyjson.ErrTooDeep) {
		t.Errorf("import: %v", err)
	}
	if after := rowsOf(t, w, "SELECT id FROM transactions ORDER BY id"); !slices.Equal(before, after) {
		t.Errorf("%q, before %q", after, before)
	}
}

// Choices and files a person wouldn't send: refused, failing or taken as they are, as Python does.
func TestOddChoicesAsPython(t *testing.T) {
	var data struct {
		Setup   []string
		Queries []map[string]string
		Odd     []struct {
			Action, Text, Choices, Fails string
			Status                       int
			Detail                       string
			Answer                       any
			Bookings, Items              []string
		}
	}
	table(t, "imports.json", &data)
	var w *apitest.World
	var service migros.Service
	var me *auth.User
	family := func() {
		w = apitest.New(t)
		for _, statement := range data.Setup {
			w.Exec(statement)
		}
		row, err := q.New(w.DB).UserByID(context.Background(), "u1")
		if err != nil {
			t.Fatal(err)
		}
		service, me = migros.Service{DB: w.DB}, auth.FromRow(row)
	}
	family()
	ctx := i18n.With(context.Background(), i18n.DE)
	var err error
	before := rowsOf(t, w, data.Queries[0]["bookings"])
	for n, c := range data.Odd {
		var answer any
		if c.Action == "preview" {
			answer, err = service.Preview(ctx, me, []byte(c.Text), c.Choices, false)
		} else {
			answer, err = service.Run(ctx, me, []byte(c.Text), c.Choices)
		}
		status := http.StatusOK
		var refusal *apierr.Error
		var raw []byte
		switch {
		case errors.As(err, &refusal):
			status = refusal.Status
		case err != nil:
			status = http.StatusInternalServerError
		default:
			if raw, err = json.Marshal(answer); err != nil {
				t.Fatal(err)
			}
		}
		name := func() string { return fmt.Sprintf("%d %s %.200q %.200q", n, c.Action, c.Choices, c.Text) }
		if status != c.Status {
			t.Errorf("%s: %d (%v), Python %d %s%s", name(), status, err, c.Status, c.Detail, c.Fails)
		} else if refusal != nil && refusal.Detail != c.Detail {
			t.Errorf("%s: %v, Python %s", name(), refusal.Detail, c.Detail)
		}
		if status == http.StatusOK && c.Status == http.StatusOK {
			var got any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.Answer) {
				want, _ := json.Marshal(c.Answer)
				t.Errorf("%s:\n%s\nPython:\n%s", name(), raw, want)
			}
			for _, query := range [][]any{{"bookings", c.Bookings}, {"items", c.Items}} {
				found := rowsOf(t, w, data.Queries[0][query[0].(string)])
				if !slices.Equal(found, query[1].([]string)) {
					t.Errorf("%s, %s:\n%q\nPython:\n%q", name(), query[0], found, query[1])
				}
			}
		}
		if after := rowsOf(t, w, data.Queries[0]["bookings"]); !slices.Equal(after, before) {
			if c.Action == "preview" || status != http.StatusOK {
				t.Errorf("%s: wrote %q", name(), after)
			}
			// The next case starts from the family as it was set up
			family()
		}
	}
	if len(data.Odd) < 120 {
		t.Errorf("only %d cases", len(data.Odd))
	}
}
