package shop

import (
	"fmt"
	"sort"
	"strings"
)

// Receipt renders a cart as a plain-text receipt for a store.
func Receipt(c *Cart, storeID string) (string, error) {
	st, ok := StoreByID(storeID)
	if !ok {
		return "", fmt.Errorf("unknown store %q", storeID)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s — %s, %s\n", st.Name, st.City, st.Region)
	b.WriteString(strings.Repeat("-", receiptWidth) + "\n")
	for _, l := range c.Lines() {
		b.WriteString(receiptLine(fmt.Sprintf("%d x %s", l.Qty, l.Product.Name), l.Total()))
	}
	b.WriteString(strings.Repeat("-", receiptWidth) + "\n")
	b.WriteString(receiptLine("Subtotal", c.Subtotal()))
	for _, d := range c.discounts {
		b.WriteString(receiptLine("  "+d.Describe(), 0))
	}
	if off := c.DiscountTotal(); off > 0 {
		b.WriteString(receiptLine("Discounts", -off))
	}
	tax, err := c.Tax(st.Region)
	if err != nil {
		return "", err
	}
	b.WriteString(receiptLine("Tax", tax))
	total, _ := c.Total(st.Region)
	b.WriteString(receiptLine("TOTAL", total))
	return b.String(), nil
}

const receiptWidth = 40

// receiptLine pads label and amount to receiptWidth. A zero amount prints
// the label alone.
func receiptLine(label string, amount Money) string {
	if amount == 0 && label != "Tax" {
		return label + "\n"
	}
	amt := amount.String()
	pad := receiptWidth - len(label) - len(amt)
	if pad < 1 {
		pad = 1
	}
	return label + strings.Repeat(" ", pad) + amt + "\n"
}

// Sale is one completed order line, for reports.
type Sale struct {
	StoreID string
	SKU     string
	Qty     int
	Revenue Money
}

// TopSellers returns the n SKUs with the most units sold, most first; ties
// go to the higher revenue, then the SKU.
func TopSellers(sales []Sale, n int) []string {
	type agg struct {
		sku     string
		qty     int
		revenue Money
	}
	by := map[string]*agg{}
	for _, s := range sales {
		a := by[s.SKU]
		if a == nil {
			a = &agg{sku: s.SKU}
			by[s.SKU] = a
		}
		a.qty += s.Qty
		a.revenue += s.Revenue
	}
	list := make([]*agg, 0, len(by))
	for _, a := range by {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].qty != list[j].qty {
			return list[i].qty > list[j].qty
		}
		if list[i].revenue != list[j].revenue {
			return list[i].revenue > list[j].revenue
		}
		return list[i].sku < list[j].sku
	})
	var out []string
	for i := 0; i < len(list) && i < n; i++ {
		out = append(out, list[i].sku)
	}
	return out
}

// RevenueByRegion sums revenue per region of the selling store. Sales from
// unknown stores are counted under "??".
func RevenueByRegion(sales []Sale) map[string]Money {
	out := map[string]Money{}
	for _, s := range sales {
		region := "??"
		if st, ok := StoreByID(s.StoreID); ok {
			region = st.Region
		}
		out[region] += s.Revenue
	}
	return out
}

// RegionReport renders RevenueByRegion as lines "CA  $1,234.56", sorted by
// revenue, highest first.
func RegionReport(sales []Sale) string {
	rev := RevenueByRegion(sales)
	regions := make([]string, 0, len(rev))
	for r := range rev {
		regions = append(regions, r)
	}
	sort.Slice(regions, func(i, j int) bool {
		if rev[regions[i]] != rev[regions[j]] {
			return rev[regions[i]] > rev[regions[j]]
		}
		return regions[i] < regions[j]
	})
	var b strings.Builder
	for _, r := range regions {
		fmt.Fprintf(&b, "%-4s%s\n", r, groupThousands(rev[r]))
	}
	return b.String()
}

// groupThousands formats m like String, with commas between thousands:
// "$1,234,567.89".
func groupThousands(m Money) string {
	s := m.String()
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	s = strings.TrimPrefix(s, "$")
	whole, cents, _ := strings.Cut(s, ".")
	var parts []string
	for len(whole) > 3 {
		parts = append([]string{whole[len(whole)-3:]}, parts...)
		whole = whole[:len(whole)-3]
	}
	parts = append([]string{whole}, parts...)
	return sign + "$" + strings.Join(parts, ",") + "." + cents
}

