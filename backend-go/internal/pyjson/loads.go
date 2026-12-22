package pyjson

// json.loads and the compact json.dumps a FastAPI response is written with.

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Object is a JSON object as Python's dict has it: in the order the keys came, of a key twice the last value at the
// first one's place.
type Object struct {
	Keys   []string
	Values map[string]any
}

// Set puts a member.
func (o *Object) Set(key string, value any) {
	if o.Values == nil {
		o.Values = map[string]any{}
	}
	if _, seen := o.Values[key]; !seen {
		o.Keys = append(o.Keys, key)
	}
	o.Values[key] = value
}

// Get is dict.get: nil for a key that isn't there.
func (o *Object) Get(key string) any { return o.Values[key] }

// SyntaxError is json.JSONDecodeError.
type SyntaxError struct {
	Msg  string
	Line int
}

func (e *SyntaxError) Error() string { return fmt.Sprintf("%s: line %d", e.Msg, e.Line) }

var (
	// ErrIntTooLong is the ValueError of an integer of more digits than Python reads.
	ErrIntTooLong = errors.New("an integer of too many digits")
	// ErrTooDeep is Python's RecursionError of a text nested deeper than its stack.
	ErrTooDeep = errors.New("JSON nested too deeply")
)

const (
	// maxDepth is how deep a text may be nested; Python's own limit lies between 50,000 and 100,000.
	maxDepth     = 50_000
	maxIntDigits = 4300
)

type scanner struct {
	s     string
	depth int
}

func (p *scanner) fail(at int, msg string) error {
	return &SyntaxError{Msg: msg, Line: strings.Count(p.s[:at], "\n") + 1}
}

func (p *scanner) space(at int) int {
	for at < len(p.s) && (p.s[at] == ' ' || p.s[at] == '\t' || p.s[at] == '\n' || p.s[at] == '\r') {
		at++
	}
	return at
}

func (p *scanner) is(at int, c byte) bool { return at < len(p.s) && p.s[at] == c }

// Loads is json.loads(s): nil, bool, *big.Int, float64, string, []any or *Object. A lone surrogate stays in its string
// as the three bytes UTF-8 would give it, which are no valid UTF-8.
func Loads(s string) (any, error) {
	p := &scanner{s: s}
	if strings.HasPrefix(s, "\ufeff") {
		return nil, p.fail(0, "Unexpected UTF-8 BOM (decode using utf-8-sig)")
	}
	value, end, err := p.value(p.space(0))
	if err != nil {
		return nil, err
	}
	if end = p.space(end); end != len(s) {
		return nil, p.fail(end, "Extra data")
	}
	return value, nil
}

func digit(c byte) bool { return c >= '0' && c <= '9' }

func (p *scanner) value(at int) (any, int, error) {
	rest := p.s[at:]
	for _, word := range []struct {
		text  string
		value any
	}{{"null", nil}, {"true", true}, {"false", false}, {"NaN", math.NaN()}, {"Infinity", math.Inf(1)},
		{"-Infinity", math.Inf(-1)}} {
		if strings.HasPrefix(rest, word.text) {
			return word.value, at + len(word.text), nil
		}
	}
	switch {
	case p.is(at, '"'):
		return p.text(at)
	case p.is(at, '{'), p.is(at, '['):
		if p.depth++; p.depth > maxDepth {
			return nil, 0, ErrTooDeep
		}
		defer func() { p.depth-- }()
		if p.is(at, '{') {
			return p.object(at + 1)
		}
		return p.array(at + 1)
	}
	return p.number(at)
}

func (p *scanner) number(at int) (any, int, error) {
	end := at
	if p.is(end, '-') {
		end++
	}
	switch {
	case p.is(end, '0'):
		end++
	case end < len(p.s) && digit(p.s[end]):
		for end < len(p.s) && digit(p.s[end]) {
			end++
		}
	default:
		return nil, 0, p.fail(at, "Expecting value")
	}
	whole := end
	more := func(from int) int {
		for from < len(p.s) && digit(p.s[from]) {
			from++
		}
		return from
	}
	if p.is(end, '.') {
		if to := more(end + 1); to > end+1 {
			end = to
		}
	}
	if p.is(end, 'e') || p.is(end, 'E') {
		from := end + 1
		if p.is(from, '+') || p.is(from, '-') {
			from++
		}
		if to := more(from); to > from {
			end = to
		}
	}
	text := p.s[at:end]
	if end > whole {
		// Beyond a float's range: infinite or zero, which ParseFloat gives with its error
		f, _ := strconv.ParseFloat(text, 64)
		return f, end, nil
	}
	if len(strings.TrimPrefix(text, "-")) > maxIntDigits {
		return nil, 0, ErrIntTooLong
	}
	n, _ := new(big.Int).SetString(text, 10)
	return n, end, nil
}

