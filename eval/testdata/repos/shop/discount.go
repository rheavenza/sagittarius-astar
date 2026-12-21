package shop

import (
	"fmt"
	"strconv"
	"strings"
)

// Discount takes money off a cart. Amount gets the cart's lines and what is
// left of the subtotal after earlier discounts, and returns how much it
// takes off (never negative).
type Discount interface {
	Amount(lines []Line, remaining Money) Money
	// Describe is the text shown on the receipt.
	Describe() string
}

// PercentOff takes a percentage off the remaining subtotal.
type PercentOff struct {
	Percent float64
}

func (d PercentOff) Amount(_ []Line, remaining Money) Money {
	if remaining <= 0 || d.Percent <= 0 {
		return 0
	}
	return remaining.Percent(min(d.Percent, 100))
}

func (d PercentOff) Describe() string { return fmt.Sprintf("%g%% off", d.Percent) }

// BuyXGetY makes every (Buy+Get)th item of a SKU free: buy 2 get 1 means
// one in three is free.
type BuyXGetY struct {
	SKU      string
	Buy, Get int
}

func (d BuyXGetY) Amount(lines []Line, remaining Money) Money {
	if d.Buy <= 0 || d.Get <= 0 {
		return 0
	}
	for _, l := range lines {
		if !strings.EqualFold(l.Product.SKU, d.SKU) {
			continue
		}
		free := l.Qty / (d.Buy + d.Get) * d.Get
		return min(l.Product.Price.Times(free), remaining)
	}
	return 0
}

func (d BuyXGetY) Describe() string {
	return fmt.Sprintf("buy %d get %d free on %s", d.Buy, d.Get, d.SKU)
}

// TagPercentOff takes a percentage off the products with a tag.
type TagPercentOff struct {
	Tag     string
	Percent float64
}

func (d TagPercentOff) Amount(lines []Line, remaining Money) Money {
	var base Money
	for _, l := range lines {
		if l.Product.HasTag(d.Tag) {
			base = base.Add(l.Total())
		}
	}
	return min(base.Percent(min(d.Percent, 100)), remaining)
}

func (d TagPercentOff) Describe() string { return fmt.Sprintf("%g%% off %s", d.Percent, d.Tag) }

// ParseCoupon turns a coupon code into a discount:
//
//	SAVE10        10% off the order
//	BOGO:<sku>    buy one get one free on a SKU
//	B2G1:<sku>    buy two get one free
//	TAG20:<tag>   20% off products tagged <tag>
func ParseCoupon(code string) (Discount, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	kind, arg, _ := strings.Cut(code, ":")
	switch {
	case strings.HasPrefix(kind, "SAVE"):
		p, err := strconv.Atoi(strings.TrimPrefix(kind, "SAVE"))
		if err != nil || p <= 0 || p > 100 {
			return nil, fmt.Errorf("bad coupon %q", code)
		}
		return PercentOff{Percent: float64(p)}, nil
	case kind == "BOGO" && arg != "":
		return BuyXGetY{SKU: arg, Buy: 1, Get: 1}, nil
	case kind == "B2G1" && arg != "":
		return BuyXGetY{SKU: arg, Buy: 2, Get: 1}, nil
	case strings.HasPrefix(kind, "TAG") && arg != "":
		p, err := strconv.Atoi(strings.TrimPrefix(kind, "TAG"))
		if err != nil || p <= 0 || p > 100 {
			return nil, fmt.Errorf("bad coupon %q", code)
		}
		return TagPercentOff{Tag: strings.ToLower(arg), Percent: float64(p)}, nil
	}
	return nil, fmt.Errorf("unknown coupon %q", code)
}
