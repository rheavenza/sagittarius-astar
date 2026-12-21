package shop

import (
	"fmt"
	"sort"
)

// Line is one product in a cart.
type Line struct {
	Product Product
	Qty     int
}

// Total is the line's price before discounts.
func (l Line) Total() Money { return l.Product.Price.Times(l.Qty) }

// Cart is a customer's basket.
type Cart struct {
	catalog   *Catalog
	lines     map[string]*Line
	discounts []Discount
}

// NewCart returns an empty cart that looks products up in catalog.
func NewCart(catalog *Catalog) *Cart {
	return &Cart{catalog: catalog, lines: map[string]*Line{}}
}

// AddItem adds qty of the product with the given SKU.
func (c *Cart) AddItem(sku string, qty int) error {
	if qty <= 0 {
		return fmt.Errorf("quantity must be positive, got %d", qty)
	}
	p, err := c.catalog.Find(sku)
	if err != nil {
		return fmt.Errorf("add %s: %w", sku, err)
	}
	if l, ok := c.lines[p.SKU]; ok {
		l.Qty += qty
		return nil
	}
	c.lines[p.SKU] = &Line{Product: p, Qty: qty}
	return nil
}

// Remove takes qty of a SKU out of the cart; the line goes when it is empty.
func (c *Cart) Remove(sku string, qty int) error {
	p, err := c.catalog.Find(sku)
	if err != nil {
		return fmt.Errorf("remove %s: %w", sku, err)
	}
	l, ok := c.lines[p.SKU]
	if !ok {
		return fmt.Errorf("remove %s: not in cart", sku)
	}
	l.Qty -= qty
	if l.Qty <= 0 {
		delete(c.lines, p.SKU)
	}
	return nil
}

// Lines returns the cart's lines sorted by SKU.
func (c *Cart) Lines() []Line {
	out := make([]Line, 0, len(c.lines))
	for _, l := range c.lines {
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Product.SKU < out[j].Product.SKU })
	return out
}

// Subtotal is the sum of the lines before discounts and tax.
func (c *Cart) Subtotal() Money {
	var t Money
	for _, l := range c.lines {
		t = t.Add(l.Total())
	}
	return t
}

// ApplyDiscount adds a discount to the cart.
func (c *Cart) ApplyDiscount(d Discount) { c.discounts = append(c.discounts, d) }

// DiscountTotal is what the cart's discounts take off, never more than the
// subtotal.
func (c *Cart) DiscountTotal() Money {
	lines := c.Lines()
	sub := c.Subtotal()
	var off Money
	for _, d := range c.discounts {
		off = off.Add(d.Amount(lines, sub.Sub(off)))
	}
	if off > sub {
		off = sub
	}
	return off
}

// Total is the amount due: subtotal - discounts + tax for region.
func (c *Cart) Total(region string) (Money, error) {
	tax, err := c.Tax(region)
	if err != nil {
		return 0, err
	}
	return c.Subtotal().Sub(c.DiscountTotal()).Add(tax), nil
}

// Tax is the sales tax on the cart's taxable lines for region. Discounts
// are spread over lines in proportion to their totals before tax is taken.
func (c *Cart) Tax(region string) (Money, error) {
	rate, err := TaxRate(region)
	if err != nil {
		return 0, err
	}
	sub := c.Subtotal()
	if sub == 0 {
		return 0, nil
	}
	off := c.DiscountTotal()
	var taxable Money
	for _, l := range c.Lines() {
		if l.Product.Taxable {
			taxable = taxable.Add(l.Total())
		}
	}
	// Taxable share of the discount.
	taxable = taxable.Sub(Money(int64(off) * int64(taxable) / int64(sub)))
	return ApplyTax(taxable, rate), nil
}
