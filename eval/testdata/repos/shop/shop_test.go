package shop

import (
	"strings"
	"testing"
)

func testCatalog() *Catalog {
	return NewCatalog(
		Product{SKU: "APL", Name: "Apples (1 lb)", Price: Dollars(1, 99), Tags: []string{"fruit", "food"}},
		Product{SKU: "BRD", Name: "Bread", Price: Dollars(3, 49), Tags: []string{"bakery", "food"}},
		Product{SKU: "MUG", Name: "Coffee mug", Price: Dollars(8, 0), Tags: []string{"kitchen"}, Taxable: true},
		Product{SKU: "PAN", Name: "Frying pan", Price: Dollars(24, 95), Tags: []string{"kitchen"}, Taxable: true},
		Product{SKU: "TEA", Name: "Green tea", Price: Dollars(4, 25), Tags: []string{"food", "drinks"}},
	)
}

func TestMoney(t *testing.T) {
	if s := Dollars(1234, 5).String(); s != "$1234.05" {
		t.Errorf("String = %q", s)
	}
	if s := Money(-50).String(); s != "-$0.50" {
		t.Errorf("negative = %q", s)
	}
	for in, want := range map[string]Money{"12.34": 1234, "$3": 300, "-$0.5": -50, "0.07": 7} {
		got, err := ParseMoney(in)
		if err != nil || got != want {
			t.Errorf("ParseMoney(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseMoney("1.234"); err == nil {
		t.Error("ParseMoney accepted three decimals")
	}
	if p := Money(1999).Percent(10); p != 200 {
		t.Errorf("10%% of $19.99 = %v", p)
	}
}

func TestCatalog(t *testing.T) {
	c := testCatalog()
	p, err := c.Find("mug")
	if err != nil || p.Name != "Coffee mug" {
		t.Fatalf("Find(mug) = %v, %v", p, err)
	}
	if _, err := c.Find("nope"); err != ErrNotFound {
		t.Errorf("Find(nope) err = %v", err)
	}
	var names []string
	for _, p := range c.Tagged("FOOD") {
		names = append(names, p.SKU)
	}
	if strings.Join(names, ",") != "APL,BRD,TEA" {
		t.Errorf("Tagged(food) = %v", names)
	}
}

func TestCart(t *testing.T) {
	c := NewCart(testCatalog())
	must(t, c.AddItem("apl", 3))
	must(t, c.AddItem("MUG", 2))
	must(t, c.AddItem("APL", 1))
	if err := c.AddItem("XYZ", 1); err == nil {
		t.Error("added an unknown SKU")
	}
	if sub := c.Subtotal(); sub != Dollars(23, 96) {
		t.Fatalf("subtotal = %v", sub)
	}
	must(t, c.Remove("APL", 4))
	if len(c.Lines()) != 1 {
		t.Errorf("lines after remove = %v", c.Lines())
	}
}

func TestDiscounts(t *testing.T) {
	c := NewCart(testCatalog())
	must(t, c.AddItem("MUG", 3))
	must(t, c.AddItem("TEA", 2))
	d, err := ParseCoupon("bogo:mug")
	must(t, err)
	c.ApplyDiscount(d)
	if off := c.DiscountTotal(); off != Dollars(8, 0) {
		t.Errorf("BOGO on 3 mugs = %v", off)
	}
	d, err = ParseCoupon("SAVE10")
	must(t, err)
	c.ApplyDiscount(d)
	// $32.50 subtotal, $8 off, then 10% of $24.50.
	if off := c.DiscountTotal(); off != Dollars(10, 45) {
		t.Errorf("BOGO + SAVE10 = %v", off)
	}
	if _, err := ParseCoupon("SAVE0"); err == nil {
		t.Error("SAVE0 accepted")
	}
	tag, err := ParseCoupon("tag20:drinks")
	must(t, err)
	if got := tag.Amount(c.Lines(), Dollars(100, 0)); got != Dollars(1, 70) {
		t.Errorf("TAG20:drinks = %v", got)
	}
}

func TestTax(t *testing.T) {
	c := NewCart(testCatalog())
	must(t, c.AddItem("PAN", 1)) // taxable $24.95
	must(t, c.AddItem("BRD", 1)) // exempt
	tax, err := c.Tax("CA")
	must(t, err)
	if tax != 181 { // 7.25% of 24.95 = 1.808875
		t.Errorf("CA tax = %v", tax)
	}
	total, err := c.Total("ca")
	must(t, err)
	if total != Dollars(30, 25) {
		t.Errorf("total = %v", total)
	}
	if tax, _ := c.Tax("OR"); tax != 0 {
		t.Errorf("OR tax = %v", tax)
	}
	if _, err := c.Tax("ZZ"); err == nil {
		t.Error("unknown region accepted")
	}
	// 6.25% of $8.00 = $0.50 exactly; 6.25% of $0.08 = 0.5 cent rounds up.
	if got := ApplyTax(800, 6.25); got != 50 {
		t.Errorf("ApplyTax(8.00, 6.25) = %v", got)
	}
	if got := ApplyTax(8, 6.25); got != 1 {
		t.Errorf("ApplyTax(0.08, 6.25) = %v", got)
	}
}

func TestInventory(t *testing.T) {
	inv := NewInventory()
	inv.Restock("MUG", 3)
	inv.Restock("PAN", 1)
	c := NewCart(testCatalog())
	must(t, c.AddItem("MUG", 2))
	must(t, c.AddItem("PAN", 2))
	if err := inv.ReserveCart(c); err == nil {
		t.Fatal("reserved more pans than in stock")
	}
	if inv.Available("MUG") != 3 {
		t.Errorf("failed ReserveCart kept a reservation: %d mugs free", inv.Available("MUG"))
	}
	must(t, inv.Reserve("MUG", 2))
	must(t, inv.Commit("MUG", 2))
	if inv.Available("MUG") != 1 {
		t.Errorf("after sale: %d mugs", inv.Available("MUG"))
	}
}

func TestReports(t *testing.T) {
	sales := []Sale{
		{StoreID: "CA001", SKU: "MUG", Qty: 3, Revenue: Dollars(24, 0)},
		{StoreID: "NY023", SKU: "PAN", Qty: 1, Revenue: Dollars(1249, 50)},
		{StoreID: "CA002", SKU: "TEA", Qty: 3, Revenue: Dollars(12, 75)},
		{StoreID: "XX999", SKU: "MUG", Qty: 1, Revenue: Dollars(8, 0)},
	}
	if got := strings.Join(TopSellers(sales, 2), ","); got != "MUG,TEA" {
		t.Errorf("TopSellers = %s", got)
	}
	rep := RegionReport(sales)
	if !strings.HasPrefix(rep, "NY  $1,249.50\nCA  $36.75\n") || !strings.Contains(rep, "??  $8.00") {
		t.Errorf("RegionReport:\n%s", rep)
	}
	if got := groupThousands(Dollars(1234567, 89)); got != "$1,234,567.89" {
		t.Errorf("groupThousands = %s", got)
	}
	st, ok := StoreByID("ca001")
	if !ok || st.Region != "CA" {
		t.Fatalf("StoreByID = %v, %v", st, ok)
	}
	late := Store{Opens: 22, Closes: 6}
	if !late.OpenAt(23) || !late.OpenAt(2) || late.OpenAt(12) {
		t.Error("OpenAt past midnight")
	}
	c := NewCart(testCatalog())
	must(t, c.AddItem("MUG", 1))
	r, err := Receipt(c, "CA001")
	must(t, err)
	if !strings.Contains(r, "1 x Coffee mug") || !strings.Contains(r, "TOTAL") {
		t.Errorf("receipt:\n%s", r)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
