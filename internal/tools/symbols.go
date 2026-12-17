package tools

import (
	"fmt"
	"sort"
	"strings"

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
func readOutline(path string, data []byte, note string) (string, error) {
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
	if len(out) > maxReadBytes {
		out = TruncateUTF8(out, maxReadBytes) + "\n… (outline truncated)"
	}
	return out, nil
}

// readSymbol returns the full text of the definitions symbol names.
func readSymbol(path string, data []byte, symbol string) (string, error) {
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
		parts = append(parts, numberedLines(path, string(data), start, end))
	}
	return strings.Join(parts, "\n\n"), nil
}
