package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
)

func TestIsLean(t *testing.T) {
	for _, c := range []struct {
		mode   LeanMode
		window int
		want   bool
	}{
		{LeanAuto, 8192, true}, {LeanAuto, 32768, true}, {LeanAuto, 131072, false},
		{LeanOn, 1 << 20, true}, {LeanOff, 8192, false},
	} {
		if got := IsLean(c.mode, c.window); got != c.want {
			t.Errorf("IsLean(%d, %d) = %v", c.mode, c.window, got)
		}
	}
	if m, ok := ParseLeanMode("OFF"); !ok || m != LeanOff {
		t.Error("ParseLeanMode(OFF)")
	}
	if _, ok := ParseLeanMode("sometimes"); ok {
		t.Error("ParseLeanMode accepted junk")
	}
}

func TestLimitsScaleWithWindow(t *testing.T) {
	a := New(Options{})
	sizes := map[int]int{}
	for _, w := range []int{8192, 16384, 32768, 131072} {
		a.SetContextWindow(w)
		sizes[w] = a.toolLimits().ReadBytes
		spill, preview, readMax := a.outputLimits()
		if spill <= sizes[w] || preview*2 >= spill || readMax > spill {
			t.Errorf("window %d: read %d, spill %d, preview %d, read_output %d", w, sizes[w], spill, preview, readMax)
		}
	}
	if !(sizes[8192] < sizes[16384] && sizes[16384] < sizes[32768] && sizes[32768] <= sizes[131072]) {
		t.Errorf("read sizes don't grow with the window: %v", sizes)
	}
	if sizes[131072] != tools.DefaultLimits.ReadBytes {
		t.Errorf("large window read size %d, want the default %d", sizes[131072], tools.DefaultLimits.ReadBytes)
	}
	// An 8k window: one read is at most ~1k tokens.
	if sizes[8192] > 4096 {
		t.Errorf("8k window read size %d", sizes[8192])
	}
}

func TestLeanDefsHideOptionalToolsAndShorten(t *testing.T) {
	a := New(Options{})
	full := tools.Definitions()
	lean := a.leanDefs(full)
	names := map[string]bool{}
	for _, d := range lean {
		names[d.Name] = true
	}
	for n := range optionalTools {
		if names[n] {
			t.Errorf("%s offered before it was enabled", n)
		}
	}
	if !names["read_file"] || !names["edit_file"] || !names[moreToolsName] {
		t.Fatalf("lean tools = %v", names)
	}
	size := func(d []llm.Tool) int { b, _ := json.Marshal(d); return len(b) }
	if size(lean) > size(full)*6/10 {
		t.Errorf("lean schemas %d bytes, full %d: want at least 40%% smaller", size(lean), size(full))
	}
	// The originals are untouched.
	if size(full) != size(tools.Definitions()) {
		t.Error("leanDefs modified its input")
	}

	out := a.runMoreTools(llm.ToolCall{Name: moreToolsName, Args: map[string]any{}})
	if !strings.Contains(out.result, "web_search") || !strings.Contains(out.result, "git") {
		t.Errorf("listing = %q", out.result)
	}
	out = a.runMoreTools(llm.ToolCall{Name: moreToolsName, Args: map[string]any{"enable": []any{"git", "nope"}}})
	if !strings.Contains(out.result, "Enabled: git") || !strings.Contains(out.result, "Unknown: nope") {
		t.Errorf("enable = %q", out.result)
	}
	if !slices.ContainsFunc(a.leanDefs(full), func(d llm.Tool) bool { return d.Name == "git" }) {
		t.Error("git not offered after more_tools enabled it")
	}
}

func TestFirstSentence(t *testing.T) {
	if got := firstSentence("Read a file. Each line is numbered.", 100); got != "Read a file." {
		t.Errorf("got %q", got)
	}
	if got := firstSentence("v1.2 is fine here", 100); got != "v1.2 is fine here" {
		t.Errorf("dot inside a word cut: %q", got)
	}
	if got := firstSentence(strings.Repeat("word ", 50), 40); len(got) > 44 || !strings.HasSuffix(got, "…") {
		t.Errorf("long sentence: %q", got)
	}
}

