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
	"unicode"
	"unicode/utf8"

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
	out := Headers(raw)
	out.AttachmentNames = attachmentNames(raw)
	return out
}

// Headers is the summary without the attachment names. It reads the mail's own headers only: for whether a mail is
// taken, which costs the same however many parts it has.
func Headers(raw []byte) Summary {
	message := mail.ParseHeaders(raw)
	header := func(name string) string { return clean(message.Header(name), maxText) }
	out := Summary{From: senders(message.Values("From")), Subject: header("Subject"), AttachmentNames: []string{}}
	if out.Subject == "" {
		out.Subject = "?"
	}
	if sent, ok := mail.Date(header("Date")); ok {
		out.Sent = &sent
	}
	out.MessageID = header("Message-ID")
	if out.MessageID == "" {
		sum := sha256.Sum256(raw)
		out.MessageID = "sha256:" + hex.EncodeToString(sum[:])
	}
	return out
}

func attachmentNames(raw []byte) []string {
	out := []string{}
	for _, part := range mail.Parse(raw).Walk() {
		if name := part.Filename(); name != "" {
			out = append(out, clean(name, maxName))
		}
	}
	return out
}

// token is a piece of an address header: a word (atom, quoted text or encoded word), or one of the signs that part them.
type token struct {
	sign  byte // 0 for a word
	text  string
	plain bool // a word that may be part of an address
	// risky: a word with an encoded one Python might read an address, or the end of one, out of
	risky bool
	// blank: something stands between this token and the one before
	blank bool
}

var encodedWord = regexp.MustCompile(`^=\?[^?\s]*\?[qQbB]\?[^?\s]*(?: [^?\s]*)*\?=`)

const signs = `<>@,:;[]\`

var anyWord = regexp.MustCompile(`=\?[^?]*\?[qQbB]\?.*?\?=`)

// odd says that an encoded word anywhere in the header, also in a comment or in quotes, is one Python may stumble over:
// its charset is read differently, or a line break or another control character hides in it. Python then reads nobody.
func odd(value string) bool {
	return slices.ContainsFunc(anyWord.FindAllString(value, -1), func(word string) bool {
		text, same := mail.Word(word)
		return !same || strings.ContainsFunc(text, func(r rune) bool { return r < 0x20 || r == 0x7f })
	})
}

// crosses says that a quoted text from open to its closing quote at end holds the start of an encoded word that ends
// behind that quote: Python reads the word on across it.
func crosses(found [][]int, open, end int) bool {
	return slices.ContainsFunc(found, func(at []int) bool { return at[0] > open && at[0] < end && at[1] > end })
}

// risky says that an encoded word holds a sign: standing alone, Python might read an address, or the end of one, out of
// it.
func risky(word string) bool {
	text, _ := mail.Word(word)
	return strings.ContainsFunc(text, func(r rune) bool { return strings.ContainsRune(signs+`"()`, r) })
}

// tokens cuts an address header; false for one that can't be read (an open quote or comment, a control character).
func tokens(value string) (out []token, ok bool) {
	blank := false
	found := anyWord.FindAllStringIndex(value, -1)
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
			if end >= len(value) || crosses(found, i, end) {
				return nil, false
			}
			text := value[i+1 : end]
			out = append(out, token{text: text, risky: slices.ContainsFunc(anyWord.FindAllString(text, -1), risky), blank: blank})
			i = end + 1
		case strings.IndexByte(signs, c) >= 0:
			out = append(out, token{sign: c, blank: blank})
			i++
		default:
			if word := encodedWord.FindString(value[i:min(len(value), i+maxWord)]); word != "" {
				// An empty word alone beside a comma: Python reads nobody
				text, _ := mail.Word(word)
				out = append(out, token{risky: text == "" || risky(word), blank: blank})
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
	// Bytes that are no text are no part of an address, nor is a blank of another alphabet (Python strips some)
	domain := t[2].text
	if both := t[0].text + domain; !utf8.ValidString(both) || strings.ContainsRune(both, utf8.RuneError) ||
		strings.ContainsFunc(both, unicode.IsSpace) {
		return "", false
	}
	// No name of a machine begins or ends with a dot, or has two together
	if strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", false
	}
	return pytext.Lower(t[0].text + "@" + domain), true
}

// hidden says whether Python might read an address in words that stand alone: in an encoded one, or a quoted "@".
func hidden(t []token) bool {
	return slices.ContainsFunc(t, func(one token) bool {
		return one.risky || !one.plain && strings.Contains(one.text, "@")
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
// else (a group, a second "<>", another address as the name, a quoted, bracketed or encoded part of an address) is not
// read at all:
// Python's parser makes something of it, but not always the address the mail was sent from.
func addresses(value string) ([]string, bool) {
	if len(value) > maxAddresses || odd(value) {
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
			if open == len(element) {
				return nil, false
			}
			found, ok := address(element[open+1 : len(element)-1])
			if !ok {
				return nil, false
			}
			// "a@b.ch <a@b.ch>": some programs put the address where a name is missing
			if name, same := address(element[:open]); !words(element[:open]) && !(same && name == found) {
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

// senders are the addresses of all From headers; none when one of them can't be read. Several headers never name one
// sender: a mail has one From, and Python reads nobody out of most that have more.
func senders(values []string) []string {
	out := []string{}
	for _, value := range values {
		found, ok := addresses(value)
		if !ok {
			return []string{}
		}
		out = append(out, found...)
	}
	if len(values) > 1 && len(out) == 1 {
		return []string{}
	}
	return out
}
