package repomap

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/clitorhea/sagittarius-astar.git/internal/workspace"
)

// maxRefs bounds how many references FindRefs collects.
const maxRefs = 2000

// Def is a definition found by FindRefs.
type Def struct {
	Path string
	Sym  Symbol
}

// Ref is one use of a name.
type Ref struct {
	Path string
	Line int
	Text string // the trimmed source line
	In   string // enclosing definition ("Agent.Run", "Foo.bar", "main"), "" at top level
}

// RefResult is what FindRefs found.
type RefResult struct {
	Defs      []Def
	Refs      []Ref
	Files     int  // files that mention the name
	Truncated bool // more references existed than were collected
}

// splitQuery splits "Outer.Name" (also "pkg.Type.Method", "(*T).M", "a::b")
// into its last two parts.
func splitQuery(query string) (outer, name string) {
	query = strings.TrimSuffix(strings.TrimSpace(query), "()")
	name = query
	if i := strings.LastIndexAny(query, ".:"); i >= 0 {
		outer, name = strings.Trim(query[:i], ".:"), query[i+1:]
		if j := strings.LastIndexAny(outer, ".:"); j >= 0 {
			outer = outer[j+1:]
		}
		outer = strings.Trim(strings.TrimLeft(outer, "(*"), "()*")
	}
	return outer, name
}

// FindRefs finds the definitions of query ("Name" or "Type.Name") under
// root and every reference to its name. Go files are matched on the syntax
// tree (identifiers only, never comments or strings; for "Type.Name" only
// selector uses x.Name), other languages by whole-word match on non-comment
// lines. Neither is type-checked: a method name also matches other types'
// methods of the same name.
func FindRefs(ctx context.Context, root, query string) (*RefResult, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	outer, name := splitQuery(query)
	if name == "" {
		return &RefResult{}, nil
	}
	all, _, err := workspace.ListFiles(abs, 200_000)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, rel := range all {
		if langOf(rel) != "" && !isVendored(rel) {
			paths = append(paths, rel)
		}
	}
	word := regexp.MustCompile(`(^|[^A-Za-z0-9_$])` + regexp.QuoteMeta(name) + `($|[^A-Za-z0-9_$])`)

	type fileResult struct {
		defs, foldDefs []Def
		refs           []Ref
		hit            bool
		lang           string
		imports        []string // Go import paths
	}
	results := make([]fileResult, len(paths))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < runtime.NumCPU(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				rel := paths[i]
				full := filepath.Join(abs, filepath.FromSlash(rel))
				info, err := os.Stat(full)
				if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes {
					continue
				}
				data, err := os.ReadFile(full)
				if err != nil || !bytes.Contains(data, []byte(name)) || looksBinary(data) {
					continue
				}
				f := loadFile(abs, rel)
				if f == nil {
					continue
				}
				r := fileResult{hit: true, lang: f.Lang}
				defLines := map[int]bool{}
				for _, s := range findSymbol(f.Symbols, outer, name, exactEq) {
					r.defs = append(r.defs, Def{Path: rel, Sym: s})
					defLines[s.Line] = true
				}
				for _, s := range findSymbol(f.Symbols, outer, name, strings.EqualFold) {
					r.foldDefs = append(r.foldDefs, Def{Path: rel, Sym: s})
				}
				lines := strings.Split(string(data), "\n")
				add := func(line int) {
					if line < 1 || line > len(lines) {
						return
					}
					r.refs = append(r.refs, Ref{Path: rel, Line: line, Text: strings.TrimSpace(lines[line-1]), In: enclosing(f.Symbols, line)})
				}
				if f.Lang == "go" {
					var refLines []int
					refLines, r.imports = goRefLines(rel, data, name, outer != "")
					for _, line := range refLines {
						add(line)
					}
				} else {
					for n, l := range lines {
						if defLines[n+1] || isCommentLine(f.Lang, l) || !word.MatchString(l) {
							continue
						}
						add(n + 1)
					}
				}
				results[i] = r
			}
		}()
	}
