// Package importer is import_api.py: the bulk import of transactions from a CSV or JSON file written by an external
// tool, or from a bank's export (package bankcsv).
//
// Rows name accounts, categories, children, splits and investments; they are resolved like the form would, checked row
// by row for a preview, and booked together or not at all.
package importer

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bankcsv"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// The limits of a file
const (
	MaxBytes = 1024 * 1024
	MaxRows  = 1000
	maxText  = 200
)

// File is an uploaded file.
type File struct {
	Name string
	Data []byte
}

// Change is what the preview changed in one line.
type Change struct {
	Category string
	// Remember and Source are the JSON values as they came (pyjson.Loads)
	Remember, Source any
}

// Choices are the preview's: by line number (as pytext.Int writes it), the changed category, and the booking a bank line
// confirms ("new": none).
type Choices struct {
	Changes map[string]Change
	Matches map[string]string
}

func refused(ctx context.Context, status int, key string, args messages.Args) error {
	return messages.Error(ctx, status, key, args)
}

// ParseChoices reads the form's "changes" and "matches" fields, in Python's order.
func ParseChoices(ctx context.Context, changes, matches string) (Choices, error) {
	out := Choices{Changes: map[string]Change{}, Matches: map[string]string{}}
	bad := func(key string, err error) error {
		// Python's RecursionError is no ValueError: the request fails
		if errors.Is(err, pyjson.ErrTooDeep) {
			return err
		}
		return refused(ctx, http.StatusBadRequest, key, nil)
	}
	if changes != "" {
		object, err := lines(changes)
		if err != nil {
			return out, bad("changes_not_json", err)
		}
		for _, line := range object.Keys {
			change, ok := object.Values[line].(*pyjson.Object)
			if !ok {
				return out, bad("changes_not_json", nil)
			}
			category, ok := change.Get("category").(string)
			if !ok {
				return out, bad("changes_not_json", nil)
			}
			out.Changes[line] = Change{category, change.Get("remember"), change.Get("source")}
		}
	}
	if matches != "" {
		object, err := lines(matches)
		if err != nil {
			return out, bad("matches_not_json", err)
		}
		for _, line := range object.Keys {
			out.Matches[line] = str(object.Values[line])
		}
	}
	return out, nil
}

var errNoLines = errors.New("no object of lines")

// lines is {int(key): value} of a JSON object.
func lines(text string) (*pyjson.Object, error) {
	value, err := pyjson.Loads(text)
	if err != nil {
		return nil, err
	}
	object, ok := value.(*pyjson.Object)
	if !ok {
		return nil, errNoLines
	}
	out := &pyjson.Object{}
	for _, key := range object.Keys {
		n, ok := pytext.Int(key)
		if !ok {
			return nil, errNoLines
		}
		out.Set(n.String(), object.Values[key])
	}
	return out, nil
}

// str is str() of a JSON value.
func str(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return pyjson.Repr(value)
}

// truthy is bool() of a JSON value.
func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case *big.Int:
		return v.Sign() != 0
	case float64:
		return v != 0
	case string:
		return v != ""
	case []any:
		return len(v) > 0
	case *pyjson.Object:
		return len(v.Keys) > 0
	}
	return true
}

// Parse is parse_file: the file's rows, and whether it is a bank account's export. It needs no database.
func Parse(ctx context.Context, file File) (rows []bankcsv.Row, bank bool, err error) {
	bad := func(key string, args messages.Args) ([]bankcsv.Row, bool, error) {
		return nil, false, refused(ctx, http.StatusBadRequest, key, args)
	}
	if len(file.Data) > MaxBytes {
		return bad("file_too_large", nil)
	}
	text, ok := bankcsv.Decode(file.Data)
	if !ok {
		return bad("file_not_utf8", nil)
	}
	bank = bankcsv.IsBank(text)
	start := strings.TrimLeftFunc(text, pytext.IsSpace)
	switch {
	case bank:
		rows, err = bankcsv.Rows(text, MaxRows+1)
	case strings.HasSuffix(pytext.Lower(file.Name), ".json") || strings.HasPrefix(start, "{") ||
		strings.HasPrefix(start, "["):
		rows, err = parseJSON(ctx, text)
	default:
		rows, err = parseCSV(text)
	}
	switch {
	case err != nil:
		return nil, false, err
	case len(rows) == 0:
		return bad("file_empty", nil)
	case len(rows) > MaxRows:
		return bad("max_rows", messages.Args{"count": MaxRows})
	}
	return rows, bank, nil
}

// fields are import_api.FIELDS, in their order.
var fields = []string{
	"date", "account", "owner", "category", "amount", "direction", "description", "for", "shared", "item", "reference",
}

func rowOf(line int, value func(field string) string) bankcsv.Row {
	out := bankcsv.Row{Line: line}
	for i, target := range []*string{
		&out.Date, &out.Account, &out.Owner, &out.Category, &out.Amount, &out.Direction, &out.Description, &out.For,
		&out.Shared, &out.Item, &out.Reference,
	} {
		*target = pytext.Strip(value(fields[i]))
	}
	return out
}

func parseJSON(ctx context.Context, text string) ([]bankcsv.Row, error) {
	data, err := pyjson.Loads(text)
	var syntax *pyjson.SyntaxError
	if errors.As(err, &syntax) {
		return nil, refused(ctx, http.StatusBadRequest, "json_invalid",
			messages.Args{"error": syntax.Msg, "line": syntax.Line})
	}
	if err != nil {
		return nil, err // Python fails: a number too long, or nested too deeply
	}
	if object, ok := data.(*pyjson.Object); ok {
		data = object.Get("transactions")
	}
	shape := func() error { return refused(ctx, http.StatusBadRequest, "json_shape", nil) }
	items, ok := data.([]any)
	if !ok {
		return nil, shape()
	}
	objects := make([]*pyjson.Object, len(items))
	for i, item := range items {
		if objects[i], ok = item.(*pyjson.Object); !ok {
			return nil, shape()
		}
	}
	// Beyond the limit only the number of rows counts
	objects = objects[:min(len(objects), MaxRows+1)]
	out := make([]bankcsv.Row, len(objects))
	for i, object := range objects {
		out[i] = rowOf(i+1, func(field string) string {
			value := object.Get(field)
			if value == nil {
				return ""
			}
			return str(value)
		})
	}
	return out, nil
}

func parseCSV(text string) ([]bankcsv.Row, error) {
	header, _, _ := strings.Cut(text, "\n")
	delimiter := ','
	if strings.Count(header, ";") > strings.Count(header, ",") {
		delimiter = ';'
	}
	reader := bankcsv.NewReader(text, delimiter)
	columns, more, err := reader.Next()
	if err != nil || !more {
		return nil, err
	}
	for i, column := range columns {
		columns[i] = pytext.Key(column)
	}
	out := []bankcsv.Row{}
	for {
		values, more, err := reader.Next()
		if err != nil || !more {
			return out, err
		}
		if !slices.ContainsFunc(values, func(v string) bool { return pytext.Strip(v) != "" }) {
			continue
		}
		row := map[string]string{}
		for i := range min(len(columns), len(values)) {
			row[columns[i]] = values[i]
		}
		// Beyond the limit the rest is only read, for the errors it may have
		if len(out) <= MaxRows {
			out = append(out, rowOf(reader.Line, func(field string) string { return row[field] }))
		}
	}
}

func itoa(line int) string { return strconv.Itoa(line) }
