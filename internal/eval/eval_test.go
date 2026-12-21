package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testDir = "../../eval/testdata"

// solutions solve each task, to check that the tasks fail as given and
// pass when done right.
var solutions = map[string][]Patch{
	"fix-rounding":    {{File: "money.go", Old: "\treturn Money(v)\n}", New: "\treturn Money(v + 0.5)\n}"}},
	"fix-top-sellers": {{File: "report.go", Old: "return list[i].qty < list[j].qty", New: "return list[i].qty > list[j].qty"}},
	"add-fixed-coupon": {
		{File: "discount.go", Old: "// ParseCoupon turns", New: `// FixedOff takes a fixed amount off the order.
type FixedOff struct {
	Value Money
}

func (d FixedOff) Amount(_ []Line, remaining Money) Money {
	if remaining <= 0 || d.Value <= 0 {
		return 0
	}
	return min(d.Value, remaining)
}

func (d FixedOff) Describe() string { return d.Value.String() + " off" }

// ParseCoupon turns`},
		{File: "discount.go", Old: "\tcase kind == \"BOGO\"", New: `	case strings.HasPrefix(kind, "OFF"):
		n, err := strconv.Atoi(strings.TrimPrefix(kind, "OFF"))
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("bad coupon %q", code)
		}
		return FixedOff{Value: Dollars(int64(n), 0)}, nil
	case kind == "BOGO"`},
	},
	"checkout-order": {
		{File: "inventory.go", Old: `	var done []Line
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
}`, New: `	var done []Line
	for _, l := range c.Lines() {
		if err := inv.Reserve(l.Product.SKU, l.Qty); err != nil {
			inv.ReleaseCart(done)
			return err
		}
		done = append(done, l)
	}
	return nil
}

// ReleaseCart releases the reserved units of lines.
func (inv *Inventory) ReleaseCart(lines []Line) {
	for _, l := range lines {
		inv.Release(l.Product.SKU, l.Qty)
	}
}

// Order is a checked-out cart.
type Order struct {
	Lines                           []Line
	Subtotal, Discount, Tax, Total Money
	Region                          string
}

// Checkout reserves the cart in inv and returns its order.
func Checkout(c *Cart, inv *Inventory, region string) (Order, error) {
	lines := c.Lines()
	if len(lines) == 0 {
		return Order{}, fmt.Errorf("empty cart")
	}
	if err := inv.ReserveCart(c); err != nil {
		return Order{}, err
	}
	tax, err := c.Tax(region)
	if err != nil {
		inv.ReleaseCart(lines)
		return Order{}, err
	}
	total, _ := c.Total(region)
	return Order{Lines: lines, Subtotal: c.Subtotal(), Discount: c.DiscountTotal(), Tax: tax, Total: total, Region: region}, nil
}

// Complete commits the order's units.
func (o Order) Complete(inv *Inventory) error {
	for _, l := range o.Lines {
		if err := inv.Commit(l.Product.SKU, l.Qty); err != nil {
			return err
		}
	}
	return nil
}

// Cancel releases the order's units.
func (o Order) Cancel(inv *Inventory) { inv.ReleaseCart(o.Lines) }`},
	},
	"qty-limit": {
		{File: "catalog.go", Old: "\tTaxable bool\n}", New: "\tTaxable bool\n\t// MaxPerOrder caps the quantity per order (0 = no limit).\n\tMaxPerOrder int\n}\n\n// ErrQtyLimit is returned for a quantity over a product's limit.\nvar ErrQtyLimit = errors.New(\"over the limit per order\")"},
		{File: "cart.go", Old: "\tif l, ok := c.lines[p.SKU]; ok {\n\t\tl.Qty += qty", New: "\thave := 0\n\tif l, ok := c.lines[p.SKU]; ok {\n\t\thave = l.Qty\n\t}\n\tif p.MaxPerOrder > 0 && have+qty > p.MaxPerOrder {\n\t\treturn fmt.Errorf(\"add %s: %w\", sku, ErrQtyLimit)\n\t}\n\tif l, ok := c.lines[p.SKU]; ok {\n\t\tl.Qty += qty"},
		{File: "inventory.go", Old: "\tvar done []Line\n", New: "\tfor _, l := range c.Lines() {\n\t\tif l.Product.MaxPerOrder > 0 && l.Qty > l.Product.MaxPerOrder {\n\t\t\treturn fmt.Errorf(\"%s: %w\", l.Product.SKU, ErrQtyLimit)\n\t\t}\n\t}\n\tvar done []Line\n"},
		{File: "report.go", Old: "b.WriteString(receiptLine(fmt.Sprintf(\"%d x %s\", l.Qty, l.Product.Name), l.Total()))", New: "name := l.Product.Name\n\t\tif l.Product.MaxPerOrder > 0 {\n\t\t\tname += fmt.Sprintf(\" (max %d per order)\", l.Product.MaxPerOrder)\n\t\t}\n\t\tb.WriteString(receiptLine(fmt.Sprintf(\"%d x %s\", l.Qty, name), l.Total()))"},
	},
	"basis-points": {
		{File: "money.go", Old: `// Percent returns p percent of m, rounded half away from zero.
func (m Money) Percent(p float64) Money { return roundCents(float64(m) * p / 100) }

// roundCents rounds a fractional cent amount half away from zero.
func roundCents(v float64) Money {
	if v < 0 {
		return -Money(-v + 0.5)
	}
	return Money(v + 0.5)
}`, New: `// BasisPoints returns bp/10000 of m, rounded half away from zero.
func (m Money) BasisPoints(bp int64) Money {
	n := int64(m) * bp
	if n < 0 {
		return -Money((-n + 5000) / 10000)
	}
	return Money((n + 5000) / 10000)
}

// percentBP converts a percent to basis points.
func percentBP(p float64) int64 { return int64(math.Round(p * 100)) }`},
		{File: "money.go", Old: "import (\n\t\"fmt\"", New: "import (\n\t\"fmt\"\n\t\"math\""},
		{File: "discount.go", Old: "return remaining.Percent(min(d.Percent, 100))", New: "return remaining.BasisPoints(percentBP(min(d.Percent, 100)))"},
		{File: "discount.go", Old: "return min(base.Percent(min(d.Percent, 100)), remaining)", New: "return min(base.BasisPoints(percentBP(min(d.Percent, 100))), remaining)"},
		{File: "tax.go", Old: "return amount.Percent(rate)", New: "return amount.BasisPoints(percentBP(rate))"},
		{File: "shop_test.go", Old: "Money(1999).Percent(10)", New: "Money(1999).BasisPoints(1000)"},
	},
	"rename-find": {
		{File: "catalog.go", Old: "// Find returns", New: "// Lookup returns"},
		{File: "catalog.go", Old: ") Find(", New: ") Lookup("},
		{File: "cart.go", Old: "p, err := c.catalog.Find(sku)\n\tif err != nil {\n\t\treturn fmt.Errorf(\"add", New: "p, err := c.catalog.Lookup(sku)\n\tif err != nil {\n\t\treturn fmt.Errorf(\"add"},
		{File: "cart.go", Old: "p, err := c.catalog.Find(sku)", New: "p, err := c.catalog.Lookup(sku)"},
		{File: "shop_test.go", Old: "c.Find(\"mug\")", New: "c.Lookup(\"mug\")"},
		{File: "shop_test.go", Old: "c.Find(\"nope\")", New: "c.Lookup(\"nope\")"},
	},
}

