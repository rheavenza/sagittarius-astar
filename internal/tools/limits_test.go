package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func TestReadFileFollowsLimits(t *testing.T) {
	dir := t.TempDir()
	txt := filepath.Join(dir, "big.txt")
	os.WriteFile(txt, []byte(strings.Repeat(strings.Repeat("x", 99)+"\n", 200)), 0o644) // 20 KB
	ctx := WithLimits(context.Background(), Limits{ReadBytes: 4096})
	out, _, _ := Execute(ctx, llm.ToolCall{Name: "read_file", Args: map[string]any{"path": txt}})
	if len(out) > 4096+200 || !strings.Contains(out, "continue with start_line=") {
		t.Fatalf("read not cut at the limit: %d bytes", len(out))
	}

	// A 6 KB Go file is outlined under a 4 KB limit, read whole without one.
	var b strings.Builder
	b.WriteString("package x\n\n")
	for i := 0; b.Len() < 6000; i++ {
		b.WriteString("// F does something useful for the caller.\nfunc F" + strings.Repeat("a", i%5) + string(rune('A'+i%26)) + "() {\n\tprintln(\"hello world\")\n}\n\n")
	}
	goFile := filepath.Join(dir, "x.go")
	os.WriteFile(goFile, []byte(b.String()), 0o644)
	out, _, _ = Execute(ctx, llm.ToolCall{Name: "read_file", Args: map[string]any{"path": goFile}})
	if !strings.Contains(out, "outline is shown instead") {
		t.Fatalf("small limit: want outline, got %.200q", out)
	}
	out, _, _ = Execute(context.Background(), llm.ToolCall{Name: "read_file", Args: map[string]any{"path": goFile}})
	if !strings.HasPrefix(out, "     1\tpackage x") {
		t.Fatalf("default limit: want text, got %.200q", out)
	}
}

func TestLimitsFromDefaults(t *testing.T) {
	if l := limitsFrom(context.Background()); l != DefaultLimits {
		t.Fatalf("no limits in ctx = %+v", l)
	}
	// Limits never exceed the defaults.
	if l := limitsFrom(WithLimits(context.Background(), Limits{ReadBytes: 1 << 20, SearchBytes: 1 << 20})); l != DefaultLimits {
		t.Fatalf("oversized limits = %+v", l)
	}
}
