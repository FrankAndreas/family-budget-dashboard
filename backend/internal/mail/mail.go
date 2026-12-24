// Package mail reads a mail as Python's email package (policy.default) and receipt_files.py read it: headers (folded,
// with encoded words), nested parts, transfer encodings, charsets, the body's text, attachments, and HTML as text.
// It reads leniently: a broken mail gives what can be made of it, never a panic. Nothing is decoded until asked for.
package mail

import (
	"bytes"
	"encoding/base64"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/unicode"
)

// maxDepth is how deep parts nest, and maxParts how many there are: a mail made to be expensive is read this far and
// no further.
const (
	maxDepth = 50
	maxParts = 1000
)

type header struct{ name, value string }

type params map[string]string

// Part is one MIME entity: a mail, or a part of one.
type Part struct {
	headers  []header
	body     []byte
	children []*Part
	// kind is the lower-case content type, params its parameters
	kind   string
	params params
}

// Parse reads a mail.
func Parse(raw []byte) *Part {
	left := maxParts
	return parse(raw, 0, "text/plain", &left)
}

// ParseHeaders reads a mail's own headers and none of its parts.
func ParseHeaders(raw []byte) *Part {
	left := maxParts
	return parse(raw, maxDepth, "text/plain", &left)
}

// Header is the first header of this name, its encoded words decoded; "" for none.
func (p *Part) Header(name string) string {
	v, ok := p.get(name)
	if !ok {
		return ""
	}
	return decodeHeader(v)
}

// Values are all headers of this name as they stand, unfolded and not decoded.
func (p *Part) Values(name string) []string {
	var out []string
	for _, h := range p.headers {
		if strings.EqualFold(h.name, name) {
			out = append(out, h.value)
		}
	}
	return out
}

// ContentType is the part's type, "maintype/subtype" in lower case (get_content_type).
func (p *Part) ContentType() string { return p.kind }

// Multipart says whether the part was read as one of several parts.
func (p *Part) Multipart() bool { return p.children != nil }

func (p *Part) get(name string) (string, bool) {
	for _, h := range p.headers {
		if strings.EqualFold(h.name, name) {
			return h.value, true
		}
	}
	return "", false
}

// parse reads a message or a part; kind is its type when it names none.
func parse(raw []byte, depth int, kind string, left *int) *Part {
	p := &Part{}
	*left--
	rest := raw
	// Folded lines are collected and joined once: a header of many short lines costs no more than one long line
	var folded []string
	// open: the line before belongs to a header, which this one may continue
	open := false
	finish := func() {
		if len(folded) > 0 {
			p.headers[len(p.headers)-1].value += strings.Join(folded, "")
			folded = folded[:0]
		}
	}
	for len(rest) > 0 {
		line, after := nextLine(rest)
		trimmed := bytes.TrimRight(line, "\r\n")
		if len(trimmed) == 0 {
			rest = after
			break
		}
		if trimmed[0] == ' ' || trimmed[0] == '\t' {
			// Before the first header, and after a line that is left out, it continues nothing and is left out too
			if open {
				folded = append(folded, string(trimmed))
			}
			rest = after
			continue
		}
		open = false
		// A mailbox's envelope line is no header
		if bytes.HasPrefix(trimmed, []byte("From ")) {
			rest = after
			continue
		}
		colon := bytes.IndexByte(trimmed, ':')
		if colon < 0 || !headerName(trimmed[:colon]) {
			// Not a header: the body starts here
			break
		}
		// A line without a name is left out
		if colon > 0 {
			finish()
			p.headers = append(p.headers, header{string(trimmed[:colon]), strings.TrimLeft(string(trimmed[colon+1:]), " \t")})
			open = true
		}
		rest = after
	}
	finish()
	p.body = rest
	p.kind, p.params = kind, params{}
	if v, ok := p.get("Content-Type"); ok {
		named, ps := parseParams(v)
		named = strings.ToLower(strings.TrimSpace(named))
		p.params, p.kind = ps, "text/plain"
		if strings.Count(named, "/") == 1 && !strings.HasPrefix(named, "/") && !strings.HasSuffix(named, "/") {
			p.kind = named
		}
	}
	if depth >= maxDepth || *left <= 0 {
		return p
	}
	switch {
	case strings.HasPrefix(p.kind, "multipart/"):
		if boundary := p.params["boundary"]; boundary != "" {
			inside := "text/plain"
			if p.kind == "multipart/digest" {
				inside = "message/rfc822"
			}
			p.children = split(p.body, boundary, depth, inside, left)
		}
	case p.kind == "message/rfc822":
		p.children = []*Part{parse(p.body, depth+1, "text/plain", left)}
	}
	return p
}

