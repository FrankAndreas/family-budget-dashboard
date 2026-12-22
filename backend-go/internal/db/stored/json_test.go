package stored_test

import (
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

func TestJSONLikePython(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{[]any{"Ä", struct {
			A int `json:"a"`
		}{1}}, `["\u00c4", {"a": 1}]`},
		// Python's order is the order the code builds the dict in: the struct's fields
		{struct {
			B int `json:"b"`
			A int `json:"a"`
		}{1, 2}, `{"b": 1, "a": 2}`},
		{rawJSON(`{"z":1,"a":[1.0,{"y":"ä"}]}`), `{"z": 1, "a": [1.0, {"y": "\u00e4"}]}`},
		{[]string{}, `[]`},
		// A nil slice is Python's empty list, not null; a nil pointer is null
		{[]string(nil), `[]`},
		{struct {
			Steps []string `json:"steps"`
			Note  *string  `json:"note"`
		}{}, `{"steps": [], "note": null}`},
		{struct {
			Name  string  `json:"name"`
			Items []int   `json:"items"`
			Skip  string  `json:"-"`
			Qty   float64 `json:"qty"`
			Opt   *string `json:"opt,omitempty"`
		}{Name: `a"b\`, Items: []int{1, 2}, Qty: 2}, `{"name": "a\"b\\", "items": [1, 2], "qty": 2.0}`},
		{"😀\n\x7f", `"\ud83d\ude00\n\u007f"`},
		{[]float64{0.1, 1e-05, 1.5e16, 1e15, 123456789.125, -0.5, 100}, `[0.1, 1e-05, 1.5e+16, 1000000000000000.0, 123456789.125, -0.5, 100.0]`},
		{[]any{nil, true, false}, `[null, true, false]`},
		// Python's None in a JSON column is the text null, not SQL NULL
		{(*[]string)(nil), `null`},
	}
	for _, c := range cases {
		got, err := (stored.JSON[any]{V: c.in}).Value()
		if err != nil || got != c.want {
			t.Errorf("%#v: %v, %v; want %s", c.in, got, err, c.want)
		}
	}
	// A map has no order: refused, also inside a value
	for _, m := range []any{map[string]int{"b": 2, "a": 1}, []any{map[string]any{"a": 1}}} {
		if _, err := (stored.JSON[any]{V: m}).Value(); err == nil {
			t.Errorf("%#v was written", m)
		}
	}
	// ... and back
	var back stored.JSON[[]any]
	if err := back.Scan(`["\u00c4", {"a": 1}]`); err != nil || back.V[0] != "Ä" {
		t.Errorf("read back %v, %v", back.V, err)
	}
	var null stored.JSON[[]string]
	if err := null.Scan(nil); err != nil || null.V != nil {
		t.Errorf("NULL read as %v, %v", null.V, err)
	}
}

type rawJSON string

func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }
