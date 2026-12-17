package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@x")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644)
	run("add", ".")
	run("commit", "-q", "-m", "first commit")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\nTWO\n"), 0o644)
	return dir
}

func gitCall(t *testing.T, dir string, args map[string]any) (string, error) {
	t.Helper()
	args["dir"] = dir
	out, _, err := Execute(context.Background(), llm.ToolCall{Name: "git", Args: args})
	return out, err
}

func TestGitTool(t *testing.T) {
	dir := gitRepo(t)
	checks := []struct {
		args map[string]any
		want []string
	}{
		{map[string]any{"action": "status"}, []string{"## main", " M a.txt"}},
		{map[string]any{"action": "diff"}, []string{"-two", "+TWO"}},
		{map[string]any{"action": "diff", "staged": true}, []string{"(no differences)"}},
		{map[string]any{"action": "diff", "stat": true}, []string{"a.txt | 2 +-"}},
		{map[string]any{"action": "log"}, []string{"T: first commit"}},
		{map[string]any{"action": "show", "stat": true}, []string{"first commit", "a.txt | 2 ++"}},
		{map[string]any{"action": "blame", "path": "a.txt", "start_line": float64(1), "end_line": float64(1)}, []string{"one"}},
	}
	for _, c := range checks {
		out, err := gitCall(t, dir, c.args)
		if err != nil {
			t.Errorf("%v: %v", c.args, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%v: missing %q in:\n%s", c.args, w, out)
			}
		}
	}
	for _, bad := range []map[string]any{
		{"action": "diff", "ref": "--output=/tmp/pwned"},
		{"action": "log", "path": "--all"},
		{"action": "blame"},
		{"action": "push"},
	} {
		if _, err := gitCall(t, dir, bad); err == nil {
			t.Errorf("%v: accepted", bad)
		}
	}
	if _, err := os.Stat("/tmp/pwned"); err == nil {
		t.Error("an option was passed through as a ref")
	}
}

func TestListDirectoryTree(t *testing.T) {
	root := writeTree(t, map[string]string{
		"a.go":            "",
		"cmd/main.go":     "",
		"internal/x/y.go": "",
		"internal/x/z.go": "",
		"internal/w.go":   "",
	})
	out, _, err := Execute(context.Background(), llm.ToolCall{Name: "list_directory", Args: map[string]any{"path": root, "depth": float64(2)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"(5 files under", "cmd/\n  main.go", "internal/\n  x/ (2 files)\n  w.go", "\na.go"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	out, _, _ = Execute(context.Background(), llm.ToolCall{Name: "list_directory", Args: map[string]any{"path": root}})
	if !strings.Contains(out, "internal/") || strings.Contains(out, "y.go") {
		t.Fatalf("depth 1:\n%s", out)
	}
	// Old sessions may still call map_workspace.
	out, _, err = Execute(context.Background(), llm.ToolCall{Name: "map_workspace", Args: map[string]any{"dir": root}})
	if err != nil || !strings.Contains(out, "y.go") {
		t.Fatalf("map_workspace alias: %v\n%s", err, out)
	}
}
