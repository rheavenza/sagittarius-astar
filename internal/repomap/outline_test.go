package repomap

import (
	"strings"
	"testing"
)

func rangeOf(t *testing.T, syms []Symbol, query string) (int, int) {
	t.Helper()
	found := FindSymbol(syms, query)
	if len(found) != 1 {
		t.Fatalf("FindSymbol(%q) = %d matches, want 1", query, len(found))
	}
	return found[0].Start, found[0].End
}

func TestOutlineGoRanges(t *testing.T) {
	src := `package x

// Store keeps things.
type Store struct {
	n int
}

// Get returns n.
func (s *Store) Get() int {
	return s.n
}

func (l *List[T]) Len() int { return 0 }

func Get() {}
`
	lang, syms := Outline("x.go", []byte(src))
	if lang != "go" {
		t.Fatal(lang)
	}
	if s, e := rangeOf(t, syms, "Store"); s != 3 || e != 6 {
		t.Errorf("Store = %d-%d, want 3-6", s, e)
	}
	if s, e := rangeOf(t, syms, "Store.Get"); s != 8 || e != 11 {
		t.Errorf("Store.Get = %d-%d, want 8-11", s, e)
	}
	if s, _ := rangeOf(t, syms, "(*List).Len"); s != 13 {
		t.Errorf("List.Len starts at %d", s)
	}
	if got := len(FindSymbol(syms, "Get")); got != 2 {
		t.Errorf("Get matches %d definitions, want 2", got)
	}
	if got := len(FindSymbol(syms, "store.get")); got != 1 {
		t.Errorf("case-insensitive fallback found %d", got)
	}
	if out := RenderOutline(syms); !strings.Contains(out, "8-11  func (s *Store) Get() int") {
		t.Errorf("outline:\n%s", out)
	}
}

func TestOutlineLineLanguages(t *testing.T) {
	py := `import os

@decorator
class Foo:
    def bar(self, a,
            b):
        if a:
            return 1

        return 2

# helper
def baz():
    pass
`
	_, syms := Outline("a.py", []byte(py))
	if s, e := rangeOf(t, syms, "Foo"); s != 3 || e != 10 {
		t.Errorf("Foo = %d-%d, want 3-10", s, e)
	}
	if s, e := rangeOf(t, syms, "Foo.bar"); s != 5 || e != 10 {
		t.Errorf("Foo.bar = %d-%d, want 5-10", s, e)
	}
	if s, e := rangeOf(t, syms, "baz"); s != 12 || e != 14 {
		t.Errorf("baz = %d-%d, want 12-14", s, e)
	}

	ts := `// adds
export function add(a: number, b: number): number {
  const s = "}{"; // }
  return a + b;
}

export type Id = string;

export class Box<T> {
  get(): T {
    return this.v;
  }
}
`
	_, syms = Outline("b.ts", []byte(ts))
	if s, e := rangeOf(t, syms, "add"); s != 1 || e != 5 {
		t.Errorf("add = %d-%d, want 1-5", s, e)
	}
	if s, e := rangeOf(t, syms, "Id"); s != 7 || e != 7 {
		t.Errorf("Id = %d-%d, want 7-7", s, e)
	}
	if s, e := rangeOf(t, syms, "Box.get"); s != 10 || e != 12 {
		t.Errorf("Box.get = %d-%d, want 10-12", s, e)
	}

	rs := `/// A thing.
#[derive(Debug)]
pub struct Thing {
    a: u8,
}

impl Thing {
    pub fn new() -> Self {
        Thing { a: b'}' as u8 }
    }
}
`
	_, syms = Outline("c.rs", []byte(rs))
	// The struct and its impl block both define Thing.
	if found := FindSymbol(syms, "Thing"); len(found) != 2 || found[0].Start != 1 || found[0].End != 5 || found[1].Start != 7 || found[1].End != 11 {
		t.Errorf("Thing = %+v", found)
	}
	if s, e := rangeOf(t, syms, "Thing.new"); s != 8 || e != 10 {
		t.Errorf("Thing.new = %d-%d, want 8-10", s, e)
	}
}
