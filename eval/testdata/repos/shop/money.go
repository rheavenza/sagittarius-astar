// Package shop is a small store back end: money, a product catalog, carts,
// discounts, tax and stock. It is the fixture for aig's eval tasks.
package shop

import (
	"fmt"
	"strconv"
	"strings"
)

// Money is an amount in cents. Negative amounts are refunds.
type Money int64

// Dollars builds a Money from whole dollars and cents.
func Dollars(d, c int64) Money { return Money(d*100 + c) }

// Add returns m + o.
func (m Money) Add(o Money) Money { return m + o }

// Sub returns m - o.
func (m Money) Sub(o Money) Money { return m - o }

// Times multiplies m by a whole quantity.
func (m Money) Times(n int) Money { return m * Money(n) }

// Percent returns p percent of m, rounded half away from zero.
func (m Money) Percent(p float64) Money { return roundCents(float64(m) * p / 100) }

// roundCents rounds a fractional cent amount half away from zero.
func roundCents(v float64) Money {
	if v < 0 {
		return -Money(-v + 0.5)
	}
	return Money(v + 0.5)
}

// String formats m as "$12.34" (or "-$12.34").
func (m Money) String() string {
	sign := ""
	if m < 0 {
		sign, m = "-", -m
	}
	return fmt.Sprintf("%s$%d.%02d", sign, m/100, m%100)
}

// ParseMoney parses "12.34", "$12.34", "12" or "-$0.50".
func ParseMoney(s string) (Money, error) {
	s = strings.TrimSpace(s)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "$")
	whole, frac, hasFrac := strings.Cut(s, ".")
	d, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid amount %q", s)
	}
	var c int64
	if hasFrac {
		if len(frac) == 1 {
			frac += "0"
		}
		if len(frac) != 2 {
			return 0, fmt.Errorf("invalid cents in %q", s)
		}
		if c, err = strconv.ParseInt(frac, 10, 64); err != nil || c < 0 {
			return 0, fmt.Errorf("invalid cents in %q", s)
		}
	}
	m := Dollars(d, c)
	if neg {
		m = -m
	}
	return m, nil
}
