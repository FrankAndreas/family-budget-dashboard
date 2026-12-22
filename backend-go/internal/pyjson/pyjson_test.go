package pyjson_test

import (
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
)

func TestMembersComeInOrderAndOfARepeatedKeyTheLastValueCounts(t *testing.T) {
	pairs, ok := pyjson.Members([]byte(` {"b": 1, "a": 2, "b": 3, "c": null} `))
	if !ok || len(pairs) != 3 || pairs[0].Key != "b" || string(pairs[0].Value) != "3" || pairs[1].Key != "a" || string(pairs[2].Value) != "null" {
		t.Fatalf("pairs = %v, %v", pairs, ok)
	}
	for _, bad := range []string{``, `[]`, `{"a": 1`, `{"a": 1} x`, `{1: 2}`, `null`} {
		if _, ok := pyjson.Members([]byte(bad)); ok {
			t.Errorf("%q was taken for an object", bad)
		}
	}
}
