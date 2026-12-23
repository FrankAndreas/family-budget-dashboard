package api

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
)

// strictBodies are the schemas of the bodies that take no other key (pydantic's extra="forbid"): their unknown keys are
// a 422.
var strictBodies = []string{"StartView", "UserUpdate"}

// unknownKey stands for every key a strict body doesn't have, so that Huma refuses it: Huma takes "Start_View" for
// "start_view", and its answer names the key.
const unknownKey = "?"

// onlyKnownKeys is for the whole API: it drops every key of a JSON body that isn't exactly a property's name, before
// the body is validated and decoded, so both see the same. Python ignores such keys, and so does this backend. Go's JSON
// would take "Name" for "name" (and "ſ" for "s"), and Huma refuses unknown and repeated keys.
//
// A body that isn't said to be JSON, or isn't UTF-8, counts as none, and so is a 422. Python too answers 422 to one that
// isn't said to be JSON, but 400 to one that isn't UTF-8. Huma would take one without a type for JSON, and Go's JSON puts
// other characters in place of what isn't UTF-8.
func (s *server) onlyKnownKeys(ctx huma.Context, next func(huma.Context)) {
	if schema := bodySchema(ctx.Operation()); schema != nil {
		r, _ := humago.Unwrap(ctx)
		isJSON := saysJSON(r.Header.Get("Content-Type"))
		// Else Huma's answer is a 415
		r.Header.Set("Content-Type", "application/json")
		r.Body = &knownKeysBody{
			ReadCloser: r.Body,
			limit:      ctx.Operation().MaxBodyBytes,
			clean: func(body []byte) []byte {
				if !isJSON || !utf8.Valid(body) {
					return nil
				}
				return knownKeys(s.api.OpenAPI().Components.Schemas, schema, body)
			},
		}
	}
	next(ctx)
}

// saysJSON tells whether this Content-Type is JSON: application/json or application/<any>+json, as FastAPI has it.
func saysJSON(contentType string) bool {
	// A type with one parameter that can't be read is still that type. With one named twice, with two values, it is
	// none here (so a 422), where Python took it
	kind, _, _ := mime.ParseMediaType(contentType)
	return kind == "application/json" || strings.HasPrefix(kind, "application/") && strings.HasSuffix(kind, "+json")
}

// bodySchema is what an operation's JSON body must be, nil if it takes none.
func bodySchema(op *huma.Operation) *huma.Schema {
	if op.RequestBody == nil || op.RequestBody.Content["application/json"] == nil {
		return nil
	}
	return op.RequestBody.Content["application/json"].Schema
}

// knownKeysBody is a request's body after clean. Nothing is read before Huma does, so its time limit counts, and the
// guards still answer first.
type knownKeysBody struct {
	io.ReadCloser
	limit int64 // Huma's, none if not above 0
	clean func([]byte) []byte
	out   io.Reader
}

func (b *knownKeysBody) Read(p []byte) (int, error) {
	if b.out == nil {
		src := io.Reader(b.ReadCloser)
		if b.limit > 0 {
			src = io.LimitReader(src, b.limit+1)
		}
		body, err := io.ReadAll(src)
		switch {
		case err != nil:
			b.out = io.MultiReader(bytes.NewReader(body), failing{err})
		case b.limit > 0 && int64(len(body)) > b.limit:
			// Huma's to refuse: as it came
			b.out = io.MultiReader(bytes.NewReader(body), b.ReadCloser)
		default:
			b.out = bytes.NewReader(b.clean(body))
		}
	}
	return b.out.Read(p)
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

// knownKeys is the body with only the keys its schema has, at every depth; of one sent twice the last counts. What is no
// JSON, or not of the schema's kind, stays as it is, for the validation to refuse.
func knownKeys(registry huma.Registry, schema *huma.Schema, body []byte) []byte {
	if !json.Valid(body) {
		return body
	}
	return keepKnown(registry, schema, bytes.TrimSpace(body))
}

func keepKnown(registry huma.Registry, schema *huma.Schema, value json.RawMessage) json.RawMessage {
	for schema != nil && schema.Ref != "" {
		schema = registry.SchemaFromRef(schema.Ref)
	}
	if schema == nil || len(value) == 0 {
		return value
	}
	switch {
	case value[0] == '{' && schema.Type == huma.TypeObject:
		// In the order they came (Python's dicts keep theirs), of a key sent twice the last value at the first's place
		members, ok := pyjson.Members(value)
		if !ok {
			return value
		}
		// As long as the body: one allocation, not doubling copies
		out := append(make([]byte, 0, len(value)+2), '{')
		others, _ := schema.AdditionalProperties.(*huma.Schema)
		// false is left only on the strict bodies (allowUnknownProperties)
		takes, said := schema.AdditionalProperties.(bool)
		strict := said && !takes
		for _, member := range members {
			property, ok := schema.Properties[member.Key]
			switch {
			case !ok && strict:
				member.Key = unknownKey
			case !ok && others == nil:
				continue
			case !ok:
				// A map: any key is one
				property = others
			}
			if len(out) > 1 {
				out = append(out, ',')
			}
			key, err := json.Marshal(member.Key)
			if err != nil {
				return value
			}
			out = append(append(out, key...), ':')
			out = append(out, keepKnown(registry, property, member.Value)...)
		}
		return append(out, '}')
	case value[0] == '[' && schema.Type == huma.TypeArray:
		var items []json.RawMessage
		if json.Unmarshal(value, &items) != nil {
			return value
		}
		out := []byte{'['}
		for i, item := range items {
			if i > 0 {
				out = append(out, ',')
			}
			out = append(out, keepKnown(registry, schema.Items, item)...)
		}
		return append(out, ']')
	}
	return value
}
