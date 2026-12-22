package mail

// A header's text and a date as Python's email package reads them.

import (
	"encoding/base64"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxHeader is how much of a header is decoded: what is shown of one is far shorter, and a made-up one costs no more.
const maxHeader = 20_000

var insideWord = regexp.MustCompile(`=\?[^?]*\?[qQbB]\?.*\?=`)

// decodeHeader is a header's text as Python's unstructured header: unfolded already, encoded words decoded (also in the
// middle of a word), the blanks between two of them left out. Bytes that are no text of their charset become U+FFFD,
// but only once the whole is put together: a character split over two words is one.
func decodeHeader(v string) string {
	var out, blanks strings.Builder
	afterWord := false
	v = v[:min(len(v), maxHeader)]
	for v != "" {
		if rest := strings.TrimLeft(v, " \t"); rest != v {
			blanks.WriteString(v[:len(v)-len(rest)])
			v = rest
			continue
		}
		broken := false
		if strings.HasPrefix(v, "=?") {
			text, rest, ok := encodedWord(v)
			if ok {
				if !afterWord {
					out.WriteString(blanks.String())
				}
				blanks.Reset()
				out.WriteString(text)
				afterWord, v = true, rest
				continue
			}
			broken = true
		}
		end := strings.IndexAny(v, " \t")
		if end < 0 {
			end = len(v)
		}
		if !broken && insideWord.MatchString(v[:end]) {
			end = strings.Index(v, "=?")
		}
		out.WriteString(blanks.String())
		blanks.Reset()
		out.WriteString(v[:end])
		afterWord, v = false, v[end:]
	}
	out.WriteString(blanks.String())
	return replaceInvalid([]byte(out.String()))
}

// sameAsPython are the charsets whose words Go decodes as Python does: one byte per character or UTF-8, and the made-up
// names, whose bytes both leave as they are.
var sameAsPython = regexp.MustCompile(
	`^(us-ascii|ascii|utf-?8|iso-8859-([1-9]|1[0-6])|windows-125[0-8]|koi8-[ru]|x-unknown|unknown-8bit)$`)

// Word decodes one encoded word; false when it is none, or when Python might read another text out of it.
func Word(word string) (string, bool) {
	text, rest, ok := encodedWord(word)
	if !ok || rest != "" {
		return "", false
	}
	charset, payload, _ := strings.Cut(word[2:], "?")
	charset, _, _ = strings.Cut(charset, "*")
	// What is no base64 Python makes other bytes of
	if how, data, _ := strings.Cut(payload, "?"); strings.EqualFold(how, "b") {
		if _, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSuffix(data, "?=")); err != nil {
			return "", false
		}
	}
	return replaceInvalid([]byte(text)), sameAsPython.MatchString(strings.ToLower(charset))
}

// encodedWord reads the RFC 2047 word ("=?charset?q?text?=") at the start of v; rest is what follows it. Of UTF-8,
// ASCII and unknown charsets the text is the bytes as they are.
func encodedWord(v string) (text, rest string, ok bool) {
	word, rest, found := strings.Cut(v[2:], "?=")
	if !found {
		return "", "", false
	}
	// "=?utf-8?q?=C3...": that "?=" was the start of the text
	if len(rest) >= 2 && isHex(rest[0]) && isHex(rest[1]) {
		more, after, _ := strings.Cut(rest, "?=")
		word, rest = word+"?="+more, after
	}
	parts := strings.Split(word, "?")
	if len(parts) != 3 {
		return "", "", false
	}
	charset, _, _ := strings.Cut(parts[0], "*")
	var raw []byte
	switch strings.ToLower(parts[1]) {
	case "q":
		for i, t := 0, parts[2]; i < len(t); i++ {
			switch {
			case t[i] == '_':
				raw = append(raw, ' ')
			case t[i] == '=' && i+2 < len(t) && isHex(t[i+1]) && isHex(t[i+2]):
				raw = append(raw, hexVal(t[i+1])<<4|hexVal(t[i+2]))
				i += 2
			default:
				raw = append(raw, t[i])
			}
		}
	case "b":
		raw = decodeBase64([]byte(parts[2]))
	default:
		return "", "", false
	}
	switch strings.ToLower(charset) {
	// What isn't ASCII in an "ascii" word is read as UTF-8, as Python does
	case "us-ascii", "ascii", "utf-8", "utf8":
		return string(raw), rest, true
	}
	text, err := decodeCharset(raw, charset)
	if err != nil {
		text = string(raw)
	}
	return text, rest, true
}