// Store is a physical shop.
type Store struct {
	ID     string
	Name   string
	City   string
	Region string
	// Opens and Closes are hours of the day, 0-24.
	Opens, Closes int
}

// StoreByID looks a store up by its ID.
func StoreByID(id string) (Store, bool) {
	for _, s := range stores {
		if strings.EqualFold(s.ID, id) {
			return s, true
		}
	}
	return Store{}, false
}

// OpenAt reports whether the store is open at hour h (0-23).
func (s Store) OpenAt(h int) bool {
	if s.Opens <= s.Closes {
		return h >= s.Opens && h < s.Closes
	}
	return h >= s.Opens || h < s.Closes // open past midnight
}

// StoresIn returns the stores of a region, sorted by ID.
func StoresIn(region string) []Store {
	var out []Store
	for _, s := range stores {
		if strings.EqualFold(s.Region, region) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// stores is every store the chain runs.
var stores = []Store{
	{ID: "CA001", Name: "Shop Los Angeles Corner", City: "Los Angeles", Region: "CA", Opens: 7, Closes: 22},
	{ID: "CA002", Name: "Shop Los Angeles Market", City: "Los Angeles", Region: "CA", Opens: 6, Closes: 23},
	{ID: "CA003", Name: "Shop Los Angeles Corner", City: "Los Angeles", Region: "CA", Opens: 8, Closes: 23},
	{ID: "CA004", Name: "Shop San Diego Market", City: "San Diego", Region: "CA", Opens: 7, Closes: 18},
	{ID: "CA005", Name: "Shop San Diego Market", City: "San Diego", Region: "CA", Opens: 9, Closes: 22},
	{ID: "CA006", Name: "Shop San Diego Uptown", City: "San Diego", Region: "CA", Opens: 7, Closes: 18},
	{ID: "CA007", Name: "Shop San Diego Riverside", City: "San Diego", Region: "CA", Opens: 9, Closes: 18},
	{ID: "CA008", Name: "Shop San Jose Riverside", City: "San Jose", Region: "CA", Opens: 7, Closes: 2},
	{ID: "CA009", Name: "Shop San Jose Riverside", City: "San Jose", Region: "CA", Opens: 6, Closes: 23},
	{ID: "CA010", Name: "Shop Fresno Corner", City: "Fresno", Region: "CA", Opens: 6, Closes: 20},
	{ID: "CA011", Name: "Shop Fresno Express", City: "Fresno", Region: "CA", Opens: 10, Closes: 20},
	{ID: "CA012", Name: "Shop Fresno Uptown", City: "Fresno", Region: "CA", Opens: 9, Closes: 20},
	{ID: "CA013", Name: "Shop Oakland Uptown", City: "Oakland", Region: "CA", Opens: 10, Closes: 21},
	{ID: "CA014", Name: "Shop Oakland Depot", City: "Oakland", Region: "CA", Opens: 22, Closes: 6},
	{ID: "CA015", Name: "Shop Sacramento Outlet", City: "Sacramento", Region: "CA", Opens: 10, Closes: 23},
	{ID: "CA016", Name: "Shop Sacramento Uptown", City: "Sacramento", Region: "CA", Opens: 8, Closes: 18},
	{ID: "NY017", Name: "Shop New York Corner", City: "New York", Region: "NY", Opens: 6, Closes: 23},
	{ID: "NY018", Name: "Shop New York Harbor", City: "New York", Region: "NY", Opens: 10, Closes: 20},
	{ID: "NY019", Name: "Shop New York Uptown", City: "New York", Region: "NY", Opens: 22, Closes: 6},
	{ID: "NY020", Name: "Shop New York Harbor", City: "New York", Region: "NY", Opens: 9, Closes: 21},
	{ID: "NY021", Name: "Shop Buffalo Express", City: "Buffalo", Region: "NY", Opens: 9, Closes: 21},
	{ID: "NY022", Name: "Shop Buffalo Outlet", City: "Buffalo", Region: "NY", Opens: 7, Closes: 20},
	{ID: "NY023", Name: "Shop Buffalo Express", City: "Buffalo", Region: "NY", Opens: 6, Closes: 23},
	{ID: "NY024", Name: "Shop Buffalo Plaza", City: "Buffalo", Region: "NY", Opens: 10, Closes: 22},
	{ID: "NY025", Name: "Shop Rochester Riverside", City: "Rochester", Region: "NY", Opens: 9, Closes: 21},
	{ID: "NY026", Name: "Shop Rochester Uptown", City: "Rochester", Region: "NY", Opens: 6, Closes: 18},
	{ID: "NY027", Name: "Shop Rochester Plaza", City: "Rochester", Region: "NY", Opens: 9, Closes: 20},
	{ID: "NY028", Name: "Shop Rochester Central", City: "Rochester", Region: "NY", Opens: 7, Closes: 22},
	{ID: "NY029", Name: "Shop Albany Market", City: "Albany", Region: "NY", Opens: 22, Closes: 6},
	{ID: "NY030", Name: "Shop Albany Plaza", City: "Albany", Region: "NY", Opens: 10, Closes: 23},
	{ID: "NY031", Name: "Shop Syracuse Plaza", City: "Syracuse", Region: "NY", Opens: 22, Closes: 6},
	{ID: "NY032", Name: "Shop Syracuse Riverside", City: "Syracuse", Region: "NY", Opens: 10, Closes: 22},
	{ID: "NY033", Name: "Shop Syracuse Market", City: "Syracuse", Region: "NY", Opens: 9, Closes: 18},
	{ID: "TX034", Name: "Shop Houston Market", City: "Houston", Region: "TX", Opens: 9, Closes: 2},
	{ID: "TX035", Name: "Shop Houston Express", City: "Houston", Region: "TX", Opens: 6, Closes: 2},
	{ID: "TX036", Name: "Shop Houston Riverside", City: "Houston", Region: "TX", Opens: 22, Closes: 6},
	{ID: "TX037", Name: "Shop Dallas Central", City: "Dallas", Region: "TX", Opens: 9, Closes: 21},
	{ID: "TX038", Name: "Shop Dallas Plaza", City: "Dallas", Region: "TX", Opens: 22, Closes: 6},
	{ID: "TX039", Name: "Shop Dallas Plaza", City: "Dallas", Region: "TX", Opens: 6, Closes: 22},
	{ID: "TX040", Name: "Shop Dallas Market", City: "Dallas", Region: "TX", Opens: 7, Closes: 23},
	{ID: "TX041", Name: "Shop Austin Express", City: "Austin", Region: "TX", Opens: 6, Closes: 20},
	{ID: "TX042", Name: "Shop Austin Outlet", City: "Austin", Region: "TX", Opens: 7, Closes: 2},
	{ID: "TX043", Name: "Shop Austin Harbor", City: "Austin", Region: "TX", Opens: 9, Closes: 22},
	{ID: "TX044", Name: "Shop El Paso Central", City: "El Paso", Region: "TX", Opens: 7, Closes: 22},
	{ID: "TX045", Name: "Shop El Paso Depot", City: "El Paso", Region: "TX", Opens: 10, Closes: 21},
	{ID: "TX046", Name: "Shop San Antonio Central", City: "San Antonio", Region: "TX", Opens: 10, Closes: 21},
	{ID: "TX047", Name: "Shop San Antonio Central", City: "San Antonio", Region: "TX", Opens: 8, Closes: 2},
	{ID: "TX048", Name: "Shop San Antonio Market", City: "San Antonio", Region: "TX", Opens: 7, Closes: 20},
	{ID: "WA049", Name: "Shop Seattle Outlet", City: "Seattle", Region: "WA", Opens: 7, Closes: 20},
	{ID: "WA050", Name: "Shop Seattle Riverside", City: "Seattle", Region: "WA", Opens: 6, Closes: 22},
	{ID: "WA051", Name: "Shop Spokane Corner", City: "Spokane", Region: "WA", Opens: 8, Closes: 21},
	{ID: "WA052", Name: "Shop Spokane Uptown", City: "Spokane", Region: "WA", Opens: 7, Closes: 22},
	{ID: "WA053", Name: "Shop Tacoma Plaza", City: "Tacoma", Region: "WA", Opens: 10, Closes: 23},
	{ID: "WA054", Name: "Shop Tacoma Uptown", City: "Tacoma", Region: "WA", Opens: 7, Closes: 2},
	{ID: "WA055", Name: "Shop Tacoma Corner", City: "Tacoma", Region: "WA", Opens: 10, Closes: 2},
	{ID: "WA056", Name: "Shop Bellevue Uptown", City: "Bellevue", Region: "WA", Opens: 22, Closes: 6},
	{ID: "WA057", Name: "Shop Bellevue Central", City: "Bellevue", Region: "WA", Opens: 9, Closes: 22},
	{ID: "WA058", Name: "Shop Bellevue Harbor", City: "Bellevue", Region: "WA", Opens: 9, Closes: 18},
	{ID: "FL059", Name: "Shop Miami Outlet", City: "Miami", Region: "FL", Opens: 9, Closes: 18},
	{ID: "FL060", Name: "Shop Miami Harbor", City: "Miami", Region: "FL", Opens: 6, Closes: 20},
	{ID: "FL061", Name: "Shop Miami Plaza", City: "Miami", Region: "FL", Opens: 7, Closes: 18},
	{ID: "FL062", Name: "Shop Miami Market", City: "Miami", Region: "FL", Opens: 10, Closes: 18},
	{ID: "FL063", Name: "Shop Tampa Uptown", City: "Tampa", Region: "FL", Opens: 10, Closes: 20},
	{ID: "FL064", Name: "Shop Tampa Riverside", City: "Tampa", Region: "FL", Opens: 6, Closes: 21},
	{ID: "FL065", Name: "Shop Orlando Riverside", City: "Orlando", Region: "FL", Opens: 6, Closes: 20},
	{ID: "FL066", Name: "Shop Orlando Express", City: "Orlando", Region: "FL", Opens: 9, Closes: 20},
	{ID: "FL067", Name: "Shop Jacksonville Harbor", City: "Jacksonville", Region: "FL", Opens: 10, Closes: 21},
	{ID: "FL068", Name: "Shop Jacksonville Harbor", City: "Jacksonville", Region: "FL", Opens: 6, Closes: 18},
	{ID: "FL069", Name: "Shop Jacksonville Harbor", City: "Jacksonville", Region: "FL", Opens: 9, Closes: 22},
	{ID: "IL070", Name: "Shop Chicago Market", City: "Chicago", Region: "IL", Opens: 6, Closes: 20},
	{ID: "IL071", Name: "Shop Chicago Plaza", City: "Chicago", Region: "IL", Opens: 22, Closes: 6},
	{ID: "IL072", Name: "Shop Chicago Express", City: "Chicago", Region: "IL", Opens: 22, Closes: 6},
	{ID: "IL073", Name: "Shop Peoria Depot", City: "Peoria", Region: "IL", Opens: 22, Closes: 6},
	{ID: "IL074", Name: "Shop Peoria Outlet", City: "Peoria", Region: "IL", Opens: 10, Closes: 18},
	{ID: "IL075", Name: "Shop Peoria Depot", City: "Peoria", Region: "IL", Opens: 10, Closes: 21},
	{ID: "IL076", Name: "Shop Springfield Uptown", City: "Springfield", Region: "IL", Opens: 10, Closes: 18},
	{ID: "IL077", Name: "Shop Springfield Market", City: "Springfield", Region: "IL", Opens: 8, Closes: 2},
	{ID: "IL078", Name: "Shop Springfield Express", City: "Springfield", Region: "IL", Opens: 22, Closes: 6},
	{ID: "IL079", Name: "Shop Springfield Depot", City: "Springfield", Region: "IL", Opens: 10, Closes: 21},
	{ID: "PA080", Name: "Shop Philadelphia Uptown", City: "Philadelphia", Region: "PA", Opens: 7, Closes: 23},
	{ID: "PA081", Name: "Shop Philadelphia Outlet", City: "Philadelphia", Region: "PA", Opens: 10, Closes: 21},
	{ID: "PA082", Name: "Shop Philadelphia Outlet", City: "Philadelphia", Region: "PA", Opens: 10, Closes: 20},
	{ID: "PA083", Name: "Shop Pittsburgh Outlet", City: "Pittsburgh", Region: "PA", Opens: 22, Closes: 6},
	{ID: "PA084", Name: "Shop Pittsburgh Harbor", City: "Pittsburgh", Region: "PA", Opens: 7, Closes: 23},
	{ID: "PA085", Name: "Shop Pittsburgh Corner", City: "Pittsburgh", Region: "PA", Opens: 8, Closes: 2},
	{ID: "PA086", Name: "Shop Erie Express", City: "Erie", Region: "PA", Opens: 8, Closes: 22},
	{ID: "PA087", Name: "Shop Erie Riverside", City: "Erie", Region: "PA", Opens: 7, Closes: 2},
	{ID: "OH088", Name: "Shop Columbus Plaza", City: "Columbus", Region: "OH", Opens: 9, Closes: 2},
	{ID: "OH089", Name: "Shop Columbus Outlet", City: "Columbus", Region: "OH", Opens: 8, Closes: 18},
	{ID: "OH090", Name: "Shop Columbus Harbor", City: "Columbus", Region: "OH", Opens: 6, Closes: 20},
	{ID: "OH091", Name: "Shop Cleveland Harbor", City: "Cleveland", Region: "OH", Opens: 8, Closes: 20},
	{ID: "OH092", Name: "Shop Cleveland Corner", City: "Cleveland", Region: "OH", Opens: 10, Closes: 23},
	{ID: "OH093", Name: "Shop Cincinnati Plaza", City: "Cincinnati", Region: "OH", Opens: 22, Closes: 6},
	{ID: "OH094", Name: "Shop Cincinnati Market", City: "Cincinnati", Region: "OH", Opens: 22, Closes: 6},
	{ID: "OH095", Name: "Shop Cincinnati Market", City: "Cincinnati", Region: "OH", Opens: 22, Closes: 6},
	{ID: "OH096", Name: "Shop Toledo Outlet", City: "Toledo", Region: "OH", Opens: 22, Closes: 6},
	{ID: "OH097", Name: "Shop Toledo Central", City: "Toledo", Region: "OH", Opens: 9, Closes: 20},
	{ID: "OH098", Name: "Shop Toledo Plaza", City: "Toledo", Region: "OH", Opens: 22, Closes: 6},
	{ID: "GA099", Name: "Shop Atlanta Central", City: "Atlanta", Region: "GA", Opens: 22, Closes: 6},
	{ID: "GA100", Name: "Shop Atlanta Market", City: "Atlanta", Region: "GA", Opens: 9, Closes: 22},
	{ID: "GA101", Name: "Shop Savannah Depot", City: "Savannah", Region: "GA", Opens: 7, Closes: 20},
	{ID: "GA102", Name: "Shop Savannah Riverside", City: "Savannah", Region: "GA", Opens: 6, Closes: 20},
	{ID: "GA103", Name: "Shop Savannah Depot", City: "Savannah", Region: "GA", Opens: 9, Closes: 2},
	{ID: "GA104", Name: "Shop Savannah Harbor", City: "Savannah", Region: "GA", Opens: 10, Closes: 23},
	{ID: "GA105", Name: "Shop Augusta Uptown", City: "Augusta", Region: "GA", Opens: 8, Closes: 20},
	{ID: "GA106", Name: "Shop Augusta Corner", City: "Augusta", Region: "GA", Opens: 10, Closes: 20},
	{ID: "GA107", Name: "Shop Augusta Market", City: "Augusta", Region: "GA", Opens: 6, Closes: 2},
	{ID: "GA108", Name: "Shop Augusta Depot", City: "Augusta", Region: "GA", Opens: 10, Closes: 2},
	{ID: "NC109", Name: "Shop Charlotte Corner", City: "Charlotte", Region: "NC", Opens: 7, Closes: 20},
	{ID: "NC110", Name: "Shop Charlotte Express", City: "Charlotte", Region: "NC", Opens: 8, Closes: 20},
	{ID: "NC111", Name: "Shop Charlotte Riverside", City: "Charlotte", Region: "NC", Opens: 10, Closes: 20},
	{ID: "NC112", Name: "Shop Raleigh Central", City: "Raleigh", Region: "NC", Opens: 8, Closes: 23},
	{ID: "NC113", Name: "Shop Raleigh Plaza", City: "Raleigh", Region: "NC", Opens: 7, Closes: 18},
	{ID: "NC114", Name: "Shop Raleigh Riverside", City: "Raleigh", Region: "NC", Opens: 9, Closes: 2},
	{ID: "NC115", Name: "Shop Durham Depot", City: "Durham", Region: "NC", Opens: 9, Closes: 23},
	{ID: "NC116", Name: "Shop Durham Uptown", City: "Durham", Region: "NC", Opens: 10, Closes: 20},
	{ID: "NC117", Name: "Shop Durham Harbor", City: "Durham", Region: "NC", Opens: 10, Closes: 18},
	{ID: "NC118", Name: "Shop Durham Corner", City: "Durham", Region: "NC", Opens: 7, Closes: 23},
	{ID: "OR119", Name: "Shop Portland Harbor", City: "Portland", Region: "OR", Opens: 7, Closes: 20},
	{ID: "OR120", Name: "Shop Portland Market", City: "Portland", Region: "OR", Opens: 10, Closes: 2},
	{ID: "OR121", Name: "Shop Eugene Uptown", City: "Eugene", Region: "OR", Opens: 6, Closes: 21},
	{ID: "OR122", Name: "Shop Eugene Harbor", City: "Eugene", Region: "OR", Opens: 10, Closes: 23},
	{ID: "OR123", Name: "Shop Eugene Corner", City: "Eugene", Region: "OR", Opens: 6, Closes: 23},
	{ID: "OR124", Name: "Shop Eugene Express", City: "Eugene", Region: "OR", Opens: 7, Closes: 20},
	{ID: "OR125", Name: "Shop Salem Harbor", City: "Salem", Region: "OR", Opens: 6, Closes: 23},
	{ID: "OR126", Name: "Shop Salem Market", City: "Salem", Region: "OR", Opens: 10, Closes: 18},
	{ID: "MT127", Name: "Shop Billings Uptown", City: "Billings", Region: "MT", Opens: 8, Closes: 23},
	{ID: "MT128", Name: "Shop Billings Outlet", City: "Billings", Region: "MT", Opens: 10, Closes: 23},
	{ID: "MT129", Name: "Shop Billings Express", City: "Billings", Region: "MT", Opens: 22, Closes: 6},
	{ID: "MT130", Name: "Shop Missoula Harbor", City: "Missoula", Region: "MT", Opens: 10, Closes: 23},
	{ID: "MT131", Name: "Shop Missoula Uptown", City: "Missoula", Region: "MT", Opens: 10, Closes: 20},
	{ID: "MT132", Name: "Shop Missoula Outlet", City: "Missoula", Region: "MT", Opens: 8, Closes: 23},
	{ID: "NH133", Name: "Shop Manchester Market", City: "Manchester", Region: "NH", Opens: 7, Closes: 22},
	{ID: "NH134", Name: "Shop Manchester Plaza", City: "Manchester", Region: "NH", Opens: 9, Closes: 22},
	{ID: "NH135", Name: "Shop Manchester Outlet", City: "Manchester", Region: "NH", Opens: 6, Closes: 2},
	{ID: "NH136", Name: "Shop Nashua Express", City: "Nashua", Region: "NH", Opens: 6, Closes: 20},
	{ID: "NH137", Name: "Shop Nashua Plaza", City: "Nashua", Region: "NH", Opens: 6, Closes: 20},
	{ID: "NH138", Name: "Shop Nashua Depot", City: "Nashua", Region: "NH", Opens: 7, Closes: 21},
	{ID: "DE139", Name: "Shop Wilmington Market", City: "Wilmington", Region: "DE", Opens: 7, Closes: 2},
	{ID: "DE140", Name: "Shop Wilmington Depot", City: "Wilmington", Region: "DE", Opens: 9, Closes: 22},
	{ID: "DE141", Name: "Shop Wilmington Outlet", City: "Wilmington", Region: "DE", Opens: 22, Closes: 6},
	{ID: "DE142", Name: "Shop Dover Central", City: "Dover", Region: "DE", Opens: 22, Closes: 6},
	{ID: "DE143", Name: "Shop Dover Plaza", City: "Dover", Region: "DE", Opens: 10, Closes: 22},
}