feed:
	for i := range paths {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	res := &RefResult{}
	for _, r := range results {
		res.Defs = append(res.Defs, r.defs...)
	}
	if len(res.Defs) == 0 {
		for _, r := range results {
			res.Defs = append(res.Defs, r.foldDefs...)
		}
	}
	// With known definitions, only files that could reference them count:
	// the definitions' languages, and for Go the defining packages and the
	// files that import them.
	langs := map[string]bool{}
	goDirs := map[string]bool{}
	for _, d := range res.Defs {
		langs[family(langOf(d.Path))] = true
		if langOf(d.Path) == "go" {
			goDirs[dirOf(d.Path)] = true
		}
	}
	for i, r := range results {
		if !r.hit || len(r.refs) == 0 {
			continue
		}
		if len(res.Defs) > 0 {
			if !langs[family(r.lang)] {
				continue
			}
			if r.lang == "go" && len(goDirs) > 0 && !goDirs[dirOf(paths[i])] && !importsAny(r.imports, goDirs) {
				continue
			}
		}
		res.Files++
		for _, ref := range r.refs {
			if len(res.Refs) >= maxRefs {
				res.Truncated = true
				break
			}
			res.Refs = append(res.Refs, ref)
		}
	}
	sort.SliceStable(res.Refs, func(i, j int) bool {
		if res.Refs[i].Path != res.Refs[j].Path {
			return res.Refs[i].Path < res.Refs[j].Path
		}
		return res.Refs[i].Line < res.Refs[j].Line
	})
	return res, nil
}

func exactEq(a, b string) bool { return a == b }

// family groups languages that reference each other's code.
func family(lang string) string {
	if lang == "ts" {
		return "js"
	}
	return lang
}

// importsAny reports whether an import path ends with one of dirs (paths
// relative to the search root, e.g. "internal/agent").
func importsAny(imports []string, dirs map[string]bool) bool {
	for _, imp := range imports {
		for d := range dirs {
			if d != "." && (imp == d || strings.HasSuffix(imp, "/"+d)) {
				return true
			}
		}
	}
	return false
}

// goRefLines returns the lines where name is used as an identifier, one
// entry per line, excluding the names in declarations, and the file's
// imports. selectorOnly keeps only x.name uses.
func goRefLines(path string, src []byte, name string, selectorOnly bool) ([]int, []string) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, nil
	}
	var imports []string
	for _, im := range file.Imports {
		imports = append(imports, strings.Trim(im.Path.Value, "\"`"))
	}
	declared := map[*ast.Ident]bool{}
	seen := map[int]bool{}
	var out []int
	add := func(pos token.Pos) {
		if l := fset.Position(pos).Line; !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch e := n.(type) {
		case *ast.FuncDecl:
			declared[e.Name] = true
		case *ast.TypeSpec:
			declared[e.Name] = true
		case *ast.ValueSpec:
			for _, id := range e.Names {
				declared[id] = true
			}
		case *ast.Field:
			for _, id := range e.Names {
				declared[id] = true
			}
		case *ast.SelectorExpr:
			if e.Sel.Name == name {
				add(e.Sel.Pos())
			}
			if selectorOnly {
				return true
			}
			ast.Inspect(e.X, func(n ast.Node) bool { return visitIdent(n, name, declared, add) })
			return false
		case *ast.Ident:
			if !selectorOnly {
				visitIdent(e, name, declared, add)
			}
		}
		return true
	})
	sort.Ints(out)
	return out, imports
}

func visitIdent(n ast.Node, name string, declared map[*ast.Ident]bool, add func(token.Pos)) bool {
	if id, ok := n.(*ast.Ident); ok && id.Name == name && !declared[id] {
		add(id.Pos())
	}
	return true
}

// isCommentLine reports a line that is only a comment.
func isCommentLine(lang, l string) bool {
	t := strings.TrimSpace(l)
	switch lang {
	case "python", "shell":
		return strings.HasPrefix(t, "#")
	default:
		return strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*")
	}
}

// enclosing names the innermost definition containing line.
func enclosing(syms []Symbol, line int) string {
	best := -1
	for i, s := range syms {
		start, end := s.Start, s.End
		if start == 0 {
			start = s.Line
		}
		if end < start || line < start || line > end {
			continue
		}
		if best < 0 || end-start < syms[best].End-syms[best].Start {
			best = i
		}
	}
	if best < 0 || len(syms[best].Names) == 0 {
		return ""
	}
	s := syms[best]
	if s.Recv != "" {
		return s.Recv + "." + s.Names[0]
	}
	// A method inside a class: name it Class.method.
	for _, c := range syms {
		if c.End > 0 && c.Line < s.Line && c.End >= s.End && (c.Kind == "class" || c.Kind == "impl" || c.Kind == "struct" || c.Kind == "trait") && len(c.Names) > 0 {
			return c.Names[0] + "." + s.Names[0]
		}
	}
	return s.Names[0]
}
