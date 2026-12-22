package receiptfiles

// Personal data the AI doesn't need to read a receipt is taken out of a text before it is sent (2026-10-24 review).
// Street addresses and what a picture shows still go as they are.
//
// Python's patterns know letters like Ü as letters in \w and \b; Go's don't, so the word borders are asked by hand.

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// Who wrote to whom in a forwarded mail ("Von: Max Muster <max@example.ch>"). Python's re.I takes İ and ı for i.
	headerWords = `from|to|cc|bcc|reply-to|von|an|kop[iİı]e|antwort an|de|à`
	wordChars   = `\p{L}\p{N}_`
)

var (
	headerLine  = regexp.MustCompile(`(?im)^[ \t>]*(?:` + headerWords + `)[ \t]*:.*$`)
	mailAddress = regexp.MustCompile(`[` + wordChars + `.+-]+@[` + wordChars + `-]+(?:\.[` + wordChars + `-]+)+`)
)

// phoneStart is a way a Swiss number begins; border: not in the middle of a word or number.
type phoneStart struct {
	pattern *regexp.Regexp
	border  bool
}

// phones are Swiss numbers: +41 79 123 45 67, 0041 44 123 45 67, 044 123 45 67. gap is what may stand between their
// groups.
func phones(gap string) []phoneStart {
	const d = `\p{Nd}`
	rest := d + d + gap + d + `{3}` + gap + d + d + gap + d + d
	return []phoneStart{
		{regexp.MustCompile(`^\+41` + gap + rest), false},
		{regexp.MustCompile(`^0041` + gap + rest), true},
		{regexp.MustCompile(`^0` + rest), true},
	}
}

var (
	// As Python: one space or tab
	phonesOfMails = phones(`[ \t]?`)
	// A PDF's layout may set wide gaps between the groups
	phonesOfLayout = phones(`[\t\p{Zs}]*`)
)

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

// wordBefore and wordAfter say whether a letter or digit stands right before, or at, i.
func wordBefore(s string, i int) bool {
	r, size := utf8.DecodeLastRuneInString(s[:i])
	return size > 0 && isWord(r)
}

func wordAfter(s string, i int) bool {
	r, size := utf8.DecodeRuneInString(s[i:])
	return size > 0 && isWord(r)
}

// withoutPhones puts "[Tel.]" for every number.
func withoutPhones(text string, starts []phoneStart) string {
	var out strings.Builder
	done := 0
	for i := 0; i < len(text); i++ {
		if i < done || text[i] != '+' && text[i] != '0' {
			continue
		}
		for _, start := range starts {
			if start.border && wordBefore(text, i) {
				continue
			}
			found := start.pattern.FindStringIndex(text[i:])
			if found == nil || wordAfter(text, i+found[1]) {
				continue
			}
			out.WriteString(text[done:i])
			out.WriteString("[Tel.]")
			done = i + found[1]
			break
		}
	}
	out.WriteString(text[done:])
	return out.String()
}

const (
	gap   = `[\t\p{Zs}]*`
	space = `[ \x{a0}]?`
)

var (
	// A Swiss or Liechtenstein IBAN has 21 characters, also when they are spread over a line
	ibanSwiss = regexp.MustCompile(`(?i)(?:CH|LI)` + gap + `\p{Nd}{2}(?:` + gap + `[0-9A-Z]){17}`)
	// Any other, in groups of four
	ibanForeign = regexp.MustCompile(`[A-Z]{2}\p{Nd}{2}(?:` + space + `[0-9A-Z]{4}){2,7}(?:` + space + `[0-9A-Z]{1,3})?`)

	// A header in the middle of a line: after a gap, a column of its own
	headerInLine = regexp.MustCompile(`(?i)(?:^|[\s\p{Z}>|])((?:antwort[\t\p{Zs}]+an|` + headerWords + `)` + gap + `:` +
		gap + `)`)
	columnEnd = regexp.MustCompile(`\t|[\t\p{Zs}]{2}|\r`)
)

func digits(s string) (n int) {
	for _, r := range s {
		if unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// withoutIBANs puts "[IBAN]" for every account number.
func withoutIBANs(text string) string {
	for _, pattern := range []*regexp.Regexp{ibanSwiss, ibanForeign} {
		var out strings.Builder
		done := 0
		for _, found := range pattern.FindAllStringIndex(text, -1) {
			if wordBefore(text, found[0]) || wordAfter(text, found[1]) || digits(text[found[0]:found[1]]) < 10 {
				continue
			}
			out.WriteString(text[done:found[0]])
			out.WriteString("[IBAN]")
			done = found[1]
		}
		out.WriteString(text[done:])
		text = out.String()
	}
	return text
}

// withoutColumns takes out every header that stands in the middle of a line, with its value up to the next column.
func withoutColumns(line string) string {
	var out strings.Builder
	for {
		found := headerInLine.FindStringSubmatchIndex(line)
		if found == nil {
			out.WriteString(line)
			return out.String()
		}
		out.WriteString(line[:found[2]])
		line = line[found[3]:]
		if end := columnEnd.FindStringIndex(line); end != nil {
			line = line[end[0]:]
		} else {
			line = ""
		}
	}
}

// WithoutPersonal is without_personal: the text without header lines, mail addresses and phone numbers. layout is the
// text of a PDF, whose columns stand side by side: there also IBANs go, numbers with wide gaps and headers in the middle
// of a line, more than Python takes out (spec: privacy before completeness).
func WithoutPersonal(text string, layout bool) string {
	text = headerLine.ReplaceAllString(text, "")
	text = mailAddress.ReplaceAllString(text, "[E-Mail]")
	if !layout {
		return withoutPhones(text, phonesOfMails)
	}
	// Numbers first: a header's column would take the start of one and leave its end
	text = withoutPhones(withoutIBANs(text), phonesOfLayout)
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = withoutColumns(lines[i])
	}
	return strings.Join(lines, "\n")
}