func TestTasksFailAsGivenAndPassWhenSolved(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test on each fixture")
	}
	tasks, err := LoadTasks(testDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) < 7 {
		t.Fatalf("%d tasks", len(tasks))
	}
	for _, task := range tasks {
		t.Run(task.Name, func(t *testing.T) {
			sol, ok := solutions[task.Name]
			if !ok {
				t.Fatal("no solution in the test: add one")
			}
			work := filepath.Join(t.TempDir(), "repo")
			if err := Prepare(task, testDir, work); err != nil {
				t.Fatal(err)
			}
			if fail := Verify(context.Background(), task, testDir, work); fail == "" {
				t.Fatal("passes without any change")
			}

			work = filepath.Join(t.TempDir(), "repo")
			if err := Prepare(task, testDir, work); err != nil {
				t.Fatal(err)
			}
			for _, p := range sol {
				path := filepath.Join(work, p.File)
				data, err := os.ReadFile(path)
				if err != nil || !strings.Contains(string(data), p.Old) {
					t.Fatalf("solution patch %q does not apply", p.Old)
				}
				os.WriteFile(path, []byte(strings.Replace(string(data), p.Old, p.New, 1)), 0o644)
			}
			if fail := Verify(context.Background(), task, testDir, work); fail != "" {
				t.Fatalf("solution fails:\n%s", fail)
			}
		})
	}
}

func TestLoadTasksFilter(t *testing.T) {
	ts, err := LoadTasks(testDir, []string{"rename-find"})
	if err != nil || len(ts) != 1 || ts[0].Name != "rename-find" {
		t.Fatalf("got %v, %v", ts, err)
	}
	if _, err := LoadTasks(testDir, []string{"nope"}); err == nil {
		t.Error("unknown task accepted")
	}
}

func TestParseStream(t *testing.T) {
	in := strings.Join([]string{
		`{"type":"init","model":"m1"}`,
		`{"type":"usage","input_tokens":3000,"context_window":8192}`,
		`{"type":"notice","level":"info","text":"✂ Pruned 3 old tool outputs: ~5k → ~2k tokens of 8.2k"}`,
		`{"type":"usage","input_tokens":9000,"subagent":true}`,
		`{"type":"notice","level":"info","text":"📦 Context compacted: ~7k → ~2k tokens of 8.2k"}`,
		`{"type":"notice","level":"warn","text":"The request didn't fit the context window (x)."}`,
		`{"type":"usage","input_tokens":6000,"context_window":8192}`,
		`not json`,
		`{"type":"result","requests":3,"tool_calls":5,"usage":{"input_tokens":18000,"output_tokens":700,"estimated":true},"cost_usd":0.01}`,
	}, "\n")
	var r Result
	if err := parseStream(strings.NewReader(in), &r); err != nil {
		t.Fatal(err)
	}
	if r.Model != "m1" || r.PeakInput != 6000 || r.Prunes != 1 || r.Compactions != 1 || r.Overflows != 1 ||
		r.Requests != 3 || r.ToolCalls != 5 || r.InputTokens != 18000 || !r.Estimated || r.CostUSD != 0.01 {
		t.Fatalf("result = %+v", r)
	}
}