func (p *scanner) array(at int) (any, int, error) {
	out := []any{}
	at = p.space(at)
	if p.is(at, ']') {
		return out, at + 1, nil
	}
	for {
		value, end, err := p.value(at)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, value)
		at = p.space(end)
		if p.is(at, ']') {
			return out, at + 1, nil
		}
		if !p.is(at, ',') {
			return nil, 0, p.fail(at, "Expecting ',' delimiter")
		}
		comma := at
		at = p.space(at + 1)
		if p.is(at, ']') {
			return nil, 0, p.fail(comma, "Illegal trailing comma before end of array")
		}
	}
}

func (p *scanner) object(at int) (any, int, error) {
	out := &Object{Values: map[string]any{}}
	const name = "Expecting property name enclosed in double quotes"
	at = p.space(at)
	if p.is(at, '}') {
		return out, at + 1, nil
	}
	if !p.is(at, '"') {
		return nil, 0, p.fail(at, name)
	}
	for {
		key, end, err := p.text(at)
		if err != nil {
			return nil, 0, err
		}
		at = p.space(end)
		if !p.is(at, ':') {
			return nil, 0, p.fail(at, "Expecting ':' delimiter")
		}
		value, end, err := p.value(p.space(at + 1))
		if err != nil {
			return nil, 0, err
		}
		out.Set(key.(string), value)
		at = p.space(end)
		if p.is(at, '}') {
			return out, at + 1, nil
		}
		if !p.is(at, ',') {
			return nil, 0, p.fail(at, "Expecting ',' delimiter")
		}
		comma := at
		at = p.space(at + 1)
		if p.is(at, '}') {
			return nil, 0, p.fail(comma, "Illegal trailing comma before end of object")
		}
		if !p.is(at, '"') {
			return nil, 0, p.fail(at, name)
		}
	}
}

func (p *scanner) hex4(at int) (rune, bool) {
	if at+4 > len(p.s) {
		return 0, false
	}
	n, err := strconv.ParseUint(p.s[at:at+4], 16, 32)
	return rune(n), err == nil
}

// text reads the string that starts with the quote at at.
func (p *scanner) text(at int) (any, int, error) {
	start := at
	var out strings.Builder
	at++
	for {
		if at >= len(p.s) {
			return nil, 0, p.fail(start, "Unterminated string starting at")
		}
		c := p.s[at]
		switch {
		case c == '"':
			return out.String(), at + 1, nil
		case c < 0x20:
			return nil, 0, p.fail(at, "Invalid control character at")
		case c != '\\':
			out.WriteByte(c)
			at++
			continue
		}
		if at+1 >= len(p.s) {
			return nil, 0, p.fail(start, "Unterminated string starting at")
		}
		if i := strings.IndexByte(`"\/bfnrt`, p.s[at+1]); i >= 0 {
			out.WriteByte("\"\\/\b\f\n\r\t"[i])
			at += 2
			continue
		}
		if p.s[at+1] != 'u' {
			return nil, 0, p.fail(at, "Invalid \\escape")
		}
		r, ok := p.hex4(at + 2)
		if !ok {
			return nil, 0, p.fail(at+1, "Invalid \\uXXXX escape")
		}
		at += 6
		if r >= 0xd800 && r <= 0xdbff && p.is(at, '\\') && p.is(at+1, 'u') {
			low, ok := p.hex4(at + 2)
			if !ok {
				return nil, 0, p.fail(at+1, "Invalid \\uXXXX escape")
			}
			if low >= 0xdc00 && low <= 0xdfff {
				r = 0x10000 + (r-0xd800)<<10 + (low - 0xdc00)
				at += 6
			}
		}
		if r >= 0xd800 && r <= 0xdfff {
			out.Write([]byte{byte(0xe0 | r>>12), byte(0x80 | r>>6&0x3f), byte(0x80 | r&0x3f)})
			continue
		}
		out.WriteRune(r)
	}
}

