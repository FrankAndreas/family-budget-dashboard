package api

// Query parameters read as pydantic reads them: an empty one is sent and refused, and the last of a repeated one counts.
// Huma takes an empty one for not sent, so the handler reads them from the address itself. Their fields in the input
// are strings, for the API's description (describeParameter).

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
)

// rawQuery is the request's query as sent; a handler's input embeds it.
type rawQuery struct{ values url.Values }

// Resolve implements huma.Resolver.
func (r *rawQuery) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	r.values = u.Query()
	return nil
}

// last is the parameter's value (Starlette's query_params.get).
func (r rawQuery) last(name string) (string, bool) {
	all := r.values[name]
	if len(all) == 0 {
		return "", false
	}
	return all[len(all)-1], true
}

func queryRefused(name, message string) error {
	return huma.Error422UnprocessableEntity("validation failed",
		&huma.ErrorDetail{Location: "query." + name, Message: message})
}

// A whole number as pydantic takes it from a text: a sign, single underscores between digits, zeros after a point
var wholeNumber = regexp.MustCompile(`^[+-]?[0-9]+(?:_[0-9]+)*(?:\.0+)?$`)

// integer is pydantic's int of a parameter, unsent when it isn't sent. One beyond SQLite's integers, a fault in Python,
// is refused.
func (r rawQuery) integer(name string, unsent int64) (int64, error) {
	value, sent := r.last(name)
	if !sent {
		return unsent, nil
	}
	value = strings.TrimFunc(value, unicode.IsSpace)
	if wholeNumber.MatchString(value) {
		whole, _, _ := strings.Cut(strings.ReplaceAll(value, "_", ""), ".")
		if n, err := strconv.ParseInt(whole, 10, 64); err == nil {
			return n, nil
		}
	}
	return 0, queryRefused(name, "invalid integer")
}

// boolean is pydantic's bool of a parameter, false when not sent.
func (r rawQuery) boolean(name string) (bool, error) {
	value, sent := r.last(name)
	if !sent {
		return false, nil
	}
	switch strings.ToLower(value) {
	case "0", "off", "f", "false", "n", "no":
		return false, nil
	case "1", "on", "t", "true", "y", "yes":
		return true, nil
	}
	return false, queryRefused(name, "Input should be a valid boolean")
}

// describeParameter describes a parameter read from rawQuery as what it is: in the document only.
func (s *server) describeParameter(path, name string, schema *huma.Schema) {
	for _, p := range s.api.OpenAPI().Paths[path].Get.Parameters {
		if p.Name == name {
			p.Schema = schema
		}
	}
}
