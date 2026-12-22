package finance

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
)

// Share is one person's percentage of a split.
type Share struct {
	UserID  string
	Percent int
}

// Shares are a split's percentages: a Python dict, so the order counts. In JSON (also as stored) an object in that
// order; nil is null, Python's None.
type Shares []Share

// StoredShares is a JSON column of shares (splits.shares, transactions.split_shares). Writing nil shares writes "null",
// Python's None, not SQL NULL.
type StoredShares = stored.JSON[Shares]

// Amount is one person's amount of francs.
type Amount struct {
	UserID string
	Amount float64
}

// Amounts are francs per person, in order. In JSON an object in that order.
type Amounts []Amount

// Of is the person's amount, 0 for somebody who isn't there.
func (a Amounts) Of(userID string) float64 {
	for _, x := range a {
		if x.UserID == userID {
			return x.Amount
		}
	}
	return 0
}

// object writes a JSON object of n members in their order.
func object(n int, member func(int) (string, any)) ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i := range n {
		key, value := member(i)
		name, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		number, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			out.WriteByte(',')
		}
		out.Write(name)
		out.WriteByte(':')
		out.Write(number)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// MarshalJSON implements json.Marshaler.
func (s Shares) MarshalJSON() ([]byte, error) {
	if s == nil {
		return []byte("null"), nil
	}
	return object(len(s), func(i int) (string, any) { return s[i].UserID, s[i].Percent })
}

// MarshalJSON implements json.Marshaler.
func (a Amounts) MarshalJSON() ([]byte, error) {
	return object(len(a), func(i int) (string, any) { return a[i].UserID, a[i].Amount })
}

// UnmarshalJSON implements json.Unmarshaler: an object of whole numbers (50.0 is one), or null.
func (s *Shares) UnmarshalJSON(raw []byte) error {
	if string(bytes.TrimSpace(raw)) == "null" {
		*s = nil
		return nil
	}
	members, ok := pyjson.Members(raw)
	if !ok {
		return errors.New("finance: shares are no JSON object")
	}
	out := make(Shares, 0, len(members))
	for _, m := range members {
		var percent *float64
		if err := json.Unmarshal(m.Value, &percent); err != nil || percent == nil || *percent != math.Trunc(*percent) {
			return errors.New("finance: a share is no whole number")
		}
		out = append(out, Share{m.Key, int(*percent)})
	}
	*s = out
	return nil
}
