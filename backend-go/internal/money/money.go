// Package money has all of the budget's rounding and float sums (money.py, and Python's round and sum): an amount is
// a float64 of francs, stored as integer cents. Nothing else rounds.
package money

import (
	"math"
	"strconv"
)

// round is Python's round(v, digits): the exact binary value of v rounded to so many decimals, an exact half to the
// even digit, then the nearest float to that. The sign stays: -0.001 gives -0.0.
func round(v float64, digits int) float64 {
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', digits, 64), 64)
	return rounded
}

// Cents is money.cents: francs rounded to the cent, what is stored, compared and shown. A -0.0 given is 0.0; an
// amount that only rounds to zero from below stays -0.0, as Python's does.
func Cents(v float64) float64 { return round(v+0.0, 2) }

// Round1 is Python's round(v, 1): ages and budget percentages.
func Round1(v float64) float64 { return round(v, 1) }

// ToStored is a money column's value: Python's round(v * 100), halves to even.
func ToStored(v float64) int64 { return int64(math.RoundToEven(v * 100)) }

// FromStored is the francs of a money column.
func FromStored(c int64) float64 { return float64(c) / 100 }

// Sum is Python's sum() of floats (3.12 and later): compensated (Neumaier), starting from the integer 0, so it is not
// what a loop with += gives. Where Python's code adds in a loop, the port does too.
func Sum(vs ...float64) float64 {
	var hi, lo float64
	for _, x := range vs {
		t := hi + x
		if math.Abs(hi) >= math.Abs(x) {
			lo += (hi - t) + x
		} else {
			lo += (x - t) + hi
		}
		hi = t
	}
	// As CPython: a compensation of zero must not turn -0.0 into 0.0, nor one that isn't finite spoil the sum
	if lo != 0 && !math.IsInf(lo, 0) && !math.IsNaN(lo) {
		return hi + lo
	}
	return hi
}
