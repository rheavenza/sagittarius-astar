// Package workspace provides helpers for reasoning about the user's working
// directory: ignored directories, file listing and path containment checks.
package workspace

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ignoredDirs are skipped by file listing and recursive search.
var ignoredDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	"node_modules": true,
	"vendor":       true,
	"bin":          true,
	".gocache":     true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"__pycache__":  true,
	".venv":        true,
	".direnv":      true,
}

// IsIgnoredDir reports whether a directory with this base name should be
// skipped during recursive traversal (VCS metadata, dependency and build dirs).
func IsIgnoredDir(name string) bool {
	return ignoredDirs[name]
}

// IgnoredDirNames returns the names IsIgnoredDir skips, sorted.
func IgnoredDirNames() []string {
	out := make([]string, 0, len(ignoredDirs))
	for name := range ignoredDirs {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// IsInside reports whether path (after resolving symlinks where possible)
// lies within root. Both are made absolute first.
func IsInside(root, path string) bool {
	absRoot, err := resolve(root)
	if err != nil {
		return false
	}
	absPath, err := resolve(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

// resolve makes p absolute and resolves symlinks for the longest existing
// prefix, so a not-yet-existing file under a symlinked dir still resolves.
func resolve(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	}
	dir, base := filepath.Split(abs)
	dir = filepath.Clean(dir)
	if dir == abs {
		return abs, nil
	}
	parent, err := resolve(dir)
	if err != nil {
		return abs, nil
	}
	return filepath.Join(parent, base), nil
}
