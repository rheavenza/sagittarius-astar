// Command aig-eval measures aig on small coding tasks at several context
// windows (see internal/eval and eval/README.md):
//
//	go run ./cmd/aig-eval -windows 8192,16384,32768 -runs 2
//
// It builds aig from this checkout unless -aig names a binary, runs each
// task headless in a scratch copy of its fixture repository with
// --context-window, checks the result, appends one JSON line per run to
// -out and prints a markdown summary. Runs use the provider, model and API
// keys from your aig config (or -provider / -model) and cost real tokens.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/eval"
)

func main() {
	var (
		bin      = flag.String("aig", "", "aig binary to test (default: build ./cmd/aig)")
		dir      = flag.String("dir", filepath.Join("eval", "testdata"), "directory with tasks/ and repos/")
		only     = flag.String("tasks", "", "comma-separated task names (default: all)")
		windows  = flag.String("windows", "8192,16384,32768", "comma-separated context windows in tokens")
		runs     = flag.Int("runs", 1, "runs per task and window")
		provider = flag.String("provider", "", "provider (default: from config)")
		model    = flag.String("model", "", "model (default: from config)")
		lean     = flag.String("lean", "", "pass --lean auto|on|off to aig (default: config)")
		modes    = flag.String("modes", "solo", "comma-separated modes: solo (the agent codes itself), lead (aig --lead: it delegates to worker subagents)")
		out      = flag.String("out", "eval-results.jsonl", "file the results are appended to")
		keep     = flag.Bool("keep", false, "keep the scratch directories")
	)
	flag.Parse()
	if err := run(*bin, *dir, *only, *windows, *modes, *runs, eval.Agent{Provider: *provider, Model: *model, Lean: *lean}, *out, *keep); err != nil {
		fmt.Fprintln(os.Stderr, "aig-eval:", err)
		os.Exit(1)
	}
}

func run(bin, dir, only, windowList, modeList string, runs int, agent eval.Agent, out string, keep bool) error {
	var names []string
	if only != "" {
		names = strings.Split(only, ",")
	}
	tasks, err := eval.LoadTasks(dir, names)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		return fmt.Errorf("no tasks in %s", dir)
	}
	var ws []int
	for _, s := range strings.Split(windowList, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < 1024 {
			return fmt.Errorf("bad window %q", s)
		}
		ws = append(ws, n)
	}
	var modes []string
	for _, s := range strings.Split(modeList, ",") {
		switch m := strings.TrimSpace(s); m {
		case "solo", "lead":
			modes = append(modes, m)
		default:
			return fmt.Errorf("bad mode %q (solo or lead)", s)
		}
	}

	scratch, err := os.MkdirTemp("", "aig-eval-")
	if err != nil {
		return err
	}
	if keep {
		fmt.Fprintln(os.Stderr, "scratch:", scratch)
	} else {
		defer os.RemoveAll(scratch)
	}
	if bin == "" {
		bin = filepath.Join(scratch, "aig")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		fmt.Fprintln(os.Stderr, "building aig…")
		build := exec.Command("go", "build", "-o", bin, "./cmd/aig")
		build.Stdout, build.Stderr = os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			return fmt.Errorf("building aig: %w", err)
		}
	}
	if abs, err := filepath.Abs(bin); err == nil {
		bin = abs
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	agent.Bin = bin

	f, err := os.OpenFile(out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var results []eval.Result
	total, n := len(tasks)*len(ws)*len(modes)*runs, 0
	for _, t := range tasks {
		for _, w := range ws {
			for i := 1; i <= runs; i++ {
				// Modes alternate within a run, so a slow patch of the
				// provider hits both alike.
				for _, mode := range modes {
					if ctx.Err() != nil {
						break
					}
					n++
					agent := agent
					agent.Lead = mode == "lead"
					r := eval.Result{Task: t.Name, Kind: t.Kind, Window: w, Lean: agent.Lean, Mode: mode, Run: i}
					fmt.Fprintf(os.Stderr, "[%d/%d] %s @ %d tokens, %s, run %d… ", n, total, t.Name, w, mode, i)
					work := filepath.Join(scratch, fmt.Sprintf("%s-%d-%s-%d", t.Name, w, mode, i), "repo")
					if err := os.MkdirAll(work, 0o755); err != nil {
						return err
					}
					if err := eval.Prepare(t, dir, work); err != nil {
						// A broken task shouldn't end the whole eval.
						r.SetupError = err.Error()
						fmt.Fprintf(os.Stderr, "SETUP ERROR: %v\n", err)
						results = append(results, r)
						if err := enc.Encode(r); err != nil {
							return err
						}
						continue
					}
					if err := agent.RunAgent(ctx, t, work, w, &r); err != nil {
						r.AgentErr = strings.TrimSpace(r.AgentErr + " " + err.Error())
					}
					if ctx.Err() == nil {
						r.Failure = eval.Verify(ctx, t, dir, work)
						r.Passed = r.Failure == ""
					}
					status := "PASS"
					if !r.Passed {
						status = "FAIL"
					}
					extra := ""
					if agent.Lead {
						extra = fmt.Sprintf(", %d delegations", r.Delegations)
					}
					fmt.Fprintf(os.Stderr, "%s (%d requests, %d tool calls%s, peak %d tokens, %.0fs)\n", status, r.Requests, r.ToolCalls, extra, r.PeakInput, r.Seconds)
					if r.AgentErr != "" {
						fmt.Fprintln(os.Stderr, "   agent:", r.AgentErr)
						if r.Requests == 0 && strings.Contains(r.AgentErr, "configuration error") {
							return fmt.Errorf("aig could not start; fix its configuration first")
						}
					}
					if r.Failure != "" {
						fmt.Fprintln(os.Stderr, "   "+strings.ReplaceAll(firstLines(r.Failure, 6), "\n", "\n   "))
					}
					results = append(results, r)
					if err := enc.Encode(r); err != nil {
						return err
					}
				}
			}
		}
	}
	if len(results) > 0 {
		fmt.Println(eval.Summary(results))
	}
	return ctx.Err()
}

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	return strings.Join(lines, "\n")
}