// headerName: printable ASCII without blanks, as Python's parser takes it.
func headerName(name []byte) bool {
	return !slices.ContainsFunc(name, func(c byte) bool { return c < 0x21 || c > 0x7e })
}

// nextLine splits after the first line end: CR LF, LF or a CR alone (Python's universal newlines).
func nextLine(b []byte) (line, rest []byte) {
	i := bytes.IndexAny(b, "\r\n")
	if i < 0 {
		return b, nil
	}
	if b[i] == '\r' && i+1 < len(b) && b[i+1] == '\n' {
		i++
	}
	return b[:i+1], b[i+1:]
}

// split cuts a multipart's body at its delimiter lines. The line ending before a delimiter belongs to it. Text after the
// closing delimiter is ignored; without one the last part runs to the end. nil: no delimiter at all, so the part is not
// one of several.
func split(body []byte, boundary string, depth int, kind string, left *int) []*Part {
	open, shut := "--"+boundary, "--"+boundary+"--"
	var children []*Part
	start := -1
	flush := func(end int) {
		if start < 0 || *left <= 0 {
			return
		}
		chunk := body[start:end]
		// Drop the line ending that belongs to the delimiter
		chunk = bytes.TrimSuffix(bytes.TrimSuffix(chunk, []byte("\n")), []byte("\r"))
		children = append(children, parse(chunk, depth+1, kind, left))
	}
	for offset := 0; offset < len(body); {
		line, _ := nextLine(body[offset:])
		next := offset + len(line)
		if !bytes.HasPrefix(line, []byte("--")) {
			offset = next
			continue
		}
		switch strings.TrimRight(string(line), " \t\r\n") {
		case shut:
			flush(offset)
			return children
		case open:
			flush(offset)
			start = next
		}
		offset = next
	}
	flush(len(body))
	return children
}

// parseParams reads "value; k=v; k2="v 2"" into the value and its parameters (keys in lower case), with RFC 2231 values
// (name*=utf-8”%C3%A4, name*0=..., name*1=...) put together.
func parseParams(s string) (string, params) {
	fields := splitQuoted(s, ';')
	out := params{}
	// pieces of a value split over parameters (name*0, name*1*, ...), by name and index
	type piece struct {
		value    string
		extended bool
	}
	continued := map[string]map[int]piece{}
	var order []string
	for _, f := range fields[1:] {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		// As Python: a charset in single quotes of its own is none
		if k == "charset" && !strings.HasPrefix(v, `"`) && strings.Contains(v, "'") {
			continue
		}
		v = unquote(v)
		name, rest, star := strings.Cut(k, "*")
		switch {
		case !star:
			out[k] = v
		case rest == "":
			out[name] = extendedValue(v, true)
		default:
			index, isExtended := strings.CutSuffix(rest, "*")
			n, err := strconv.Atoi(index)
			if err != nil || n < 0 {
				continue
			}
			if continued[name] == nil {
				continued[name] = map[int]piece{}
				order = append(order, name)
			}
			continued[name][n] = piece{v, isExtended}
		}
	}
	for _, name := range order {
		var sb strings.Builder
		for n := 0; ; n++ {
			p, found := continued[name][n]
			if !found {
				break
			}
			if p.extended {
				sb.WriteString(extendedValue(p.value, n == 0))
			} else {
				sb.WriteString(p.value)
			}
		}
		if _, set := out[name]; !set {
			out[name] = sb.String()
		}
	}
	return strings.TrimSpace(fields[0]), out
}

