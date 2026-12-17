package tools

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

const (
	gitTimeout   = 20 * time.Second
	maxGitOutput = 256 * 1024
	maxGitLog    = 200
)

// gitSafety turns off everything that could make a read-only git command
// run another program or wait for input: pagers, external diff and
// textconv drivers, fsmonitor hooks, credential prompts.
var gitSafety = []string{
	"--no-pager",
	"-c", "core.fsmonitor=false",
	"-c", "core.pager=cat",
	"-c", "diff.external=",
	"-c", "credential.helper=",
	"-c", "color.ui=false",
}

// reGitRef accepts revision expressions (HEAD~2, main...feature, v1.2^{},
// abc123, origin/main, @{u}) but nothing that could be read as an option.
var reGitRef = regexp.MustCompile(`^[A-Za-z0-9_./~^@{}:+-]+$`)

func GitDefinition() llm.Tool {
	return llm.Tool{
		Name: "git",
		Description: "Read-only git: status, diff, log, show and blame of the repository, without asking for approval. " +
			"Use it instead of run_command for these. diff: working tree changes (staged for the index, ref to compare with a commit or range like main...HEAD, stat for a summary). " +
			"log: one line per commit (path to limit it to a file). show: one commit's message and patch. blame: who last changed each line (path required, start_line/end_line to narrow).",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{"status", "diff", "log", "show", "blame"},
				},
				"path":       map[string]any{"type": "string", "description": "Limit to this file or directory (relative to dir)"},
				"ref":        map[string]any{"type": "string", "description": "Commit, branch or range (HEAD~3, main...HEAD, a1b2c3d). show defaults to HEAD."},
				"staged":     map[string]any{"type": "boolean", "description": "diff: the staged changes instead of the unstaged ones"},
				"stat":       map[string]any{"type": "boolean", "description": "diff/show: only the per-file summary of changed lines"},
				"max_count":  map[string]any{"type": "integer", "description": "log: number of commits (default 20, max 200)"},
				"start_line": map[string]any{"type": "integer", "description": "blame: first line"},
				"end_line":   map[string]any{"type": "integer", "description": "blame: last line"},
				"dir":        map[string]any{"type": "string", "description": "Directory inside the repository to run in (default: .)"},
			},
			"required": []string{"action"},
		},
	}
}

// gitArgs builds the git command line for a call.
func gitArgs(args map[string]any) ([]string, error) {
	action, _ := args["action"].(string)
	path, _ := args["path"].(string)
	ref, _ := args["ref"].(string)
	path, ref = strings.TrimSpace(path), strings.TrimSpace(ref)
	if ref != "" && (strings.HasPrefix(ref, "-") || !reGitRef.MatchString(ref)) {
		return nil, fmt.Errorf("git: invalid ref %q", ref)
	}
	if strings.HasPrefix(path, "-") {
		return nil, fmt.Errorf("git: invalid path %q", path)
	}
	staged, _ := args["staged"].(bool)
	stat, _ := args["stat"].(bool)
	withPath := func(a []string) []string {
		if path != "" {
			a = append(a, "--", path)
		}
		return a
	}

	switch action {
	case "status":
		return withPath([]string{"status", "--short", "--branch", "--untracked-files=normal"}), nil
	case "diff":
		a := []string{"diff", "--no-ext-diff", "--no-textconv"}
		if stat {
			a = append(a, "--stat")
		}
		if staged {
			a = append(a, "--staged")
		}
		if ref != "" {
			a = append(a, ref)
		}
		return withPath(a), nil
	case "log":
		n, _ := intArg(args, "max_count")
		if n <= 0 {
			n = 20
		}
		n = min(n, maxGitLog)
		a := []string{"log", fmt.Sprintf("--max-count=%d", n), "--date=short", "--format=%h %ad %an: %s"}
		if ref != "" {
			a = append(a, ref)
		}
		return withPath(a), nil
	case "show":
		if ref == "" {
			ref = "HEAD"
		}
		a := []string{"show", "--no-ext-diff", "--no-textconv", "--date=short", "--format=commit %H%nAuthor: %an <%ae>%nDate:   %ad%n%n%B"}
		if stat {
			a = append(a, "--stat")
		}
		a = append(a, ref)
		return withPath(a), nil
	case "blame":
		if path == "" {
			return nil, fmt.Errorf("git: blame needs a path")
		}
		a := []string{"blame", "--date=short"}
		s, _ := intArg(args, "start_line")
		e, _ := intArg(args, "end_line")
		if s > 0 || e > 0 {
			s = max(s, 1)
			if e < s {
				a = append(a, fmt.Sprintf("-L%d,", s))
			} else {
				a = append(a, fmt.Sprintf("-L%d,%d", s, e))
			}
		}
		if ref != "" {
			a = append(a, ref)
		}
		return append(a, "--", path), nil
	case "":
		return nil, fmt.Errorf("git: missing 'action' (status, diff, log, show or blame)")
	default:
		return nil, fmt.Errorf("git: unknown action %q (use status, diff, log, show or blame)", action)
	}
}

func runGit(ctx context.Context, call llm.ToolCall) (string, error) {
	sub, err := gitArgs(call.Args)
	if err != nil {
		return "", err
	}
	dir, _ := call.Args["dir"].(string)
	if dir == "" {
		dir = "."
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", fmt.Errorf("git: git is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append(append([]string(nil), gitSafety...), sub...)...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat", "PAGER=cat")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{buf: &stdout, max: maxGitOutput}
	cmd.Stderr = &limitedWriter{buf: &stderr, max: 8 * 1024}
	runErr := cmd.Run()
	out := strings.TrimRight(stdout.String(), "\n")
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		return "", fmt.Errorf("git %s: %s", sub[0], msg)
	}
	if stdout.Len() >= maxGitOutput {
		out += fmt.Sprintf("\n… (output cut at %d KB; narrow it with path, ref or stat)", maxGitOutput/1024)
	}
	if out == "" {
		switch sub[0] {
		case "diff":
			return "(no differences)", nil
		case "log":
			return "(no commits)", nil
		}
		return "(no output)", nil
	}
	return out, nil
}

// limitedWriter keeps the first max bytes and discards the rest.
type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}
