package api

// Fields of request bodies that Huma's tags can't describe: names that are stripped before their length counts, and
// values where "not sent" and null differ.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
)

// strip is pydantic's strip_whitespace: Unicode's White_Space, so not U+001C to U+001F, which Python's str.strip takes.
func strip(s string) string { return strings.TrimSpace(s) }

// stripped strips the value and checks its length in characters (0: no upper limit).
func stripped(value *string, max int, path *huma.PathBuffer) []error {
	*value = strip(*value)
	var message string
	switch n := utf8.RuneCountInString(*value); {
	case n < 1:
		message = fmt.Sprintf(validation.MsgExpectedMinLength, 1)
	case max > 0 && n > max:
		message = fmt.Sprintf(validation.MsgExpectedMaxLength, max)
	default:
		return nil
	}
	location := "body.name"
	if path != nil {
		location = path.String()
	}
	return []error{&huma.ErrorDetail{Location: location, Message: message}}
}

// categoryName is the name of a category or a tag (schemas.CategoryName): 1 to 50 characters once stripped.
type categoryName string

// Resolve implements huma.ResolverWithPath.
func (n *categoryName) Resolve(_ huma.Context, path *huma.PathBuffer) []error {
	return stripped((*string)(n), 50, path)
}

// splitName is the name of a split: not empty once stripped.
type splitName string

// Resolve implements huma.ResolverWithPath.
func (n *splitName) Resolve(_ huma.Context, path *huma.PathBuffer) []error {
	return stripped((*string)(n), 0, path)
}

// change is a value a change may leave as it is (not sent), take away (null) or set.
type change struct {
	Set   bool
	Value *string
}

// UnmarshalJSON implements json.Unmarshaler.
func (c *change) UnmarshalJSON(raw []byte) error {
	c.Set = true
	return json.Unmarshal(raw, &c.Value)
}

// iconChange is the change of an icon.
type iconChange struct{ change }

// Schema implements huma.SchemaProvider.
func (iconChange) Schema(huma.Registry) *huma.Schema {
	max := 8
	return &huma.Schema{Type: huma.TypeString, Nullable: true, MaxLength: &max}
}

// textChange is the change of any other text.
type textChange struct{ change }

// Schema implements huma.SchemaProvider.
func (textChange) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Nullable: true}
}

// orNull is Python's `value or None`, as stored.
func orNull(value *string) (out nullString) {
	if value != nil && *value != "" {
		out.String, out.Valid = *value, true
	}
	return out
}

// dayText is pydantic's date from a text, a day only: a day with a time is refused by the schema's format, also with a
// midnight time, which pydantic takes (as it takes numbers, its timestamps).
type dayText struct{ stored.Date }

// UnmarshalJSON implements json.Unmarshaler.
func (d *dayText) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	day, err := queryDay(text)
	if err != nil {
		return errors.New("not a date")
	}
	d.Time = day
	return nil
}

// Schema implements huma.SchemaProvider.
func (dayText) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Format: "date"}
}

// positiveAmount is an amount above 0 (the field's tag) that is still above 0 in cents. Python takes one that rounds to
// 0.00 and stores 0, and its lists then fail.
type positiveAmount float64

// Resolve implements huma.ResolverWithPath.
func (a *positiveAmount) Resolve(_ huma.Context, path *huma.PathBuffer) []error {
	if v := float64(*a); v > 0 && money.Cents(v) == 0 {
		return []error{&huma.ErrorDetail{Location: path.String(), Message: "expected number > 0"}}
	}
	return nil
}

// personAmounts is {person's id: francs}, in the order it was added up.
type personAmounts struct{ finance.Amounts }

// Schema implements huma.SchemaProvider.
func (personAmounts) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: &huma.Schema{Type: huma.TypeNumber}}
}

// naiveTime is a stored time as answered by routes Python gives no zone: with the microseconds only when there are
// some.
func naiveTime(t time.Time) string { return strings.TrimSuffix(utcTime(t), "Z") }

// Deleted is the answer of a deletion that names what went.
type Deleted struct {
	Deleted string `json:"deleted"`
}

type deletedBody struct{ Body Deleted }

func deleted(id string) *deletedBody { return &deletedBody{Deleted{id}} }