// extendedValue is an RFC 2231 value: percent-encoded, the first piece with charset'language' before it.
func extendedValue(v string, first bool) string {
	charset := "utf-8"
	if first {
		if parts := strings.SplitN(v, "'", 3); len(parts) == 3 {
			if parts[0] != "" {
				charset = parts[0]
			}
			v = parts[2]
		}
	}
	var raw []byte
	for i := 0; i < len(v); i++ {
		if v[i] == '%' && i+2 < len(v) && isHex(v[i+1]) && isHex(v[i+2]) {
			raw = append(raw, hexVal(v[i+1])<<4|hexVal(v[i+2]))
			i += 2
			continue
		}
		raw = append(raw, v[i])
	}
	text, err := decodeCharset(raw, charset)
	if err != nil {
		return strings.ToValidUTF8(string(raw), "\uFFFD")
	}
	return text
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexVal(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	}
	return c - '0'
}

// splitQuoted splits at sep outside quotes.
func splitQuoted(s string, sep byte) []string {
	var out []string
	start, quoted := 0, false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && quoted:
			i++
		case s[i] == '"':
			quoted = !quoted
		case s[i] == sep && !quoted:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		v = v[1 : len(v)-1]
		var sb strings.Builder
		for i := 0; i < len(v); i++ {
			if v[i] == '\\' && i+1 < len(v) {
				i++
			}
			sb.WriteByte(v[i])
		}
		return sb.String()
	}
	return v
}

// disposition is get_content_disposition: the value before the ";", in lower case.
func (p *Part) disposition() string {
	v, ok := p.get("Content-Disposition")
	if !ok {
		return ""
	}
	value, _ := parseParams(v)
	return strings.ToLower(value)
}

// Attached says whether the part is an attachment (Content-Disposition: attachment).
func (p *Part) Attached() bool { return p.disposition() == "attachment" }

// Filename is the part's file name, "" for none.
func (p *Part) Filename() string {
	if v, ok := p.get("Content-Disposition"); ok {
		// An empty one counts too: the Content-Type's name is only asked without a filename
		_, ps := parseParams(v)
		if name, named := ps["filename"]; named {
			return decodeHeader(name)
		}
	}
	return decodeHeader(p.params["name"])
}

// Walk is the part and everything inside it, parents first, also what is inside an attached mail (walk).
func (p *Part) Walk() []*Part {
	out := []*Part{p}
	for _, c := range p.children {
		out = append(out, c.Walk()...)
	}
	return out
}

// Body is get_body(preferencelist=(subtype,)): the first text part of this kind that is the mail's text, not an
// attachment; of a multipart/related only its start part is looked into. nil for none.
func (p *Part) Body(subtype string) *Part {
	if p.Attached() {
		return nil
	}
	maintype, sub, _ := strings.Cut(p.kind, "/")
	switch {
	case maintype == "text":
		if sub == subtype {
			return p
		}
		return nil
	case maintype != "multipart" || len(p.children) == 0:
		return nil
	}
	children := p.children
	if sub == "related" {
		start := children[0]
		if wanted := p.params["start"]; wanted != "" {
			if i := slices.IndexFunc(children, func(c *Part) bool {
				id, _ := c.get("Content-ID")
				return strings.TrimSpace(id) == wanted
			}); i >= 0 {
				start = children[i]
			}
		}
		children = []*Part{start}
	}
	for _, child := range children {
		if found := child.Body(subtype); found != nil {
			return found
		}
	}
	return nil
}

// Payload is the part's body with its transfer encoding undone (get_payload(decode=True)); of a part made of parts, nil.
func (p *Part) Payload() []byte {
	if p.children != nil {
		return nil
	}
	enc, _ := p.get("Content-Transfer-Encoding")
	switch strings.ToLower(strings.TrimSpace(enc)) {
	case "base64":
		return decodeBase64(p.body)
	case "quoted-printable":
		return decodeQP(p.body)
	}
	return p.body
}

// Text is a text part decoded (get_content): its charset, us-ascii without one. An unknown charset is an error.
func (p *Part) Text() (string, error) {
	charset, named := p.params["charset"]
	if !named {
		charset = "us-ascii"
	}
	return decodeCharset(p.Payload(), charset)
}