// Repr is Python's repr() of a value Loads gives; str() of it is the same but for a string itself.
func Repr(value any) string {
	var out strings.Builder
	repr(&out, value)
	return out.String()
}

func repr(out *strings.Builder, value any) {
	switch v := value.(type) {
	case nil:
		out.WriteString("None")
	case bool:
		if v {
			out.WriteString("True")
		} else {
			out.WriteString("False")
		}
	case *big.Int:
		out.WriteString(v.String())
	case float64:
		out.WriteString(floatRepr(v))
	case string:
		reprText(out, v)
	case []any:
		out.WriteByte('[')
		for i, one := range v {
			if i > 0 {
				out.WriteString(", ")
			}
			repr(out, one)
		}
		out.WriteByte(']')
	case *Object:
		out.WriteByte('{')
		for i, key := range v.Keys {
			if i > 0 {
				out.WriteString(", ")
			}
			reprText(out, key)
			out.WriteString(": ")
			repr(out, v.Values[key])
		}
		out.WriteByte('}')
	}
}

// floatRepr is repr() of a float.
func floatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	if a := math.Abs(f); a != 0 && (a < 1e-4 || a >= 1e16) {
		return strconv.FormatFloat(f, 'e', -1, 64)
	}
	text := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}

func reprText(out *strings.Builder, s string) {
	quote := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = '"'
	}
	out.WriteByte(quote)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			// A lone surrogate
			if i+2 < len(s) && s[i] == 0xed {
				fmt.Fprintf(out, `\u%04x`, 0xd000|int(s[i+1]&0x3f)<<6|int(s[i+2]&0x3f))
				i += 3
				continue
			}
		}
		i += size
		switch {
		case r == rune(quote) || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case unicode.IsPrint(r):
			out.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(out, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(out, `\u%04x`, r)
		default:
			fmt.Fprintf(out, `\U%08x`, r)
		}
	}
	out.WriteByte(quote)
}

// Compact writes a value as a FastAPI response does: json.dumps without ASCII escapes and without blanks. Of nil,
// bool, int, string, []string, []any and *Object.
func Compact(value any) []byte {
	var out strings.Builder
	compact(&out, value)
	return []byte(out.String())
}

func compactText(out *strings.Builder, s string) {
	out.WriteByte('"')
	for i := range len(s) {
		switch c := s[i]; {
		case c == '"' || c == '\\':
			out.WriteByte('\\')
			out.WriteByte(c)
		case c == '\n':
			out.WriteString(`\n`)
		case c == '\r':
			out.WriteString(`\r`)
		case c == '\t':
			out.WriteString(`\t`)
		case c == '\b':
			out.WriteString(`\b`)
		case c == '\f':
			out.WriteString(`\f`)
		case c < 0x20:
			fmt.Fprintf(out, `\u%04x`, c)
		default:
			out.WriteByte(c)
		}
	}
	out.WriteByte('"')
}

func compact(out *strings.Builder, value any) {
	list := func(n int, one func(int)) {
		out.WriteByte('[')
		for i := range n {
			if i > 0 {
				out.WriteByte(',')
			}
			one(i)
		}
		out.WriteByte(']')
	}
	switch v := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case int:
		out.WriteString(strconv.Itoa(v))
	case string:
		compactText(out, v)
	case []string:
		list(len(v), func(i int) { compactText(out, v[i]) })
	case []any:
		list(len(v), func(i int) { compact(out, v[i]) })
	case *Object:
		out.WriteByte('{')
		for i, key := range v.Keys {
			if i > 0 {
				out.WriteByte(',')
			}
			compactText(out, key)
			out.WriteByte(':')
			compact(out, v.Values[key])
		}
		out.WriteByte('}')
	}
}

// Truthy is bool() of a JSON value.
func Truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case *big.Int:
		return v.Sign() != 0
	case float64:
		return v != 0
	case string:
		return v != ""
	case []any:
		return len(v) > 0
	case *Object:
		return len(v.Keys) > 0
	}
	return true
}
