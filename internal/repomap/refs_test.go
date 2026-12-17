package repomap

import (
	"context"
	"testing"
)

func TestFindRefsGo(t *testing.T) {
	root := t.TempDir()
	write(t, root, "go.mod", "module example.com/m\n")
	write(t, root, "store/store.go", `package store

// Store keeps things.
type Store struct{ n int }

// Get returns n. Get is mentioned in this comment.
func (s *Store) Get() int { return s.n }

func helper() int {
	s := &Store{}
	return s.Get() // "Get" in a string too
}
`)
	write(t, root, "app/app.go", `package app

import "example.com/m/store"

func Run(s *store.Store) int {
	return s.Get() +
		s.Get()
}
`)
	write(t, root, "other/other.go", `package other

type Cmd struct{}

func (Cmd) Get() {}

func use(c Cmd) { c.Get() }
`)
	write(t, root, "web/app.js", "function x() { return api.Get(); }\n")

	res, err := FindRefs(context.Background(), root, "Store.Get")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Defs) != 1 || res.Defs[0].Path != "store/store.go" || res.Defs[0].Sym.Start != 6 || res.Defs[0].Sym.End != 7 {
		t.Fatalf("defs = %+v", res.Defs)
	}
	type key struct {
		path string
		line int
	}
	got := map[key]string{}
	for _, r := range res.Refs {
		got[key{r.Path, r.Line}] = r.In
	}
	want := map[key]string{
		{"store/store.go", 11}: "helper",
		{"app/app.go", 6}:      "Run",
		{"app/app.go", 7}:      "Run",
	}
	if len(got) != len(want) {
		t.Fatalf("refs = %+v", res.Refs)
	}
	for k, in := range want {
		if got[k] != in {
			t.Errorf("ref %v in %q, want %q (all: %+v)", k, got[k], in, res.Refs)
		}
	}

	// A plain name: type uses, not declarations or comments.
	res, err = FindRefs(context.Background(), root, "Store")
	if err != nil {
		t.Fatal(err)
	}
	lines := map[string][]int{}
	for _, r := range res.Refs {
		lines[r.Path] = append(lines[r.Path], r.Line)
	}
	if len(lines["store/store.go"]) != 2 || len(lines["app/app.go"]) != 1 {
		t.Fatalf("Store refs = %v", lines)
	}
}

func TestFindRefsLineLanguages(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.py", `def greet(name):
    return "hi " + name

# greet is documented here
class Bot:
    def run(self):
        return greet("x")
`)
	res, err := FindRefs(context.Background(), root, "greet")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Defs) != 1 || len(res.Refs) != 1 || res.Refs[0].Line != 7 || res.Refs[0].In != "Bot.run" {
		t.Fatalf("res = %+v", res)
	}
}
