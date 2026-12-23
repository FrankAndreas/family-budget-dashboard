package pytext

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestISOAndIntAsPython(t *testing.T) {
	var table struct {
		ISO []struct {
			Text, Wall string
			OK         bool
			Offset     *int64
		}
		Int []struct {
			Text  string
			Value *string
		}
	}
	raw, err := os.ReadFile("testdata/iso.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	for _, c := range table.ISO {
		got, ok := FromISO(c.Text)
		if ok != c.OK {
			t.Errorf("%q: %v, Python %v", c.Text, ok, c.OK)
			continue
		}
		if !ok {
			continue
		}
		wall := got.Wall.Format("2006-01-02T15:04:05")
		if micro := got.Wall.Nanosecond() / 1000; micro != 0 {
			wall = got.Wall.Format("2006-01-02T15:04:05.000000")
		}
		offset := "-"
		if got.Offset != nil {
			offset = got.Offset.String()
		}
		want := "-"
		if c.Offset != nil {
			want = (time.Duration(*c.Offset) * time.Microsecond).String()
		}
		if wall != c.Wall || offset != want {
			t.Errorf("%q: %s %s, Python %s %s", c.Text, wall, offset, c.Wall, want)
		}
	}
	for _, c := range table.Int {
		got, ok := Int(c.Text)
		switch {
		case ok != (c.Value != nil):
			t.Errorf("int(%.30q): %v", c.Text, ok)
		case ok && got.String() != *c.Value:
			t.Errorf("int(%q): %s, Python %s", c.Text, got, *c.Value)
		}
	}
}

// An offset of a microsecond west of UTC. Not in the table: Python's patch releases disagree (3.14.4 gives 0, 3.14.11
// -1 microsecond). No page sends it. Go gives 0.
func TestISOOffsetOfAMicrosecondWestOfUTC(t *testing.T) {
	got, ok := FromISO("2026-09-01T12:00-00:00:00.000001")
	if !ok || got.Offset == nil || *got.Offset != 0 {
		t.Errorf("%v %v, want an offset of 0", ok, got.Offset)
	}
}
