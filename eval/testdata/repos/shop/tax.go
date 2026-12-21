package shop

import (
	"fmt"
	"strings"
)

// taxRates are sales tax rates in percent by region code.
var taxRates = map[string]float64{
	"CA": 7.25, "NY": 4, "TX": 6.25, "WA": 6.5, "FL": 6,
	"IL": 6.25, "PA": 6, "OH": 5.75, "GA": 4, "NC": 4.75,
	"OR": 0, "MT": 0, "NH": 0, "DE": 0,
}

// TaxRate returns the sales tax rate (percent) for a region code.
func TaxRate(region string) (float64, error) {
	r, ok := taxRates[strings.ToUpper(strings.TrimSpace(region))]
	if !ok {
		return 0, fmt.Errorf("unknown tax region %q", region)
	}
	return r, nil
}

// ApplyTax returns the tax on amount at rate percent, rounded to the
// nearest cent (half away from zero).
func ApplyTax(amount Money, rate float64) Money {
	if amount <= 0 || rate <= 0 {
		return 0
	}
	return amount.Percent(rate)
}
