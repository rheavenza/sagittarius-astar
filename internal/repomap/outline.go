package repomap

import (
	"fmt"
	"strings"
)

// Outline parses one file and returns its language and definitions, each
// with its full line range (Start..End). lang is "" for a file type the map
// does not parse.
func Outline(path string, data []byte) (lang string, syms []Symbol) {
	f := parseFile(path, data)
	return f.Lang, f.Symbols
}

// maxOutlineSig caps one outline line's signature: struct bodies and long
// parameter lists are cut, the symbol read shows them whole.
const maxOutlineSig = 120

// RenderOutline prints definitions one per line as "start-end  signature".
func RenderOutline(syms []Symbol) string {
	var b strings.Builder
	for _, s := range syms {
		start, end := s.Start, s.End
		if start == 0 {
			start = s.Line
		}
		if end < start {
			end = start
		}
		sig := s.Sig
		if len(sig) > maxOutlineSig {
			cut := maxOutlineSig
			for cut > 0 && sig[cut]&0xC0 == 0x80 {
				cut--
			}
			sig = sig[:cut] + "…"
		}
		fmt.Fprintf(&b, "%11s  %s\n", fmt.Sprintf("%d-%d", start, end), sig)
	}
	return strings.TrimRight(b.String(), "\n")
}

// FindSymbol returns the definitions that query names. "Name" matches any
// definition of Name; "Outer.Name" matches a Go method on Outer or a
// definition of Name inside the range of a class, impl or type named Outer.
// An exact match wins; otherwise names are compared case-insensitively.
func FindSymbol(syms []Symbol, query string) []Symbol {
	query = strings.TrimSpace(query)
	query = strings.TrimSuffix(query, "()")
	outer, name := "", query
	if i := strings.LastIndexAny(query, ".:"); i >= 0 {
		outer, name = strings.Trim(query[:i], ".:"), query[i+1:]
		if j := strings.LastIndexAny(outer, ".:"); j >= 0 {
			outer = outer[j+1:] // pkg.Type.Method, a::b::C
		}
		outer = strings.TrimPrefix(outer, "*")
		outer = strings.Trim(outer, "()")
		outer = strings.TrimPrefix(outer, "*")
	}
	if name == "" {
		return nil
	}
	match := func(eq func(a, b string) bool) []Symbol {
		var out []Symbol
		for i, s := range syms {
			if !hasName(s, name, eq) {
				continue
			}
			if outer != "" && !(eq(s.Recv, outer) || insideOf(syms, i, outer, eq)) {
				continue
			}
			out = append(out, s)
		}
		return out
	}
	if out := match(func(a, b string) bool { return a == b }); len(out) > 0 {
		return out
	}
	return match(strings.EqualFold)
}

func hasName(s Symbol, name string, eq func(a, b string) bool) bool {
	for _, n := range s.Names {
		if eq(n, name) {
			return true
		}
	}
	return false
}

// insideOf reports whether syms[i] lies within a container definition
// (class, impl, struct, type, interface…) named outer.
func insideOf(syms []Symbol, i int, outer string, eq func(a, b string) bool) bool {
	line := syms[i].Line
	for j, c := range syms {
		if j == i || c.End == 0 || c.Line > line || c.End < line {
			continue
		}
		if hasName(c, outer, eq) {
			return true
		}
	}
	return false
}

// setRanges fills Start and End of symbols found by line patterns: braces
// for C-like languages, indentation for Python.
func setRanges(lang string, lines []string, syms []Symbol) {
	for k := range syms {
		s := &syms[k]
		i := s.Line - 1
		if i < 0 || i >= len(lines) {
			continue
		}
		s.Start = leadingStart(lang, lines, i) + 1
		limit := len(lines) - 1
		if lang == "python" {
			s.End = pythonEnd(lines, i, limit) + 1
		} else {
			s.End = braceEnd(lang, lines, i, limit) + 1
		}
	}
}

