// Package draft is a receipt's draft, as the AI's reading (receipt_ai.parse) builds it: what the form shows before a
// booking, and what inbox_photos.draft holds. The fields are in Python's key order. It stands alone: the AI, the
// article rules and the inbox all use it.
package draft

import (
	"encoding/json"
	"strconv"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

// Number is a number in the form Python wrote it: a float stays one ("4.0"), an integer too ("0"). The zero value is
// the integer 0.
type Number struct{ text string }

// Float is a Python float.
func Float(f float64) Number { return Number{stored.Float(f, 64)} }

// Int is a Python int.
func Int(n int64) Number { return Number{strconv.FormatInt(n, 10)} }

// Value is the number.
func (n Number) Value() float64 {
	f, _ := strconv.ParseFloat(n.text, 64) // "" is 0
	return f
}

// MarshalJSON implements json.Marshaler.
func (n Number) MarshalJSON() ([]byte, error) {
	if n.text == "" {
		return []byte("0"), nil
	}
	return []byte(n.text), nil
}

// UnmarshalJSON implements json.Unmarshaler. null leaves the number as it is.
func (n *Number) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return nil
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err != nil {
		return err
	}
	n.text = string(raw)
	return nil
}

// Item is one line of a receipt.
type Item struct {
	Name       string   `json:"name"`
	Amount     Number   `json:"amount"`
	CategoryID string   `json:"category_id"`
	TagIDs     []string `json:"tag_ids"`
	// Source is "rule" for a line an article rule decided, else not there.
	Source string `json:"source,omitempty"`
}

// Draft is a receipt as read. Total is nil when the receipt's total wasn't readable; Difference is what the total
// has more than the items.
type Draft struct {
	Shop       string  `json:"shop"`
	Date       string  `json:"date"`
	Total      *Number `json:"total"`
	Items      []Item  `json:"items"`
	Difference Number  `json:"difference"`
}
