// Package eval runs aig headless on small coding tasks at several context
// windows and checks the results, so changes to context handling can be
// measured instead of guessed. See cmd/aig-eval.
//
// A task lives in <dir>/tasks/<name>/task.json and works on a copy of a
// fixture repository, <dir>/repos/<repo>. Patches turn the copy into the
// task's starting point (a bug to find, say); hidden files (tests the agent
// must not see) are added only before the checks run.
package eval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Task is one eval task.
type Task struct {
	Name   string `json:"-"`
	Repo   string `json:"repo"`
	Kind   string `json:"kind"`
	Prompt string `json:"prompt"`
	// Patches are applied to the fresh copy; each Old must occur once.
	Patches []Patch `json:"patches"`
	// Hidden files (path → content) are written just before the checks.
	Hidden map[string]string `json:"hidden"`
	// Check commands must all exit 0 (argv, run in the work dir).
	Check [][]string `json:"check"`
	// Unchanged files must still match the fixture.
	Unchanged []string `json:"unchanged"`
	// Absent regular expressions must match no .go file.
	Absent []string `json:"absent"`
	// TimeoutSec bounds the agent's run (default 600).
	TimeoutSec int `json:"timeout_sec"`
}

// Patch replaces Old with New in File.
type Patch struct {
	File string `json:"file"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

// LoadTasks reads dir/tasks/*/task.json, sorted by name. only, if not
// empty, keeps the named tasks (an unknown name is an error).
func LoadTasks(dir string, only []string) ([]Task, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "tasks", "*", "task.json"))
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, n := range only {
		want[n] = true
	}
	var out []Task
	for _, p := range paths {
		name := filepath.Base(filepath.Dir(p))
		if len(want) > 0 && !want[name] {
			continue
		}
		delete(want, name)
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var t Task
		if err := json.Unmarshal(data, &t); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		t.Name = name
		if t.Repo == "" || t.Prompt == "" || len(t.Check) == 0 {
			return nil, fmt.Errorf("%s: repo, prompt and check are required", p)
		}
		out = append(out, t)
	}
	if len(want) > 0 {
		var missing []string
		for n := range want {
			missing = append(missing, n)
		}
		sort.Strings(missing)
		return nil, fmt.Errorf("no such task: %s", strings.Join(missing, ", "))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Prepare copies the task's repository into work (with LF line endings),
// applies its patches and
// commits the result to a fresh git repository (when git is installed), so
// the agent's repo map and checkpoints work as in a real project.
func Prepare(t Task, dir, work string) error {
	if err := copyTree(filepath.Join(dir, "repos", t.Repo), work); err != nil {
		return err
	}
	for _, p := range t.Patches {
		path := filepath.Join(work, filepath.FromSlash(p.File))
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("patch: %w", err)
		}
		if n := strings.Count(string(data), p.Old); n != 1 {
			return fmt.Errorf("patch %s: old text found %d times, want 1", p.File, n)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(data), p.Old, p.New, 1)), 0o644); err != nil {
			return err
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.name=aig-eval", "-c", "user.email=eval@localhost", "commit", "-q", "-m", "task start"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %v: %s", args[0], err, out)
		}
	}
	return nil
}

// Verify runs the task's checks in work. It returns "" when they pass, or
// what failed.
func Verify(ctx context.Context, t Task, dir, work string) string {
	var fails []string
	for _, f := range t.Unchanged {
		want, err1 := os.ReadFile(filepath.Join(dir, "repos", t.Repo, filepath.FromSlash(f)))
		got, err2 := os.ReadFile(filepath.Join(work, filepath.FromSlash(f)))
		if err1 != nil || err2 != nil || !bytes.Equal(toLF(want), toLF(got)) {
			fails = append(fails, f+" was changed")
		}
	}
	for _, pat := range t.Absent {
		re, err := regexp.Compile(pat)
		if err != nil {
			fails = append(fails, fmt.Sprintf("bad absent pattern %q", pat))
			continue
		}
		_ = filepath.WalkDir(work, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == ".git" {
				return filepath.SkipDir
			}
			if d.IsDir() || filepath.Ext(p) != ".go" {
				return nil
			}
			if data, err := os.ReadFile(p); err == nil && re.Match(data) {
				rel, _ := filepath.Rel(work, p)
				fails = append(fails, fmt.Sprintf("%s still matches %s", filepath.ToSlash(rel), pat))
			}
			return nil
		})
	}
	for name, content := range t.Hidden {
		path := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			fails = append(fails, err.Error())
		} else if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			fails = append(fails, err.Error())
		}
	}
	for _, argv := range t.Check {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
		cmd.Dir = work
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			fails = append(fails, fmt.Sprintf("%s: %v\n%s", strings.Join(argv, " "), err, tail(string(out), 1500)))
		}
	}
	return strings.Join(fails, "\n")
}

// Result is one run of one task at one window.
type Result struct {
	Task   string `json:"task"`
	Kind   string `json:"kind"`
	Window int    `json:"window"`
	Lean   string `json:"lean,omitempty"`
	// Mode is "solo" (the agent codes itself) or "lead" (aig --lead: it
	// delegates coding to worker subagents).
	Mode    string `json:"mode,omitempty"`
	Model   string `json:"model"`
	Run     int    `json:"run"`
	Passed  bool   `json:"passed"`
	Failure string `json:"failure,omitempty"`
	// SetupError means the task could not be set up, so the agent never
	// ran; such runs are left out of the summary's counts.
	SetupError string `json:"setup_error,omitempty"`
	AgentErr   string `json:"agent_error,omitempty"`
	Requests   int    `json:"requests"`
	ToolCalls  int    `json:"tool_calls"`
	// InputTokens and OutputTokens are summed over the run's requests.
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	// PeakInput is the largest single request of the main agent (the lead
	// in lead mode); subagent requests are counted apart.
	PeakInput int `json:"peak_input"`
	// SubRequests and SubInputTokens are the subagents' share of Requests
	// and InputTokens (workers, explore); PeakSubInput is their largest
	// request.
	SubRequests    int `json:"sub_requests,omitempty"`
	SubInputTokens int `json:"sub_input_tokens,omitempty"`
	PeakSubInput   int `json:"peak_sub_input,omitempty"`
	// Delegations counts delegate calls; LeadRefused counts the lead's own
	// edits that were refused as too large (lead mode).
	Delegations int     `json:"delegations,omitempty"`
	LeadRefused int     `json:"lead_refused,omitempty"`
	Compactions int     `json:"compactions"`
	Prunes      int     `json:"prunes"`
	Overflows   int     `json:"overflows"`
	Estimated   bool    `json:"estimated,omitempty"`
	CostUSD     float64 `json:"cost_usd,omitempty"`
	Seconds     float64 `json:"seconds"`
}

// Agent says how to run aig.
type Agent struct {
	Bin      string // aig binary
	Provider string
	Model    string
	Lean     string   // --lean, "" = config
	Lead     bool     // --lead
	Extra    []string // more arguments
}

// RunAgent runs aig -p on the task in work (a directory of its own inside
// a scratch directory, which also gets the run's saved session) with the given window and
// fills r from its stream-json output.
func (a Agent) RunAgent(ctx context.Context, t Task, work string, window int, r *Result) error {
	timeout := time.Duration(t.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{"-p", "--output-format", "stream-json", "-q", "--permission-mode", "auto",
		"--context-window", fmt.Sprint(window)}
	if a.Lean != "" {
		args = append(args, "--lean", a.Lean)
	}
	if a.Lead {
		args = append(args, "--lead")
	}
	if a.Provider != "" {
		args = append(args, "--provider", a.Provider)
	}
	if a.Model != "" {
		args = append(args, "--model", a.Model)
	}
	args = append(append(args, a.Extra...), t.Prompt)
	cmd := exec.CommandContext(ctx, a.Bin, args...)
	cmd.Dir = work
	// Sessions go next to the work dir, not into the user's history.
	cmd.Env = append(os.Environ(), "AIG_SESSION_DIR="+filepath.Join(filepath.Dir(work), "sessions"))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return err
	}
	parseErr := parseStream(stdout, r)
	err = cmd.Wait()
	r.Seconds = time.Since(start).Seconds()
	switch {
	case ctx.Err() != nil:
		r.AgentErr = fmt.Sprintf("timed out after %s", timeout)
	case err != nil && r.AgentErr == "":
		r.AgentErr = strings.TrimSpace(err.Error() + ": " + tail(stderr.String(), 500))
	}
	return parseErr
}

// parseStream reads aig's stream-json events into r.
func parseStream(rd interface{ Read([]byte) (int, error) }, r *Result) error {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var ev struct {
			Type        string   `json:"type"`
			Name        string   `json:"name"`
			Result      string   `json:"result"`
			Denied      bool     `json:"denied"`
			Text        string   `json:"text"`
			InputTokens int      `json:"input_tokens"`
			Subagent    bool     `json:"subagent"`
			Reported    bool     `json:"reported"`
			Model       string   `json:"model"`
			IsError     bool     `json:"is_error"`
			Error       string   `json:"error"`
			Requests    int      `json:"requests"`
			ToolCalls   int      `json:"tool_calls"`
			CostUSD     *float64 `json:"cost_usd"`
			DurationMS  int64    `json:"duration_ms"`
			Usage       struct {
				InputTokens  int  `json:"input_tokens"`
				OutputTokens int  `json:"output_tokens"`
				Estimated    bool `json:"estimated"`
			} `json:"usage"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "init":
			r.Model = ev.Model
		case "usage":
			if ev.Subagent {
				r.SubRequests++
				r.SubInputTokens += ev.InputTokens
				r.PeakSubInput = max(r.PeakSubInput, ev.InputTokens)
			} else {
				r.PeakInput = max(r.PeakInput, ev.InputTokens)
			}
		case "tool_start":
			if ev.Name == "delegate" {
				r.Delegations++
			}
		case "tool_result":
			if ev.Denied && strings.HasPrefix(ev.Result, "Lead mode: this edit") {
				r.LeadRefused++
			}
		case "notice":
			switch {
			case strings.Contains(ev.Text, "Context compacted"):
				r.Compactions++
			case strings.Contains(ev.Text, "Pruned"):
				r.Prunes++
			case strings.Contains(ev.Text, "didn't fit the context window"):
				r.Overflows++
			}
		case "result":
			r.Requests, r.ToolCalls = ev.Requests, ev.ToolCalls
			r.InputTokens, r.OutputTokens = ev.Usage.InputTokens, ev.Usage.OutputTokens
			r.Estimated = ev.Usage.Estimated
			if ev.CostUSD != nil {
				r.CostUSD = *ev.CostUSD
			}
			if ev.IsError {
				r.AgentErr = ev.Error
			}
		}
	}
	return sc.Err()
}

func copyTree(src, dst string) error {
	if _, err := os.Stat(src); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, toLF(data), 0o644)
	})
}

// toLF turns CRLF line endings into LF. A Windows checkout with
// core.autocrlf has CRLF fixtures, while task patches and checks are
// written with LF.
func toLF(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
