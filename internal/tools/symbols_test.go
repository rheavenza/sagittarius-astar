package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func readCall(t *testing.T, args map[string]any) (string, error) {
	t.Helper()
	out, _, err := Execute(context.Background(), llm.ToolCall{Name: "read_file", Args: args})
	return out, err
}

func TestReadFileSymbolAndOutline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.go")
	os.WriteFile(path, []byte("package x\n\n// A does a.\nfunc A() int {\n\treturn 1\n}\n\ntype T struct{}\n\nfunc (T) M() {}\n"), 0o644)

	out, err := readCall(t, map[string]any{"path": path, "symbol": "A"})
	if err != nil || !strings.Contains(out, "lines 3-6 of 10") || !strings.Contains(out, "     5\t\treturn 1") || strings.Contains(out, "type T") {
		t.Fatalf("symbol read: %v\n%s", err, out)
	}
	out, err = readCall(t, map[string]any{"path": path, "symbol": "T.M"})
	if err != nil || !strings.Contains(out, "    10\tfunc (T) M() {}") {
		t.Fatalf("method read: %v\n%s", err, out)
	}
	_, err = readCall(t, map[string]any{"path": path, "symbol": "Nope"})
	if err == nil || !strings.Contains(err.Error(), "Defined there: A, T, T.M") {
		t.Fatalf("missing symbol error: %v", err)
	}
	out, err = readCall(t, map[string]any{"path": path, "outline": true})
	if err != nil || !strings.Contains(out, "3-6  func A() int") || !strings.Contains(out, "10-10  func (T) M()") {
		t.Fatalf("outline: %v\n%s", err, out)
	}
	txt := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(txt, []byte("hello\n"), 0o644)
	if _, err := readCall(t, map[string]any{"path": txt, "symbol": "x"}); err == nil {
		t.Fatal("symbol read of a .txt file should fail")
	}
}

func TestReadFileLargeSourceReturnsOutline(t *testing.T) {
	var b strings.Builder
	b.WriteString("package x\n")
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, "\n// F%d is a function with a reasonably long comment.\nfunc F%d() int {\n\treturn %d\n}\n", i, i, i)
	}
	path := filepath.Join(t.TempDir(), "big.go")
	os.WriteFile(path, []byte(b.String()), 0o644)

	out, err := readCall(t, map[string]any{"path": path})
	if err != nil || !strings.Contains(out, "Its outline is shown instead") || !strings.Contains(out, "func F399() int") || strings.Contains(out, "\treturn 1\n") {
		t.Fatalf("large read: %v\n%.500s", err, out)
	}
	// An explicit range still reads text.
	out, _ = readCall(t, map[string]any{"path": path, "start_line": float64(1), "end_line": float64(6)})
	if !strings.Contains(out, "     4\tfunc F0() int {") {
		t.Fatalf("range read:\n%s", out)
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, data := range files {
		full := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(data), 0o644)
	}
	return root
}

func searchCall(t *testing.T, args map[string]any) string {
	t.Helper()
	out, _, err := Execute(context.Background(), llm.ToolCall{Name: "search_regex", Args: args})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSearchRegexGroupsAndModes(t *testing.T) {
	many := strings.Repeat("hit\n", 20)
	root := writeTree(t, map[string]string{
		"a.go":    many,
		"b/c.go":  "x\nhit one\ny\nz\nw\nhit two\n",
		"d/e.txt": "nothing\n",
		"f/g.go":  "hit\n",
	})
	out := searchCall(t, map[string]any{"pattern": "hit", "dir": root})
	if strings.Count(out, "a.go\n") != 1 || !strings.Contains(out, "… 12 more in this file") ||
		!strings.Contains(out, "showing 11 of 23 matches in 3 files") {
		t.Fatalf("content mode:\n%s", out)
	}

	out = searchCall(t, map[string]any{"pattern": "hit", "dir": root, "output_mode": "files"})
	if !strings.Contains(out, "a.go (20)") || !strings.Contains(out, "c.go (2)") || !strings.Contains(out, "(23 matches in 3 files)") || strings.Contains(out, "e.txt") {
		t.Fatalf("files mode:\n%s", out)
	}

	out = searchCall(t, map[string]any{"pattern": "hit (one|two)", "dir": root, "context": float64(1)})
	for _, want := range []string{"     1- x", "     2: hit one", "     3- y", "    --", "     5- w", "     6: hit two"} {
		if !strings.Contains(out, want) {
			t.Fatalf("context mode missing %q:\n%s", want, out)
		}
	}

	if _, _, err := Execute(context.Background(), llm.ToolCall{Name: "search_regex", Args: map[string]any{"pattern": "x", "dir": root, "output_mode": "bogus"}}); err == nil {
		t.Fatal("bad output_mode accepted")
	}
}

func TestSearchRegexGoFallback(t *testing.T) {
	root := writeTree(t, map[string]string{"a.go": "one\nhit\n", "b.go": "hit\n"})
	t.Setenv("PATH", t.TempDir()) // no rg
	out := searchCall(t, map[string]any{"pattern": "hit", "dir": root, "context": float64(1)})
	if !strings.Contains(out, "     1- one") || !strings.Contains(out, "     2: hit") || !strings.Contains(out, "b.go\n     1: hit") {
		t.Fatalf("fallback:\n%s", out)
	}
}

func TestFindSymbolTool(t *testing.T) {
	root := writeTree(t, map[string]string{
		"a.go": "package a\n\n// Do does.\nfunc Do() {}\n\nfunc caller() {\n\tDo()\n}\n",
	})
	out, _, err := Execute(context.Background(), llm.ToolCall{Name: "find_symbol", Args: map[string]any{"name": "Do", "dir": root}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Definitions of "Do" (1):`, "a.go:3-4  func Do()", "References: 1 lines in 1 files", "     7  [in caller] Do()"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	out, _, _ = Execute(context.Background(), llm.ToolCall{Name: "find_symbol", Args: map[string]any{"name": "Nope", "dir": root}})
	if !strings.HasPrefix(out, `No definition of or reference to "Nope"`) {
		t.Fatalf("not found: %s", out)
	}
}
