package money

import (
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Decimal is Python's decimal.Decimal as far as bank files and Migros receipts need it, under Python's default
// context: 28 significant digits, halves to even. The zero value is 0. A Decimal never changes.
type Decimal struct {
	neg  bool
	coef *big.Int // the digits, without the sign; nil is 0
	exp  int      // the value is coef * 10^exp
}

const (
	precision = 28
	// An amount with an exponent beyond this is not read (Python reads it, and fails or answers with a text of that
	// many digits): adding it up would need that many digits of memory.
	maxExponent = 1000
)

var decimalText = regexp.MustCompile(`^([+-])?([0-9]*)(?:\.([0-9]*))?(?:[eE]([+-]?[0-9]+))?$`)

// ParseDecimal is Decimal(text): false where Python raises InvalidOperation, and for NaN and the infinities, which no
// amount is. Surrounding whitespace, underscores and other scripts' digits are read as Python reads them.
func ParseDecimal(s string) (Decimal, bool) {
	var plain strings.Builder
	for _, r := range pytext.Strip(s) {
		switch {
		case r == '_':
		case r < 128:
			plain.WriteRune(r)
		default:
			digit, ok := pytext.Digit(r)
			if !ok {
				return Decimal{}, false
			}
			plain.WriteRune('0' + digit)
		}
	}
	m := decimalText.FindStringSubmatch(plain.String())
	if m == nil || m[2] == "" && m[3] == "" {
		return Decimal{}, false
	}
	exp := 0
	if m[4] != "" {
		var err error
		// Out of int's range, exp is the nearest int, which the limits below refuse
		exp, err = strconv.Atoi(m[4])
		if err != nil {
			exp = max(min(exp, 1<<40), -(1 << 40))
		}
	}
	exp -= len(m[3])
	digits := strings.TrimLeft(m[2]+m[3], "0")
	d := Decimal{neg: m[1] == "-", exp: exp}
	if digits == "" {
		// A zero is a zero whatever its exponent
		d.exp = max(min(exp, 0), -maxExponent)
		return d, true
	}
	if exp < -maxExponent || len(digits)+exp-1 > maxExponent {
		return Decimal{}, false
	}
	d.coef, _ = new(big.Int).SetString(digits, 10)
	return d, true
}

func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

func (d Decimal) digits() *big.Int {
	if d.coef == nil {
		return new(big.Int)
	}
	return d.coef
}

// shift drops the last n digits, halves to even.
func shift(coef *big.Int, n int) *big.Int {
	divisor := pow10(n)
	q, r := new(big.Int).QuoRem(coef, divisor, new(big.Int))
	if half := r.Lsh(r, 1).Cmp(divisor); half > 0 || half == 0 && q.Bit(0) == 1 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

// context rounds to the precision, as every operation of Python's does.
func (d Decimal) context() Decimal {
	drop := len(d.digits().String()) - precision
	if drop <= 0 {
		return d
	}
	d.coef, d.exp = shift(d.coef, drop), d.exp+drop
	// 999...9 rounded up is a digit longer
	if len(d.coef.String()) > precision {
		d.coef, d.exp = shift(d.coef, 1), d.exp+1
	}
	return d
}

// signed is the digits at the exponent exp (not above d's), with the sign.
func (d Decimal) signed(exp int) *big.Int {
	v := new(big.Int).Mul(d.digits(), pow10(d.exp-exp))
	if d.neg {
		v.Neg(v)
	}
	return v
}

// Add is d + other.
func (d Decimal) Add(other Decimal) Decimal {
	exp := min(d.exp, other.exp)
	sum := d.signed(exp)
	sum.Add(sum, other.signed(exp))
	// A zero is negative only as the sum of two negative zeros
	neg := sum.Sign() < 0 || sum.Sign() == 0 && d.neg && other.neg
	return Decimal{neg: neg, coef: sum.Abs(sum), exp: exp}.context()
}

// Abs is abs(d).
func (d Decimal) Abs() Decimal {
	d.neg = false
	return d.context()
}

// Sign is -1, 0 or 1.
func (d Decimal) Sign() int {
	switch {
	case d.digits().Sign() == 0:
		return 0
	case d.neg:
		return -1
	}
	return 1
}

// Fixed2 is f"{d:.2f}": two decimals, halves to even; a negative zero keeps its minus.
func (d Decimal) Fixed2() string {
	var cents *big.Int
	if d.exp >= -2 {
		cents = new(big.Int).Mul(d.digits(), pow10(d.exp+2))
	} else {
		cents = shift(d.digits(), -2-d.exp)
	}
	text := cents.String()
	if len(text) < 3 {
		text = strings.Repeat("0", 3-len(text)) + text
	}
	text = text[:len(text)-2] + "." + text[len(text)-2:]
	if d.neg {
		text = "-" + text
	}
	return text
}

// Float is float(d): the nearest float, infinite beyond their range.
func (d Decimal) Float() float64 {
	sign := ""
	if d.neg {
		sign = "-"
	}
	f, _ := strconv.ParseFloat(sign+d.digits().String()+"e"+strconv.Itoa(d.exp), 64)
	return f
}
