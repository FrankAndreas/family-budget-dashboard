package stored

import (
	"bytes"
	"database/sql/driver"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// JSON is a JSON column holding a T. It is written as SQLAlchemy's JSON type writes it, with Python's json.dumps
// defaults: ", " and ": " as separators, every non-ASCII character escaped as \uXXXX, floats as Python prints them
// (2.0, 1e-05). NULL reads as T's zero value.
//
// SQLAlchemy writes Python's None in such a column as the text "null" (a nil pointer here), not as SQL NULL.
//
// Python writes a dict's keys in the order the code built it, so objects are written in the order of a struct's
// fields: declare them in Python's key order. A Go map has no order and is refused (an error from Value), also
// inside a value; a json.Marshaler's text keeps its own order.
type JSON[T any] struct{ V T }

// Scan implements sql.Scanner.
func (j *JSON[T]) Scan(src any) error {
	var raw []byte
	switch v := src.(type) {
	case nil:
		var zero T
		j.V = zero
		return nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return fmt.Errorf("stored.JSON: cannot scan %T", src)
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("stored.JSON: %w", err)
	}
	j.V = v
	return nil
}

// Value implements driver.Valuer.
func (j JSON[T]) Value() (driver.Value, error) {
	text, err := Dumps(j.V)
	if err != nil {
		return nil, err
	}
	return text, nil
}

// Dumps is Python's json.dumps(v) of v.
func Dumps(v any) (string, error) {
	var out strings.Builder
	if err := dump(&out, reflect.ValueOf(v)); err != nil {
		return "", fmt.Errorf("stored.JSON: %w", err)
	}
	return out.String(), nil
}

var (
	marshalerType     = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

func dump(out *strings.Builder, v reflect.Value) error {
	if !v.IsValid() {
		out.WriteString("null")
		return nil
	}
	if v.Type().Implements(marshalerType) && !(v.Kind() == reflect.Pointer && v.IsNil()) {
		raw, err := v.Interface().(json.Marshaler).MarshalJSON()
		if err != nil {
			return err
		}
		return reformat(out, raw)
	}
	if v.Type().Implements(textMarshalerType) && !(v.Kind() == reflect.Pointer && v.IsNil()) {
		text, err := v.Interface().(encoding.TextMarshaler).MarshalText()
		if err != nil {
			return err
		}
		dumpString(out, string(text))
		return nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			out.WriteString("null")
			return nil
		}
		return dump(out, v.Elem())
	case reflect.Bool:
		out.WriteString(strconv.FormatBool(v.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		out.WriteString(strconv.FormatInt(v.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		out.WriteString(strconv.FormatUint(v.Uint(), 10))
	case reflect.Float32:
		out.WriteString(Float(v.Float(), 32))
	case reflect.Float64:
		out.WriteString(Float(v.Float(), 64))
	case reflect.String:
		dumpString(out, v.String())
	case reflect.Slice:
		// A nil slice is the empty list, as Python writes it ("[]", never null): a column that may be NULL is a
		// pointer or sql.Null
		if v.IsNil() {
			out.WriteString("[]")
			return nil
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return errors.New("a byte slice is no JSON value here")
		}
		return dumpList(out, v)
	case reflect.Array:
		return dumpList(out, v)
	case reflect.Map:
		return dumpMap(out, v)
	case reflect.Struct:
		return dumpStruct(out, v)
	default:
		return fmt.Errorf("cannot write a %s", v.Type())
	}
	return nil
}

func dumpList(out *strings.Builder, v reflect.Value) error {
	out.WriteByte('[')
	for i := range v.Len() {
		if i > 0 {
			out.WriteString(", ")
		}
		if err := dump(out, v.Index(i)); err != nil {
			return err
		}
	}
	out.WriteByte(']')
	return nil
}

func dumpMap(out *strings.Builder, v reflect.Value) error {
	if v.IsNil() {
		out.WriteString("null")
		return nil
	}
	return fmt.Errorf("a %s has no key order: use a struct whose fields are in Python's key order", v.Type())
}

func dumpStruct(out *strings.Builder, v reflect.Value) error {
	out.WriteByte('{')
	first := true
	var walk func(v reflect.Value) error
	walk = func(v reflect.Value) error {
		t := v.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			tag := field.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			if field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct {
				if err := walk(v.Field(i)); err != nil {
					return err
				}
				continue
			}
			if !field.IsExported() {
				continue
			}
			if name == "" {
				name = field.Name
			}
			fv := v.Field(i)
			if strings.Contains(","+opts+",", ",omitempty,") && fv.IsZero() {
				continue
			}
			if !first {
				out.WriteString(", ")
			}
			first = false
			dumpString(out, name)
			out.WriteString(": ")
			if err := dump(out, fv); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(v); err != nil {
		return err
	}
	out.WriteByte('}')
	return nil
}

// reformat writes JSON text a Marshaler made in Python's layout, keys in the order they have.
func reformat(out *strings.Builder, raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return reformatValue(out, dec)
}

func reformatValue(out *strings.Builder, dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch v := tok.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case string:
		dumpString(out, v)
	case json.Number:
		text := v.String()
		if strings.ContainsAny(text, ".eE") {
			f, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return err
			}
			out.WriteString(Float(f, 64))
		} else {
			out.WriteString(text)
		}
	case json.Delim:
		closing, key := byte(']'), false
		if v == '{' {
			closing, key = '}', true
		}
		out.WriteByte(byte(v))
		for first := true; dec.More(); first = false {
			if !first {
				out.WriteString(", ")
			}
			if key {
				name, err := dec.Token()
				if err != nil {
					return err
				}
				dumpString(out, name.(string))
				out.WriteString(": ")
			}
			if err := reformatValue(out, dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
		out.WriteByte(closing)
	}
	return nil
}

const hex = "0123456789abcdef"

// dumpString writes s as json.dumps does with ensure_ascii: quotes, backslash and control characters escaped, every
// other non-ASCII character as \uXXXX (a surrogate pair above U+FFFF).
func dumpString(out *strings.Builder, s string) {
	out.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == '"':
			out.WriteString(`\"`)
		case r == '\\':
			out.WriteString(`\\`)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\b':
			out.WriteString(`\b`)
		case r == '\f':
			out.WriteString(`\f`)
		case r < 0x20 || r > 0x7e: // also DEL: Python escapes whatever is not " " to "~"
			if r >= 0x10000 {
				r -= 0x10000
				escape(out, 0xd800+(r>>10))
				escape(out, 0xdc00+(r&0x3ff))
			} else {
				escape(out, r)
			}
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
}

func escape(out *strings.Builder, r rune) {
	out.WriteString(`\u`)
	out.WriteByte(hex[r>>12&0xf])
	out.WriteByte(hex[r>>8&0xf])
	out.WriteByte(hex[r>>4&0xf])
	out.WriteByte(hex[r&0xf])
}

// Float is Python's repr() of a float (bitSize 32: of the float32's shortest text): the shortest text that reads back
// the same, in positional form for 1e-4 <= |f| < 1e16 (always with a ".0" or fraction), else as 1e-05 or 1.5e+16.
// NaN and the infinities are what json.dumps writes.
func Float(f float64, bitSize int) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	text := strconv.FormatFloat(f, 'e', -1, bitSize) // d.ddde+XX
	sign := ""
	if text[0] == '-' {
		sign, text = "-", text[1:]
	}
	mantissa, exp, _ := strings.Cut(text, "e")
	e, _ := strconv.Atoi(exp)
	digits := strings.Replace(mantissa, ".", "", 1)
	if e < -4 || e >= 16 {
		out := digits[:1]
		if len(digits) > 1 {
			out += "." + digits[1:]
		}
		return fmt.Sprintf("%s%se%+03d", sign, out, e)
	}
	switch {
	case e < 0:
		return sign + "0." + strings.Repeat("0", -e-1) + digits
	case len(digits) <= e+1:
		return sign + digits + strings.Repeat("0", e+1-len(digits)) + ".0"
	default:
		return sign + digits[:e+1] + "." + digits[e+1:]
	}
}
