package receiptfiles

// Personal data the AI doesn't need to read a receipt is taken out of a text before it is sent (2026-10-24 review).
// Street addresses and what a picture shows still go as they are.
//
// Python's patterns know letters like Ü as letters in \w and \b; Go's don't, so the word borders are asked by hand.

import (
	"regexp"
	"slices"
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

// What the second pass looks for (setApart), in a column with its blanks taken out.
var (
	columnGap = regexp.MustCompile(`[\t\p{Zs}]{3,}`)
	token     = regexp.MustCompile(`[^\s\p{Z}]+`)
	// A whole amount or date: it stays, whatever stands beside it
	amountOrDate = regexp.MustCompile(`^(?:-?\p{Nd}+(?:['’]\p{Nd}{3})*[.,](?:\p{Nd}{2}|-|–)(?:CHF|Fr\.|EUR)?|` +
		`\p{Nd}{1,2}\.\p{Nd}{1,2}\.(?:\p{Nd}{4}|\p{Nd}{2})?|\p{Nd}{4}-\p{Nd}{2}-\p{Nd}{2})$`)
	// A header and its value, unless the value is a date or an amount
	squeezedHeader = regexp.MustCompile(`(?i)^[>|]*(?:` + strings.ReplaceAll(headerWords, " ", "") + `):\P{Nd}`)
	squeezedPhone  = regexp.MustCompile(`(?:\+41|0041|0)\p{Nd}{9}`)
	// A number whose digits stand anywhere apart in a line: wide word spacing cuts even "079" in two columns
	strewnPhone = regexp.MustCompile(`(?:\+` + gap + `4` + gap + `1|0` + gap + `0` + gap + `4` + gap + `1|0)(?:` + gap + `\p{Nd}){9}`)
	// What follows a match that is only the start of a longer number or of an amount
	numberGoesOn  = regexp.MustCompile(`^(?:\p{Nd}|[.,'’]\p{Nd})`)
	squeezedIBANs = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:CH|LI)\p{Nd}{2}[0-9A-Z]{17}`),
		regexp.MustCompile(`[A-Z]{2}\p{Nd}{2}[0-9A-Z]{10,30}`),
	}
	// What may follow the "@" of a price ("3 @ 1.50", "@ CHF 0.50"); any other "@" that is left belongs to an address
	price = regexp.MustCompile(`^\s*(?:$|\p{Nd}|CHF|Fr\.|EUR)`)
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

// setApart is the second pass over a PDF's text. Where letters are tracked and kerned, pdftotext writes blanks inside
// words ("l a d e n@exam ple.ch"), which hides them from the patterns above. So every column of a line, apart from the
// next by three blanks or more, is looked at once more without its blanks. Amounts and dates are cut out first and stay
// where they are; the parts between them are looked at one by one.
func setApart(line string) string {
	var out strings.Builder
	done := 0
	gaps := append(columnGap.FindAllStringIndex(line, -1), []int{len(line), len(line)})
	for _, gap := range gaps {
		column := line[done:gap[0]]
		start, first, last := 0, -1, 0
		for _, word := range append(token.FindAllStringIndex(column, -1), nil) {
			if word != nil && !amountOrDate.MatchString(column[word[0]:word[1]]) {
				if first < 0 {
					first = word[0]
				}
				last = word[1]
				continue
			}
			if first >= 0 {
				out.WriteString(column[start:first])
				out.WriteString(squeezed(column[first:last]))
				start, first = last, -1
			}
		}
		out.WriteString(column[start:])
		out.WriteString(line[gap[0]:gap[1]])
		done = gap[1]
	}
	return out.String()
}

// withoutStrewnPhones puts "[Tel.]" for every number strewn over a line. Only digits and blanks count, and it never
// ends inside a number or an amount.
func withoutStrewnPhones(line string) string {
	var out strings.Builder
	done := 0
	for _, found := range strewnPhone.FindAllStringIndex(line, -1) {
		before, _ := utf8.DecodeLastRuneInString(line[:found[0]])
		if unicode.IsDigit(before) || before == '.' && line[found[0]] == '0' && digitBefore(line[:found[0]-1]) ||
			numberGoesOn.MatchString(line[found[1]:]) {
			continue
		}
		out.WriteString(line[done:found[0]])
		out.WriteString("[Tel.]")
		done = found[1]
	}
	out.WriteString(line[done:])
	return out.String()
}

func digitBefore(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsDigit(r)
}

// squeezed is a part of a column without what its blanks hid: as it is, when nothing is personal in it.
func squeezed(part string) string {
	words := token.FindAllStringIndex(part, -1)
	if len(words) < 2 {
		return part
	}
	// The part without its blanks, and where each of its bytes stands in the part
	var tight strings.Builder
	var at []int
	letters := 0
	for _, word := range words {
		if utf8.RuneCountInString(part[word[0]:word[1]]) == 1 {
			letters++
		}
		for i := word[0]; i < word[1]; i++ {
			tight.WriteByte(part[i])
			at = append(at, i)
		}
	}
	text := tight.String()
	if squeezedHeader.MatchString(text) {
		return ""
	}
	// What to put for a match, at its first byte, and which bytes are matched already
	put := make([]string, len(part))
	end := make([]int, len(part))
	taken := make([]bool, len(part))
	look := func(pattern *regexp.Regexp, name string, fits func(from, to int) bool) {
		for _, match := range pattern.FindAllStringIndex(text, -1) {
			from, to := at[match[0]], at[match[1]-1]+1
			// Those of one pattern don't overlap, so no byte is looked at more than once per pattern
			if fits(from, to) && !slices.Contains(taken[from:to], true) {
				put[from], end[from] = name, to
				for i := from; i < to; i++ {
					taken[i] = true
				}
			}
		}
	}
	look(mailAddress, "[E-Mail]", func(int, int) bool { return true })
	for _, iban := range squeezedIBANs {
		// Not out of the middle of a word
		look(iban, "[IBAN]", func(from, to int) bool { return !wordBefore(part, from) && digits(part[from:to]) >= 10 })
	}
	// Not out of the middle of a number
	look(squeezedPhone, "[Tel.]", func(from, _ int) bool { return !digitBefore(part[:from]) })
	var out strings.Builder
	for i := 0; i < len(part); {
		if end[i] > 0 {
			out.WriteString(put[i])
			i = end[i]
			continue
		}
		out.WriteByte(part[i])
		i++
	}
	part = out.String()
	// What is left of an address beside what was found, here or by the first pass, goes with it
	if letters >= 3 && strings.Contains(part, "[E-Mail]") {
		return "[E-Mail]"
	}
	for i, after := range strings.Split(part, "@") {
		if i > 0 && !price.MatchString(after) {
			return ""
		}
	}
	return part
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
		// A date or an amount after "von:" or "an:" is no name (a phone number is gone by now)
		if r, _ := utf8.DecodeRuneInString(line[found[3]:]); unicode.IsDigit(r) {
			out.WriteString(line[found[2]:found[3]])
			line = line[found[3]:]
			continue
		}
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
// of a line, and what letters set apart hide (setApart), more than Python takes out (spec: privacy before completeness).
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
		lines[i] = withoutStrewnPhones(setApart(withoutColumns(lines[i])))
	}
	return strings.Join(lines, "\n")
}
