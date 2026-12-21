package shop

import (
	"errors"
	"sort"
	"strings"
)

// Product is something the shop sells.
type Product struct {
	SKU   string
	Name  string
	Price Money
	Tags  []string
	// Taxable is false for goods exempt from sales tax (most food).
	Taxable bool
}

// HasTag reports whether p is tagged t (case-insensitive).
func (p Product) HasTag(t string) bool {
	for _, x := range p.Tags {
		if strings.EqualFold(x, t) {
			return true
		}
	}
	return false
}

// ErrNotFound is returned for an unknown SKU.
var ErrNotFound = errors.New("product not found")

// Catalog holds products by SKU.
type Catalog struct {
	bySKU map[string]Product
}

// NewCatalog returns a catalog holding products.
func NewCatalog(products ...Product) *Catalog {
	c := &Catalog{bySKU: map[string]Product{}}
	for _, p := range products {
		c.Add(p)
	}
	return c
}

// Add adds or replaces a product.
func (c *Catalog) Add(p Product) {
	c.bySKU[strings.ToUpper(p.SKU)] = p
}

// Find returns the product with the given SKU (case-insensitive).
func (c *Catalog) Find(sku string) (Product, error) {
	p, ok := c.bySKU[strings.ToUpper(sku)]
	if !ok {
		return Product{}, ErrNotFound
	}
	return p, nil
}

// List returns all products sorted by name, then SKU.
func (c *Catalog) List() []Product {
	out := make([]Product, 0, len(c.bySKU))
	for _, p := range c.bySKU {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].SKU < out[j].SKU
	})
	return out
}

// Tagged returns the products tagged t, sorted like List.
func (c *Catalog) Tagged(t string) []Product {
	var out []Product
	for _, p := range c.List() {
		if p.HasTag(t) {
			out = append(out, p)
		}
	}
	return out
}
