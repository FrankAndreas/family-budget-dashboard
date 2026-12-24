package apierr

import (
	"encoding/json"
	"errors"
	"testing"
)

// The budget's refusals carry the text; only what the frontend acts on has a code next to it (main.py).
func TestRefusalsAreTheTextAndCodedOnesHaveTheCode(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		want   string
	}{
		{New(404, "Tag nicht gefunden"), 404, `{"detail":"Tag nicht gefunden"}`},
		{Coded(403, "You can look at your costs here, nothing else.", "read_only_child"), 403,
			`{"detail":"You can look at your costs here, nothing else.","code":"read_only_child"}`},
	} {
		var e *Error
		if !errors.As(c.err, &e) || e.GetStatus() != c.status {
			t.Fatalf("%#v", c.err)
		}
		if body, err := json.Marshal(e); err != nil || string(body) != c.want {
			t.Errorf("body = %s, %v; want %s", body, err, c.want)
		}
	}
}
