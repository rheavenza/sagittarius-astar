package eval

import (
	"fmt"
	"sort"
	"strings"
)

// Summary renders results as a markdown table: one row per task and
// window, then one per window over all tasks.
func Summary(results []Result) string {
	type key struct {
		task   string
		window int
	}
	groups := map[key][]Result{}
	byWindow := map[int][]Result{}
	var keys []key
	for _, r := range results {
		k := key{r.Task, r.Window}
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], r)
		byWindow[r.Window] = append(byWindow[r.Window], r)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].task != keys[j].task {
			return keys[i].task < keys[j].task
		}
		return keys[i].window < keys[j].window
	})
	var b strings.Builder
	b.WriteString("| task | window | passed | avg tokens in | peak request | tool calls | compactions | prunes | overflows | avg time |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
	for _, k := range keys {
		b.WriteString(row(k.task, k.window, groups[k]))
	}
	windows := make([]int, 0, len(byWindow))
	for w := range byWindow {
		windows = append(windows, w)
	}
	sort.Ints(windows)
	for _, w := range windows {
		b.WriteString(row("**all**", w, byWindow[w]))
	}
	return b.String()
}

func row(name string, window int, rs []Result) string {
	n := len(rs)
	var pass, in, peak, calls, comp, prune, over int
	var secs float64
	est := false
	for _, r := range rs {
		if r.Passed {
			pass++
		}
		in += r.InputTokens
		peak = max(peak, r.PeakInput)
		calls += r.ToolCalls
		comp += r.Compactions
		prune += r.Prunes
		over += r.Overflows
		secs += r.Seconds
		est = est || r.Estimated
	}
	tilde := ""
	if est {
		tilde = "~"
	}
	return fmt.Sprintf("| %s | %s | %d/%d | %s%s | %s | %.1f | %d | %d | %d | %.0fs |\n",
		name, kTok(window), pass, n, tilde, kTok(in/n), kTok(peak), float64(calls)/float64(n), comp, prune, over, secs/float64(n))
}

func kTok(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}
