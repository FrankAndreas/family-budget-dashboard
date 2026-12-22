// Package ibans is ibans.py: the IBANs of accounts (bank import), stored compact and upper case, checked by the ISO
// 13616 checksum.
package ibans

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Python's \d is every decimal digit, not only 0 to 9, and int() reads them all
var shape = regexp.MustCompile(`^[A-Z]{2}\p{Nd}{2}[A-Z0-9]{11,30}$`)

// Compact is the value without whitespace, upper case.
func Compact(value string) string {
	// Fields splits at Unicode's White_Space; Python's \s also takes U+001C to U+001F
	parts := strings.FieldsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f })
	return pytext.Upper(strings.Join(parts, ""))
}

// Valid is is_valid: the shape of an IBAN, and its check digits.
func Valid(value string) bool {
	iban := Compact(value)
	if !shape.MatchString(iban) {
		return false
	}
	// Country and check digits move to the end; letters become 10..35; the number mod 97 must be 1
	runes := []rune(iban)
	rest := 0
	for _, r := range append(runes[4:], runes[:4]...) {
		if r >= 'A' && r <= 'Z' {
			rest = (rest*100 + int(r-'A') + 10) % 97
		} else {
			rest = (rest*10 + digit(r)) % 97
		}
	}
	return rest == 1
}

// digit is a decimal digit's value: Unicode has them in runs of ten that start at 0.
func digit(r rune) int {
	for _, span := range unicode.Nd.R16 {
		if r >= rune(span.Lo) && r <= rune(span.Hi) {
			return int(r-rune(span.Lo)) % 10
		}
	}
	for _, span := range unicode.Nd.R32 {
		if r >= rune(span.Lo) && r <= rune(span.Hi) {
			return int(r-rune(span.Lo)) % 10
		}
	}
	return 0
}