// decodeBase64 reads what of it is base64: other bytes are skipped, missing padding does no harm.
func decodeBase64(b []byte) []byte {
	clean := make([]byte, 0, len(b))
	for _, c := range b {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' {
			clean = append(clean, c)
		} else if c == '=' && len(clean)%4 >= 2 {
			break
		}
	}
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	out := make([]byte, base64.RawStdEncoding.DecodedLen(len(clean)))
	n, _ := base64.RawStdEncoding.Decode(out, clean)
	return out[:n]
}

// decodeQP is binascii.a2b_qp, which Python reads quoted-printable with.
func decodeQP(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		if b[i] != '=' {
			out = append(out, b[i])
			i++
			continue
		}
		i++
		if i >= len(b) {
			break
		}
		switch {
		case b[i] == '\n' || b[i] == '\r': // a soft line break: the rest of the line is left out
			for i < len(b) && b[i] != '\n' {
				i++
			}
			i++
		case b[i] == '=': // as broken writers meant it: one "="
			out = append(out, '=')
			i++
		case i+1 < len(b) && isHex(b[i]) && isHex(b[i+1]):
			out = append(out, hexVal(b[i])<<4|hexVal(b[i+1]))
			i += 2
		default:
			out = append(out, '=')
		}
	}
	return out
}

var errCharset = errors.New("mail: unknown charset")

// decodeCharset reads bytes in a charset as Python's decode(charset, errors="replace") does.
func decodeCharset(b []byte, charset string) (string, error) {
	// Python's codec names leave out punctuation around them ("'utf-8'"). UTF-7 is not read: the mail is refused.
	name := strings.ReplaceAll(strings.Trim(strings.ToLower(strings.TrimSpace(charset)), "'"), "_", "-")
	switch name {
	case "us-ascii", "ascii", "ansi-x3.4-1968", "646":
		var sb strings.Builder
		for _, c := range b {
			if c < 0x80 {
				sb.WriteByte(c)
			} else {
				sb.WriteRune(utf8.RuneError)
			}
		}
		return sb.String(), nil
	case "utf-8", "utf8":
		return replaceInvalid(b), nil
	}
	var e encoding.Encoding
	switch name {
	case "latin9":
		e = charmap.ISO8859_15
	case "cp850", "850", "ibm850":
		e = charmap.CodePage850
	case "cp437", "437", "ibm437":
		e = charmap.CodePage437
	case "utf-16", "utf16":
		// The byte order mark says which end comes first, and is no part of the text
		e = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
	case "iso-8859-1", "iso8859-1", "latin-1", "latin1", "l1", "8859":
		// Not htmlindex's: browsers read these as windows-1252
		e = charmap.ISO8859_1
	default:
		found, err := htmlindex.Get(name)
		if err != nil {
			return "", errCharset
		}
		e = found
	}
	text, err := e.NewDecoder().Bytes(b)
	if err != nil {
		return "", err
	}
	return string(text), nil
}

// replaceInvalid is Python's errors="replace" for UTF-8: one U+FFFD for each longest start of a character that is
// broken off, and one for every other wrong byte.
func replaceInvalid(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r != utf8.RuneError || size != 1 {
			sb.WriteRune(r)
			i += size
			continue
		}
		sb.WriteRune(utf8.RuneError)
		i += brokenStart(b[i:])
	}
	return sb.String()
}

// brokenStart is how many bytes at the start of b could begin a character (b begins with none that is whole).
func brokenStart(b []byte) int {
	first, low, high, length := b[0], byte(0x80), byte(0xbf), 0
	switch {
	case first >= 0xc2 && first <= 0xdf:
		length = 2
	case first >= 0xe0 && first <= 0xef:
		length = 3
		if first == 0xe0 {
			low = 0xa0
		} else if first == 0xed {
			high = 0x9f
		}
	case first >= 0xf0 && first <= 0xf4:
		length = 4
		if first == 0xf0 {
			low = 0x90
		} else if first == 0xf4 {
			high = 0x8f
		}
	}
	n := 1
	for n < length && n < len(b) && b[n] >= low && b[n] <= high {
		n, low, high = n+1, 0x80, 0xbf
	}
	return n
}