// leadingStart walks back over the comments, decorators and attributes
// directly above line i.
func leadingStart(lang string, lines []string, i int) int {
	start := i
	for j := i - 1; j >= 0 && i-j <= 200; j-- {
		t := strings.TrimSpace(lines[j])
		if t == "" {
			break
		}
		isLead := strings.HasPrefix(t, "@") // decorators
		switch lang {
		case "python", "shell":
			isLead = isLead || strings.HasPrefix(t, "#")
		case "rust":
			isLead = isLead || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#[")
		default:
			isLead = isLead || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*")
		}
		if !isLead {
			break
		}
		start = j
	}
	return start
}

func indentOf(l string) int {
	return len(l) - len(strings.TrimLeft(l, " \t"))
}

// pythonEnd is the last non-blank line of the block that starts at line i.
func pythonEnd(lines []string, i, limit int) int {
	base := indentOf(lines[i])
	end := i
	// A signature may span lines: skip to the line ending with ':'.
	depth := 0
	for j := i; j <= limit && j-i < 50; j++ {
		for _, r := range lines[j] {
			switch r {
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				depth--
			}
		}
		end = j
		if depth <= 0 && strings.HasSuffix(strings.TrimSpace(stripHashComment(lines[j])), ":") {
			break
		}
	}
	for j := end + 1; j <= limit; j++ {
		t := strings.TrimSpace(lines[j])
		if t == "" {
			continue
		}
		if indentOf(lines[j]) <= base {
			break
		}
		end = j
	}
	return end
}

func stripHashComment(l string) string {
	if i := strings.Index(l, " #"); i >= 0 {
		return l[:i]
	}
	return l
}

// braceEnd finds the line where the definition starting at line i closes:
// the line where its brackets balance again after the first opening brace,
// or the line of a ';' (or the definition line itself) when it has no body.
func braceEnd(lang string, lines []string, i, limit int) int {
	depth, opened := 0, false
	var quote rune
	blockComment := false
	for j := i; j <= limit && j-i < 5000; j++ {
		line := lines[j]
		prev := rune(0)
		runes := []rune(line)
		for k := 0; k < len(runes); k++ {
			r := runes[k]
			if lang == "rust" && r == '\'' && quote == 0 && !blockComment {
				// A char literal ('}', '\n', '\u{7d}'); a lifetime ('a) has
				// no closing quote right after.
				if k+2 < len(runes) && runes[k+1] != '\\' && runes[k+2] == '\'' {
					k += 2
					prev = 0
					continue
				}
				if k+1 < len(runes) && runes[k+1] == '\\' {
					if end := strings.IndexRune(string(runes[k+2:]), '\''); end >= 0 && end < 10 {
						k += 2 + len([]rune(string(runes[k+2:])[:end]))
						prev = 0
						continue
					}
				}
			}
			switch {
			case blockComment:
				if prev == '*' && r == '/' {
					blockComment = false
					r = 0
				}
			case quote != 0:
				if r == quote && prev != '\\' {
					quote = 0
				} else if r == '\\' && prev == '\\' {
					r = 0 // an escaped backslash does not escape the next rune
				}
			case r == '"' || r == '`' || (r == '\'' && lang != "rust"):
				quote = r
			case lang != "shell" && prev == '/' && r == '/':
				goto nextLine
			case lang == "shell" && r == '#' && (prev == 0 || prev == ' ' || prev == '\t'):
				goto nextLine
			case lang != "shell" && prev == '/' && r == '*':
				blockComment = true
				r = 0
			case r == '{' || r == '(' || r == '[':
				depth++
				if r == '{' {
					opened = true
				}
			case r == '}' || r == ')' || r == ']':
				depth--
				if opened && depth <= 0 {
					return j
				}
			case r == ';' && depth <= 0:
				return j
			}
			prev = r
		}
	nextLine:
		if quote == '"' || quote == '\'' {
			quote = 0 // unterminated single-line string: don't swallow the file
		}
		if !opened && depth <= 0 && !blockComment && quote == 0 {
			// No body opened on this line: a one-line definition, unless the
			// line plainly continues (open bracket or a trailing operator).
			t := strings.TrimSpace(line)
			if !strings.HasSuffix(t, "=") && !strings.HasSuffix(t, "=>") && !strings.HasSuffix(t, ",") &&
				!strings.HasSuffix(t, "|") && !strings.HasSuffix(t, "&") && !strings.HasSuffix(t, ":") {
				return j
			}
		}
	}
	return i
}