func TestLeanModeOffersLeanTools(t *testing.T) {
	p := &fakeProvider{replies: []reply{{tokens: []string{"hi"}}}}
	a := New(Options{Provider: p, MaxContextTokens: 16384})
	_, _ = collect(t, a.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "hello"}}), nil)
	if slices.Contains(p.toolSets[0], "web_search") || !slices.Contains(p.toolSets[0], moreToolsName) {
		t.Errorf("lean request tools = %v", p.toolSets[0])
	}

	p = &fakeProvider{replies: []reply{{tokens: []string{"hi"}}}}
	a = New(Options{Provider: p, MaxContextTokens: 16384})
	a.SetLeanMode(LeanOff)
	_, _ = collect(t, a.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "hello"}}), nil)
	if !slices.Contains(p.toolSets[0], "web_search") || slices.Contains(p.toolSets[0], moreToolsName) {
		t.Errorf("lean off: tools = %v", p.toolSets[0])
	}
}

func TestContextOverflowShrinksWindowAndRetries(t *testing.T) {
	p := &fakeProvider{replies: []reply{
		{err: errors.New("This model's maximum context length is 8192 tokens. However, you requested 20000 tokens.")},
		{tokens: []string{"SUMMARY"}}, // the smaller window compacts
		{tokens: []string{"fits now"}},
	}}
	a := New(Options{Provider: p})
	a.SetContextWindow(32768)
	evs, msgs := collect(t, a.Run(context.Background(), longHistory(10, 2400)), nil)
	if d := done(t, evs); d.Err != nil {
		t.Fatalf("turn failed: %v", d.Err)
	}
	if len(msgs) == 0 || msgs[len(msgs)-1].Content != "fits now" {
		t.Fatalf("msgs = %+v", msgs)
	}
	if w := a.ContextWindow(); w != 8192 {
		t.Errorf("window after overflow = %d, want 8192", w)
	}
	if len(p.requests) < 2 || llm.EstimateHistoryTokens(p.requests[len(p.requests)-1]) >= 8192 {
		t.Errorf("retry not shrunk: %d requests", len(p.requests))
	}
	warned := slices.ContainsFunc(evs, func(e Event) bool {
		n, ok := e.(NoticeEvent)
		return ok && strings.Contains(n.Text, "limit is 8192 tokens")
	})
	if !warned {
		t.Error("no notice about the overflow")
	}
	// The same window set again keeps what was learned; a new one resets it.
	a.SetContextWindow(32768)
	if a.ContextWindow() != 8192 {
		t.Error("learned window lost on the same SetContextWindow")
	}
	a.SetContextWindow(65536)
	if a.ContextWindow() != 65536 {
		t.Error("learned window kept for another model")
	}
}

func TestContextOverflowRetriedOncePerTurn(t *testing.T) {
	overflow := errors.New("prompt is too long")
	p := &fakeProvider{replies: []reply{{err: overflow}, {err: overflow}, {tokens: []string{"never"}}}}
	a := New(Options{Provider: p})
	a.SetContextWindow(32768)
	evs, _ := collect(t, a.Run(context.Background(), longHistory(2, 400)), nil)
	if d := done(t, evs); d.Err == nil {
		t.Fatal("second overflow did not fail the turn")
	}
	if len(p.requests) != 2 {
		t.Errorf("%d requests, want 2", len(p.requests))
	}
}

func TestBudgetNote(t *testing.T) {
	if budgetNote(1000, 16000, true) != "" || budgetNote(9000, 16000, false) != "" {
		t.Error("note below the threshold")
	}
	if n := budgetNote(7000, 16000, true); !strings.Contains(n, "~7.0k of 16k") {
		t.Errorf("lean note = %q", n)
	}
	if budgetNote(10000, 16000, false) == "" {
		t.Error("no note at 62% outside lean mode")
	}
}
