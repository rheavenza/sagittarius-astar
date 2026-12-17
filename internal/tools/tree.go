package tools

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

const (
	// maxTreeDepth caps list_directory's depth.
	maxTreeDepth = 6
	// maxTreeEntries bounds a tree listing.
	maxTreeEntries = 400
)

type treeNode struct {
	dirs  map[string]*treeNode
	files []string
	count int // files in this subtree
}

func newTreeNode() *treeNode { return &treeNode{dirs: map[string]*treeNode{}} }

// listTree renders the files under dir (respecting .gitignore, see
// listProjectFiles) as an indented tree, depth levels deep; directories at
// the last level show how many files they hold.
func listTree(dir string, depth int) (string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("list_directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("list_directory: %s is not a directory", dir)
	}
	files, truncated, err := listProjectFiles(dir)
	if err != nil {
		return "", fmt.Errorf("list_directory: %w", err)
	}
	root := newTreeNode()
	for _, f := range files {
		parts := strings.Split(f, "/")
		n := root
		n.count++
		for _, p := range parts[:len(parts)-1] {
			c := n.dirs[p]
			if c == nil {
				c = newTreeNode()
				n.dirs[p] = c
			}
			c.count++
			n = c
		}
		n.files = append(n.files, parts[len(parts)-1])
	}
	if root.count == 0 {
		return "(no files, or all ignored)", nil
	}

	var b strings.Builder
	shown, omitted := 0, 0
	var walk func(n *treeNode, level int)
	walk = func(n *treeNode, level int) {
		names := make([]string, 0, len(n.dirs))
		for k := range n.dirs {
			names = append(names, k)
		}
		sort.Strings(names)
		indent := strings.Repeat("  ", level)
		for _, name := range names {
			c := n.dirs[name]
			if shown >= maxTreeEntries {
				omitted++
				continue
			}
			shown++
			if level+1 >= depth {
				fmt.Fprintf(&b, "%s%s/ (%d files)\n", indent, name, c.count)
				continue
			}
			fmt.Fprintf(&b, "%s%s/\n", indent, name)
			walk(c, level+1)
		}
		sort.Strings(n.files)
		for _, f := range n.files {
			if shown >= maxTreeEntries {
				omitted++
				continue
			}
			shown++
			fmt.Fprintf(&b, "%s%s\n", indent, f)
		}
	}
	walk(root, 0)
	out := strings.TrimRight(b.String(), "\n")
	if omitted > 0 {
		out += fmt.Sprintf("\n… (%d more entries; list a subdirectory or lower depth)", omitted)
	}
	if truncated {
		out += "\n… (file listing truncated)"
	}
	return fmt.Sprintf("(%d files under %s; .gitignore respected)\n%s", root.count, dir, out), nil
}
