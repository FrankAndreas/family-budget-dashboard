package money

import (
	"encoding/json"
	"math"
	"os"
	"strconv"
	"testing"
)

func load(t *testing.T, file string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

// same is the same float to the bit: -0.0 is not 0.0.
func same(a, b float64) bool { return math.Float64bits(a) == math.Float64bits(b) }

// tests/test_database.py::TestMoney::test_round_trip. (Python's None stays NULL: a sql.Null column, not these.)
func TestRoundTrip(t *testing.T) {
	for _, c := range []struct {
		francs float64
		cents  int64
	}{{84.3, 8430}, {0.1, 10}, {-22.1, -2210}, {1234.56, 123456}} {
		if got := ToStored(c.francs); got != c.cents {
			t.Errorf("ToStored(%v) = %d, want %d", c.francs, got, c.cents)
		}
		if got := FromStored(c.cents); !same(got, c.francs) {
			t.Errorf("FromStored(%d) = %v, want %v", c.cents, got, c.francs)
		}
	}
}

func TestRoundingAsPython(t *testing.T) {
	var table struct {
		Cases []struct {
			V, Cents, Round1, From float64
			Stored                 int64
		}
	}
	load(t, "rounding.json", &table)
	if len(table.Cases) != 300 {
		t.Fatalf("%d cases", len(table.Cases))
	}
	for _, c := range table.Cases {
		if got := Cents(c.V); !same(got, c.Cents) {
			t.Errorf("Cents(%v) = %v, want %v", c.V, got, c.Cents)
		}
		if got := Round1(c.V); !same(got, c.Round1) {
			t.Errorf("Round1(%v) = %v, want %v", c.V, got, c.Round1)
		}
		if got := ToStored(c.V); got != c.Stored {
			t.Errorf("ToStored(%v) = %d, want %d", c.V, got, c.Stored)
		}
		if got := FromStored(c.Stored); !same(got, c.From) {
			t.Errorf("FromStored(%d) = %v, want %v", c.Stored, got, c.From)
		}
	}
}

func TestSumsAsPython(t *testing.T) {
	var table struct {
		Cases []struct {
			V          []float64
			Sum, Cents float64
		}
	}
	load(t, "sums.json", &table)
	for i, c := range table.Cases {
		if got := Sum(c.V...); !same(got, c.Sum) {
			t.Errorf("case %d: Sum of %d amounts = %v, want %v", i, len(c.V), got, c.Sum)
		}
		if got := Cents(Sum(c.V...)); !same(got, c.Cents) {
			t.Errorf("case %d: Cents(Sum) = %v, want %v", i, got, c.Cents)
		}
	}
}

func number(t *testing.T, text string) float64 {
	t.Helper()
	f, err := strconv.ParseFloat(text, 64)
	if err != nil && !math.IsInf(f, 0) {
		t.Fatal(err)
	}
	return f
}

func TestDecimalsAsPython(t *testing.T) {
	var table struct {
		Parsed []struct {
			Text, Fixed2, Abs2, Float, Absfloat string
			OK                                  bool
			Sign                                int
		}
		Sums []struct {
			Texts                          []string
			Fixed2, Float, Bare, Barefloat string
			Zero                           bool
		}
	}
	load(t, "decimal.json", &table)
	for _, c := range table.Parsed {
		d, ok := ParseDecimal(c.Text)
		if ok != c.OK {
			t.Errorf("ParseDecimal(%q) ok = %v, want %v", c.Text, ok, c.OK)
			continue
		}
		if !ok {
			continue
		}
		if got := d.Fixed2(); got != c.Fixed2 {
			t.Errorf("%q: Fixed2 = %s, want %s", c.Text, got, c.Fixed2)
		}
		if got := d.Abs().Fixed2(); got != c.Abs2 {
			t.Errorf("%q: Abs.Fixed2 = %s, want %s", c.Text, got, c.Abs2)
		}
		if got := d.Sign(); got != c.Sign {
			t.Errorf("%q: Sign = %d, want %d", c.Text, got, c.Sign)
		}
		if got := d.Float(); !same(got, number(t, c.Float)) {
			t.Errorf("%q: Float = %v, want %s", c.Text, got, c.Float)
		}
		if got := d.Abs().Float(); !same(got, number(t, c.Absfloat)) {
			t.Errorf("%q: Abs.Float = %v, want %s", c.Text, got, c.Absfloat)
		}
	}
	parse := func(text string) Decimal {
		d, ok := ParseDecimal(text)
		if !ok {
			t.Fatalf("ParseDecimal(%q)", text)
		}
		return d
	}
	for _, c := range table.Sums {
		var total Decimal // Python's Decimal(0)
		bare := parse(c.Texts[0])
		for i, text := range c.Texts {
			total = total.Add(parse(text))
			if i > 0 {
				bare = bare.Add(parse(text))
			}
		}
		if total.Fixed2() != c.Fixed2 || !same(total.Float(), number(t, c.Float)) || (total.Sign() == 0) != c.Zero {
			t.Errorf("%v: %s %v %d, want %s %s zero=%v", c.Texts, total.Fixed2(), total.Float(), total.Sign(), c.Fixed2, c.Float, c.Zero)
		}
		if bare.Fixed2() != c.Bare || !same(bare.Float(), number(t, c.Barefloat)) {
			t.Errorf("%v: bare %s %v, want %s %s", c.Texts, bare.Fixed2(), bare.Float(), c.Bare, c.Barefloat)
		}
	}
}

// An exponent like this would need gigabytes to add up; no amount has one.
func TestDecimalRefusesHugeExponents(t *testing.T) {
	for _, text := range []string{"1e999999999", "-1e-999999999", "1e99999999999999999999", "1e1002", "1e-1002"} {
		if _, ok := ParseDecimal(text); ok {
			t.Errorf("ParseDecimal(%q) was read", text)
		}
	}
	// A zero is a zero whatever its exponent says
	for _, text := range []string{"0e999999999", "0e-99999999999999999999"} {
		d, ok := ParseDecimal(text)
		if !ok || d.Fixed2() != "0.00" || d.Sign() != 0 {
			t.Errorf("ParseDecimal(%q) = %s, %v", text, d.Fixed2(), ok)
		}
	}
}

// Add and Abs make new values; their arguments stay what they were.
func TestDecimalValuesDontChange(t *testing.T) {
	a, _ := ParseDecimal("-12.50")
	b, _ := ParseDecimal("0.001")
	a.Add(b)
	a.Abs()
	if a.Fixed2() != "-12.50" || b.Float() != 0.001 {
		t.Errorf("a = %s, b = %v", a.Fixed2(), b.Float())
	}
}