func TestSummary(t *testing.T) {
	s := Summary([]Result{
		{Task: "a", Window: 8192, Passed: true, InputTokens: 10000, PeakInput: 6000, ToolCalls: 4, Seconds: 30},
		{Task: "a", Window: 8192, InputTokens: 20000, PeakInput: 7000, ToolCalls: 8, Seconds: 50},
		{Task: "b", Window: 8192, Passed: true, InputTokens: 3000, ToolCalls: 2, Seconds: 10},
	})
	for _, want := range []string{"| a | 8.2k | 1/2 | 15.0k | 7.0k | 6.0 |", "| **all** | 8.2k | 2/3 |"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
}

func TestParseStreamLeadMode(t *testing.T) {
	in := strings.Join([]string{
		`{"type":"usage","input_tokens":4000,"context_window":8192}`,
		`{"type":"tool_start","id":"1","name":"edit_file"}`,
		`{"type":"tool_result","id":"1","name":"edit_file","result":"Lead mode: this edit changes 9 lines; …","denied":true}`,
		`{"type":"tool_start","id":"2","name":"delegate"}`,
		`{"type":"usage","input_tokens":5000,"subagent":true}`,
		`{"type":"usage","input_tokens":7000,"subagent":true}`,
		`{"type":"tool_result","id":"2","name":"delegate","result":"Worker report: …"}`,
		`{"type":"tool_start","id":"3","name":"delegate"}`,
		`{"type":"usage","input_tokens":4500,"context_window":8192}`,
		`{"type":"result","requests":4,"tool_calls":3,"usage":{"input_tokens":20500,"output_tokens":900}}`,
	}, "\n")
	var r Result
	if err := parseStream(strings.NewReader(in), &r); err != nil {
		t.Fatal(err)
	}
	if r.PeakInput != 4500 || r.SubRequests != 2 || r.SubInputTokens != 12000 || r.PeakSubInput != 7000 ||
		r.Delegations != 2 || r.LeadRefused != 1 {
		t.Fatalf("result = %+v", r)
	}
}

func TestSummaryWithModes(t *testing.T) {
	s := Summary([]Result{
		{Task: "a", Mode: "solo", Window: 8192, Passed: true, InputTokens: 10000, PeakInput: 7000, ToolCalls: 4, Seconds: 30},
		{Task: "a", Mode: "lead", Window: 8192, Passed: true, InputTokens: 20000, SubInputTokens: 15000, PeakInput: 4000, PeakSubInput: 6000, ToolCalls: 3, Delegations: 2, LeadRefused: 1, Seconds: 60},
	})
	for _, want := range []string{
		"| task | mode | window |",
		"| a | solo | 8.2k | 1/1 | 10.0k | – | 7.0k | – | 4.0 | 0.0 | 0 |",
		"| a | lead | 8.2k | 1/1 | 20.0k | 75% | 4.0k | 6.0k | 3.0 | 2.0 | 1 |",
		"| **all** | lead | 8.2k | 1/1 |",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	if strings.Index(s, "| a | solo") > strings.Index(s, "| a | lead") {
		t.Error("solo should come before lead")
	}
}

func TestPrepareHandlesCRLFCheckout(t *testing.T) {
	// A Windows checkout with core.autocrlf has CRLF fixtures; task
	// patches are written with LF.
	dir := t.TempDir()
	repo := filepath.Join(dir, "repos", "r")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("package r\r\n\r\nfunc A() int {\r\n\treturn 1\r\n}\r\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "b.go"), []byte("package r\r\n"), 0o644)
	task := Task{Name: "t", Repo: "r", Patches: []Patch{{File: "a.go", Old: "{\n\treturn 1\n}", New: "{\n\treturn 2\n}"}}, Unchanged: []string{"b.go"}}
	work := filepath.Join(t.TempDir(), "repo")
	if err := Prepare(task, dir, work); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(work, "a.go"))
	if string(got) != "package r\n\nfunc A() int {\n\treturn 2\n}\n" {
		t.Errorf("a.go = %q", got)
	}
	// b.go is LF in the work copy and CRLF in the fixture: still unchanged.
	if f := Verify(context.Background(), task, dir, work); f != "" {
		t.Errorf("Verify = %q", f)
	}
}

func TestSummarySkipsSetupErrors(t *testing.T) {
	s := Summary([]Result{
		{Task: "a", Window: 8192, Passed: true, InputTokens: 1000, Seconds: 1},
		{Task: "b", Window: 8192, SetupError: "patch x.go: old text found 0 times, want 1"},
	})
	if !strings.Contains(s, "| **all** | 8.2k | 1/1 |") || !strings.Contains(s, "- b: patch x.go") {
		t.Errorf("summary:\n%s", s)
	}
}
