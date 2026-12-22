// Package messages is messages.py: the texts for the family in German and English (catalog.go), and the refusals made
// of them. Texts with a number have two keys, <key>_one and <key>_other. German: Swiss spelling, informal "du".
//
// A text for the family goes out as an apierr.Error, never as a Huma ErrorDetail: those are answered "Invalid value".
package messages

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"strconv"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

// Args fill a text's placeholders: strings, whole numbers and stored.Date.
type Args map[string]any

// str.format's parts that the catalog uses: {{, }} and {name}
var placeholder = regexp.MustCompile(`\{\{|\}\}|\{(\w+)\}`)

// Text is the message in the language, filled in. A key that isn't there, or a placeholder without its argument, is a
// mistake in the code: a panic, which answers 500 (Python's KeyError).
func Text(lang i18n.Lang, key string, args Args) string {
	text, ok := catalog[lang][key]
	if !ok {
		panic(fmt.Sprintf("messages: no %q in %q", key, lang))
	}
	return placeholder.ReplaceAllStringFunc(text, func(found string) string {
		switch found {
		case "{{":
			return "{"
		case "}}":
			return "}"
		}
		switch v := args[found[1:len(found)-1]].(type) {
		case string:
			return v
		case int:
			return strconv.Itoa(v)
		case int64:
			return strconv.FormatInt(v, 10)
		case stored.Date: // str() of a Python date
			return v.Format("2006-01-02")
		default:
			panic(fmt.Sprintf("messages: %q has no text for %s, but a %T", key, found, v))
		}
	})
}

// Plural is the text for n of something: <key>_one for 1, else <key>_other, with n as {count}.
func Plural(lang i18n.Lang, key string, n int, args Args) string {
	with := Args{}
	maps.Copy(with, args)
	with["count"] = n
	if n == 1 {
		return Text(lang, key+"_one", with)
	}
	return Text(lang, key+"_other", with)
}

// Error is api_error: the refusal with this text in the context's language.
func Error(ctx context.Context, status int, key string, args Args) error {
	return apierr.New(status, Text(i18n.Of(ctx), key, args))
}

// Coded is CodedError: a refusal the frontend acts on, with the key as its code.
func Coded(ctx context.Context, status int, key string) error {
	return apierr.Coded(status, Text(i18n.Of(ctx), key, nil), key)
}
