package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/repomap"
)

// maxSymbolMatches: more matching definitions than this are listed, not shown.
const maxSymbolMatches = 4

func lineCount(content string) int {
	n := strings.Count(content, "\n")
	if !strings.HasSuffix(content, "\n") {
		n++
	}
	return n
}

// readOutline renders a file's definitions with their line ranges, after
// note (or a default header).
func readOutline(path string, data []byte, note string, limit int) (string, error) {
	lang, syms := repomap.Outline(path, data)
	if lang == "" {
		return "", fmt.Errorf("read_file: outline supports Go, Python, JS/TS, Rust and shell files, not %s; read a range with start_line/end_line or use search_regex", path)
	}
	if len(syms) == 0 {
		return "", fmt.Errorf("read_file: no definitions found in %s; read a range with start_line/end_line", path)
	}
	if note == "" {
		note = fmt.Sprintf("(outline of %s: %d lines; ranges are start-end, doc comments included)", path, lineCount(string(data)))
	}
	out := note + "\n" + repomap.RenderOutline(syms)
	if len(out) > limit {
		out = TruncateUTF8(out, limit) + "\n… (outline truncated)"
	}
	return out, nil
}

// readSymbol returns the full text of the definitions symbol names.
func readSymbol(path string, data []byte, symbol string, limit int) (string, error) {
	lang, syms := repomap.Outline(path, data)
	if lang == "" {
		return "", fmt.Errorf("read_file: symbol reads support Go, Python, JS/TS, Rust and shell files, not %s; use search_regex to find the line, then start_line/end_line", path)
	}
	found := repomap.FindSymbol(syms, symbol)
	if len(found) == 0 {
		names := map[string]bool{}
		for _, s := range syms {
			for _, n := range s.Names {
				if s.Recv != "" {
					n = s.Recv + "." + n
				}
				names[n] = true
			}
		}
		list := make([]string, 0, len(names))
		for n := range names {
			list = append(list, n)
		}
		sort.Strings(list)
		if len(list) > 80 {
			list = append(list[:80], "…")
		}
		return "", fmt.Errorf("read_file: no definition of %q in %s. Defined there: %s", symbol, path, strings.Join(list, ", "))
	}
	if len(found) > maxSymbolMatches {
		return fmt.Sprintf("%d definitions in %s match %q; read one with a more specific symbol (\"Type.Name\") or its line range:\n%s",
			len(found), path, symbol, repomap.RenderOutline(found)), nil
	}
	var parts []string
	for _, s := range found {
		start, end := s.Start, s.End
		if start == 0 {
			start = s.Line
		}
		if end < start {
			end = start
		}
		parts = append(parts, numberedLines(path, string(data), start, end, limit/len(found)))
	}
	return strings.Join(parts, "\n\n"), nil
}

const (
	maxRefsShown      = 80
	maxRefsPerFile    = 12
	findSymbolTimeout = 30 * time.Second
)

// findSymbol implements find_symbol: definitions and references of a name.
func findSymbol(ctx context.Context, call llm.ToolCall) (string, error) {
	name, _ := call.Args["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("find_symbol: missing 'name' argument")
	}
	dir, _ := call.Args["dir"].(string)
	if dir == "" {
		dir = "."
	}
	ctx, cancel := context.WithTimeout(ctx, findSymbolTimeout)
	defer cancel()
	res, err := repomap.FindRefs(ctx, dir, name)
	if err != nil {
		return "", fmt.Errorf("find_symbol: %w", err)
	}
	if len(res.Defs) == 0 && len(res.Refs) == 0 {
		return fmt.Sprintf("No definition of or reference to %q found in %s (Go, Python, JS/TS, Rust and shell files). Try search_regex for other file types or a partial name.", name, dir), nil
	}

	var b strings.Builder
	if len(res.Defs) == 0 {
		fmt.Fprintf(&b, "No definition of %q found (it may come from a dependency or the standard library).\n", name)
	} else {
		fmt.Fprintf(&b, "Definitions of %q (%d):\n", name, len(res.Defs))
		for i, d := range res.Defs {
			if i == 20 {
				fmt.Fprintf(&b, "  … %d more\n", len(res.Defs)-i)
				break
			}
			start, end := d.Sym.Start, d.Sym.End
			if start == 0 {
				start = d.Sym.Line
			}
			if end < start {
				end = start
			}
			fmt.Fprintf(&b, "  %s:%d-%d  %s\n", d.Path, start, end, clipLine(d.Sym.Sig))
		}
	}
	if len(res.Refs) == 0 {
		b.WriteString("No references found.")
		return b.String(), nil
	}
	total := fmt.Sprintf("%d", len(res.Refs))
	if res.Truncated {
		total = "at least " + total
	}
	fmt.Fprintf(&b, "References: %s lines in %d files (by name, not type-checked; [in X] is the enclosing definition):\n", total, res.Files)
	shown, perFile, cur := 0, 0, ""
	more := map[string]int{}
	for _, r := range res.Refs {
		if r.Path != cur {
			cur, perFile = r.Path, 0
			if shown < maxRefsShown {
				b.WriteString(r.Path + "\n")
			}
		}
		if shown >= maxRefsShown || perFile >= maxRefsPerFile {
			more[r.Path]++
			if shown < maxRefsShown && perFile == maxRefsPerFile {
				perFile++
			}
			continue
		}
		in := ""
		if r.In != "" {
			in = "[in " + r.In + "] "
		}
		fmt.Fprintf(&b, "%6d  %s%s\n", r.Line, in, clipLine(r.Text))
		shown++
		perFile++
	}
	omitted := len(res.Refs) - shown
	if omitted > 0 {
		var files []string
		for p := range more {
			files = append(files, p)
		}
		sort.Strings(files)
		var parts []string
		for i, p := range files {
			if i == 15 {
				parts = append(parts, "…")
				break
			}
			parts = append(parts, fmt.Sprintf("%s (%d)", p, more[p]))
		}
		fmt.Fprintf(&b, "(%d more not shown: %s. Narrow with dir.)", omitted, strings.Join(parts, ", "))
	}
	return strings.TrimRight(b.String(), "\n"), nil
}
