package export_test

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/export"
)

// The cells and the CSV text as Python's (testdata/cells.json, scripts/python-values.py).
func TestCellAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/cells.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cells []struct {
			In  [2]any
			Out string
		}
		CSV []struct {
			Row []string
			Out string
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cells) == 0 || len(table.CSV) == 0 {
		t.Fatal(err)
	}
	for _, c := range table.Cells {
		var in any
		switch kind, value := c.In[0], c.In[1]; kind {
		case "none":
		case "str", "bool":
			in = value
		case "int":
			in = int(value.(float64))
		case "float":
			f, err := strconv.ParseFloat(value.(string), 64)
			if err != nil {
				t.Fatal(err)
			}
			in = f
		case "date":
			day, err := time.Parse("2006-01-02", value.(string))
			if err != nil {
				t.Fatal(err)
			}
			in = stored.Date{Time: day}
		case "time":
			at, err := time.Parse("2006-01-02T15:04:05", value.(string))
			if err != nil {
				t.Fatal(err)
			}
			in = at
		default:
			t.Fatalf("no such kind: %v", kind)
		}
		if got := export.Cell(in); got != c.Out {
			t.Errorf("Cell(%v) = %q, want %q", c.In, got, c.Out)
		}
	}
	for _, c := range table.CSV {
		row := make([]any, len(c.Row))
		for i, value := range c.Row {
			row[i] = value
		}
		if got := export.CSV([]string{"a", "b"}, [][]any{row}); got != c.Out {
			t.Errorf("CSV(%q) = %q, want %q", c.Row, got, c.Out)
		}
	}
}
