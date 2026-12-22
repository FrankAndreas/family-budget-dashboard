package inbox

// What is read of a mail on arrival (inbox.py's summary): its headers and the names of its attachments. Nothing is
// decoded beyond them.

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/mail"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Summary is a mail as the inbox lists it.
type Summary struct {
	// From are the addresses of the From headers, in lower case
	From    []string
	Subject string
	// Sent is the Date header in UTC, nil if it is none
	Sent            *time.Time
	MessageID       string
	AttachmentNames []string
}

const (
	maxText = 300
	maxName = 200
	// maxAddresses is the longest From header read: no sender's is longer, and anyone can send a mail
	maxAddresses = 10_000
	// maxWord is the longest encoded word in a name; RFC 2047 allows 75 characters
	maxWord = 1000
)

// clean is a text the database can store: what couldn't be read becomes "?".
func clean(text string, limit int) string {
	return pytext.Cut(pytext.Strip(strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\uFFFD", "?")), limit)
}

// Summarize reads the mail's headers and attachment names.
func Summarize(raw []byte) Summary {
	message := mail.Parse(raw)
	header := func(name string) string { return clean(message.Header(name), maxText) }
	out := Summary{From: senders(message.Values("From")), Subject: header("Subject"), AttachmentNames: []string{}}
	if out.Subject == "" {
		out.Subject = "?"
	}
	if sent, ok := mail.Date(header("Date")); ok {
		out.Sent = &sent
	}
	for _, part := range message.Walk() {
		if name := part.Filename(); name != "" {
			out.AttachmentNames = append(out.AttachmentNames, clean(name, maxName))
		}
	}
	out.MessageID = header("Message-ID")
	if out.MessageID == "" {
		sum := sha256.Sum256(raw)
		out.MessageID = "sha256:" + hex.EncodeToString(sum[:])
	}
	return out
}

// token is a piece of an address header: a word (atom, quoted text or encoded word), or one of the signs that part them.
type token struct {
	sign  byte // 0 for a word
	text  string
	plain bool // a word that may be part of an address
	// coded: an encoded word, which Python reads wherever it stands
	coded bool
	// blank: something stands between this token and the one before
	blank bool
}

var encodedWord = regexp.MustCompile(`^=\?[^?\s]*\?[qQbB]\?[^?\s]*(?: [^?\s]*)*\?=`)

const signs = `<>@,:;[]\`

// tokens cuts an address header; false for one that can't be read (an open quote or comment, a control character).
func tokens(value string) (out []token, ok bool) {
	blank := false
	for i := 0; i < len(value); {
		c := value[i]
		switch {
		case c == ' ' || c == '\t':
			i, blank = i+1, true
			continue
		case c < 0x20 || c == 0x7f:
			return nil, false
		case c == '(':
			depth := 0
			for ; i < len(value); i++ {
				switch value[i] {
				case '\\':
					i++
				case '(':
					depth++
				case ')':
					depth--
				}
				if depth == 0 {
					break
				}
			}
			if depth != 0 || i >= len(value) {
				return nil, false
			}
			i, blank = i+1, true
			continue
		case c == ')':
			return nil, false
		case c == '"':
			end := i + 1
			for ; end < len(value) && value[end] != '"'; end++ {
				if value[end] == '\\' {
					end++
				}
			}
			if end >= len(value) {
				return nil, false
			}
			out = append(out, token{text: value[i+1 : end], blank: blank})
			i = end + 1
		case strings.IndexByte(signs, c) >= 0:
			out = append(out, token{sign: c, blank: blank})
			i++
		default:
			if word := encodedWord.FindString(value[i:min(len(value), i+maxWord)]); word != "" {
				out = append(out, token{coded: true, blank: blank})
				i += len(word)
				break
			}
			end := i
			for end < len(value) && value[end] > 0x20 && value[end] != 0x7f && value[end] != '"' && value[end] != '(' &&
				value[end] != ')' && strings.IndexByte(signs, value[end]) < 0 {
				end++
			}
			// The start of an encoded word that is none: Python makes something else of what follows
			if strings.Contains(value[i:end], "=?") {
				return nil, false
			}
			out = append(out, token{text: value[i:end], plain: true, blank: blank})
			i = end
		}
		blank = false
	}
	return out, true
}

// address is "local@domain" of exactly these three tokens, nothing between them.
func address(t []token) (string, bool) {
	if len(t) != 3 || !t[0].plain || t[1].sign != '@' || !t[2].plain || t[1].blank || t[2].blank {
		return "", false
	}
	// No name of a machine begins or ends with a dot, or has two together
	domain := t[2].text
	if strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", false
	}
	return pytext.Lower(t[0].text + "@" + domain), true
}

// hidden says whether Python might read an address in words that stand alone: an encoded one, or a quoted "@".
func hidden(t []token) bool {
	return slices.ContainsFunc(t, func(one token) bool {
		return one.coded || !one.plain && strings.Contains(one.text, "@")
	})
}

// words says that no sign stands among the tokens: a name before "<", or what is left of one that has a comma.
func words(t []token) bool {
	for _, one := range t {
		if one.sign != 0 {
			return false
		}
	}
	return true
}

// addresses are the addresses of one header: "address", or "name <address>", with commas between several. Anything
// else (a group, a second "<>", an "@" in the name, a quoted, bracketed or encoded part of an address) is not read at all:
// Python's parser makes something of it, but not always the address the mail was sent from.
func addresses(value string) ([]string, bool) {
	if len(value) > maxAddresses {
		return nil, false
	}
	all, ok := tokens(value)
	if !ok {
		return nil, false
	}
	var out []string
	start := 0
	for i := 0; i <= len(all); i++ {
		if i < len(all) && all[i].sign != ',' {
			continue
		}
		element := all[start:i]
		start = i + 1
		switch {
		// Empty, or words alone ("Muster, Max <a@b.ch>" has one before its comma)
		case words(element) && !hidden(element):
		case element[len(element)-1].sign == '>':
			open := 0
			for open < len(element) && element[open].sign != '<' {
				open++
			}
			if open == len(element) || !words(element[:open]) {
				return nil, false
			}
			found, ok := address(element[open+1 : len(element)-1])
			if !ok {
				return nil, false
			}
			out = append(out, found)
		default:
			found, ok := address(element)
			if !ok {
				return nil, false
			}
			out = append(out, found)
		}
	}
	return out, true
}

// senders are the addresses of all From headers; none when one of them can't be read.
func senders(values []string) []string {
	out := []string{}
	for _, value := range values {
		found, ok := addresses(value)
		if !ok {
			return []string{}
		}
		out = append(out, found...)
	}
	return out
}
