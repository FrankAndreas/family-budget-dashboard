package api

// Fields of request bodies that Huma's tags can't describe: names that are stripped before their length counts, and
// values where "not sent" and null differ.

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"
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
