package shop

import (
	"fmt"
	"sync"
)

// Inventory tracks stock and reservations per SKU. It is safe for
// concurrent use.
type Inventory struct {
	mu       sync.Mutex
	stock    map[string]int
	reserved map[string]int
}

// NewInventory returns an empty inventory.
func NewInventory() *Inventory {
	return &Inventory{stock: map[string]int{}, reserved: map[string]int{}}
}

// Restock adds n units of a SKU.
func (inv *Inventory) Restock(sku string, n int) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	inv.stock[sku] += n
}

// Available is the stock not reserved.
func (inv *Inventory) Available(sku string) int {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.stock[sku] - inv.reserved[sku]
}

// Reserve holds n units for an order, or fails without changing anything.
func (inv *Inventory) Reserve(sku string, n int) error {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	if free := inv.stock[sku] - inv.reserved[sku]; free < n {
		return fmt.Errorf("only %d of %s available", free, sku)
	}
	inv.reserved[sku] += n
	return nil
}

// Release gives back reserved units (an order was cancelled).
func (inv *Inventory) Release(sku string, n int) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	inv.reserved[sku] = max(inv.reserved[sku]-n, 0)
}

// Commit turns reserved units into a sale: they leave stock.
func (inv *Inventory) Commit(sku string, n int) error {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	if inv.reserved[sku] < n {
		return fmt.Errorf("only %d of %s reserved", inv.reserved[sku], sku)
	}
	inv.reserved[sku] -= n
	inv.stock[sku] -= n
	return nil
}

// ReserveCart reserves every line of a cart, all or nothing.
func (inv *Inventory) ReserveCart(c *Cart) error {
	var done []Line
	for _, l := range c.Lines() {
		if err := inv.Reserve(l.Product.SKU, l.Qty); err != nil {
			for _, d := range done {
				inv.Release(d.Product.SKU, d.Qty)
			}
			return err
		}
		done = append(done, l)
	}
	return nil
}
