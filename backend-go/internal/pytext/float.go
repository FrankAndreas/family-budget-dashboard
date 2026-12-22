package pytext

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Digits may be grouped by single underscores
const digits = `[0-9](?:_?[0-9])*`

var floatText = regexp.MustCompile(`(?i)^[+-]?(?:inf(?:inity)?|nan|(?:` + digits + `(?:\.(?:` + digits + `)?)?|\.` +
	digits + `)(?:e[+-]?` + digits + `)?)$`)

// Float is Python's float(text): false where it raises ValueError.
func Float(s string) (float64, bool) {
	var plain strings.Builder
	for _, r := range Strip(s) {
		if r >= 128 {
			digit, ok := Digit(r)
			if !ok {
				return 0, false
			}
			r = '0' + digit
		}
		plain.WriteRune(r)
	}
	text := plain.String()
	if !floatText.MatchString(text) {
		return 0, false
	}
	// Go wants no underscores, and no sign before "nan"
	text = strings.ReplaceAll(text, "_", "")
	if strings.HasSuffix(strings.ToLower(text), "nan") {
		return math.NaN(), true
	}
	// Beyond a float's range: infinite or zero, which is what ParseFloat gives with its error
	f, _ := strconv.ParseFloat(text, 64)
	return f, true
}

// Digit is the value of a decimal digit of any script, which Python reads in numbers: Unicode has them in runs of ten,
// from 0 up.
func Digit(r rune) (rune, bool) {
	for _, table := range unicode.Digit.R16 {
		if rune(table.Lo) <= r && r <= rune(table.Hi) {
			return (r - rune(table.Lo)) % 10, true
		}
	}
	for _, table := range unicode.Digit.R32 {
		if rune(table.Lo) <= r && r <= rune(table.Hi) {
			return (r - rune(table.Lo)) % 10, true
		}
	}
	return 0, false
}