var (
	dayNames   = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	monthNames = []string{
		"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec",
		"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november",
		"december",
	}
	// Offsets as they are written: -500 is five hours behind
	zones = map[string]int{
		"UT": 0, "UTC": 0, "GMT": 0, "Z": 0, "AST": -400, "ADT": -300, "EST": -500, "EDT": -400, "CST": -600,
		"CDT": -500, "MST": -700, "MDT": -600, "PST": -800, "PDT": -700,
	}
)

// Date is a Date header as Python's parsedate_to_datetime reads it, in UTC; one without a zone stays as written. false:
// Python takes it for no date.
func Date(value string) (time.Time, bool) {
	none := time.Time{}
	data := strings.Fields(value)
	if len(data) == 0 {
		return none, false
	}
	if strings.HasSuffix(data[0], ",") || slices.Contains(dayNames, strings.ToLower(data[0])) {
		data = data[1:]
	} else if i := strings.LastIndex(data[0], ","); i >= 0 {
		data[0] = data[0][i+1:]
	}
	if len(data) == 3 {
		if first := strings.Split(data[0], "-"); len(first) == 3 {
			data = append(first, data[1:]...)
		}
	}
	if len(data) == 4 {
		s := data[3]
		i := strings.Index(s, "+")
		if i == -1 {
			i = strings.Index(s, "-")
		}
		if i > 0 {
			data = append(data[:3], s[:i], s[i:])
		} else {
			data = append(data, "")
		}
	}
	if len(data) < 5 {
		return none, false
	}
	dd, mm, yy, clock, zone := data[0], strings.ToLower(data[1]), data[2], data[3], data[4]
	if dd == "" || mm == "" || yy == "" {
		return none, false
	}
	if !slices.Contains(monthNames, mm) {
		dd, mm = mm, strings.ToLower(dd)
		if !slices.Contains(monthNames, mm) {
			return none, false
		}
	}
	month := slices.Index(monthNames, mm) + 1
	if month > 12 {
		month -= 12
	}
	dd = strings.TrimSuffix(dd, ",")
	if strings.Index(yy, ":") > 0 {
		yy, clock = clock, yy
	}
	yy = strings.TrimSuffix(yy, ",")
	if yy == "" {
		return none, false
	}
	if yy[0] < '0' || yy[0] > '9' {
		yy, zone = zone, yy
	}
	clock = strings.TrimSuffix(clock, ",")
	at := strings.Split(clock, ":")
	if len(at) == 1 {
		at = strings.Split(clock, ".")
	}
	if len(at) == 2 {
		at = append(at, "0")
	}
	if len(at) != 3 {
		return none, false
	}
	var n [5]int
	for i, text := range []string{yy, dd, at[0], at[1], at[2]} {
		number, err := strconv.Atoi(text)
		if err != nil {
			return none, false
		}
		n[i] = number
	}
	year, day, hour, minute, second := n[0], n[1], n[2], n[3], n[4]
	if year < 100 {
		if year > 68 {
			year += 1900
		} else {
			year += 2000
		}
	}
	zone = strings.ToUpper(zone)
	offset, known := zones[zone]
	if !known {
		offset, _ = strconv.Atoi(zone)
	}
	sign := 1
	if offset < 0 {
		sign, offset = -1, -offset
	}
	// An offset of a day or more, or a day no month has, is none for Python's datetime
	seconds := sign * (offset/100*3600 + offset%100*60)
	if offset > 1_000_000 || seconds <= -86400 || seconds >= 86400 || year < 1 || year > 9999 ||
		hour < 0 || hour > 23 || minute < 0 || minute > 59 || second < 0 || second > 59 {
		return none, false
	}
	written := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC)
	if written.Day() != day || written.Month() != time.Month(month) {
		return none, false
	}
	utc := written.Add(-time.Duration(seconds) * time.Second)
	if utc.Year() < 1 || utc.Year() > 9999 {
		return none, false
	}
	return utc, true
}
