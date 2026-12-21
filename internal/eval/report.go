package eval

import (
	"fmt"
	"sort"
	"strings"
)

// Summary renders results as a markdown table: one row per task, mode and
// window, then one per mode and window over all tasks. The mode column
// appears only when the results mix modes or include lead runs.
func Summary(results []Result) string {
	type key struct {
		task   string
		mode   string
		window int
	}
	groups := map[key][]Result{}
	totals := map[key][]Result{}
	var keys, totalKeys []key
	showMode := false
	skipped := map[string]string{} // task → setup error
	for _, r := range results {
		if r.SetupError != "" {
			skipped[r.Task] = r.SetupError
			continue
		}
		mode := modeOf(r)
		if mode != "solo" {
			showMode = true
		}
		k := key{r.Task, mode, r.Window}
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], r)
		tk := key{"", mode, r.Window}
		if _, ok := totals[tk]; !ok {
			totalKeys = append(totalKeys, tk)
		}
		totals[tk] = append(totals[tk], r)
	}
	less := func(ks []key) func(i, j int) bool {
		return func(i, j int) bool {
			a, b := ks[i], ks[j]
			if a.task != b.task {
				return a.task < b.task
			}
			if a.window != b.window {
				return a.window < b.window
			}
			return a.mode > b.mode // solo before lead
		}
	}
	sort.Slice(keys, less(keys))
	sort.Slice(totalKeys, less(totalKeys))

	var b strings.Builder
	if showMode {
		b.WriteString("| task | mode | window | passed | avg tokens in | subagent share | peak request | peak subagent request | tool calls | delegations | lead edits refused | compactions | prunes | overflows | avg time |\n")
		b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	} else {
		b.WriteString("| task | window | passed | avg tokens in | peak request | tool calls | compactions | prunes | overflows | avg time |\n")
		b.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
	}
	for _, k := range keys {
		b.WriteString(row(k.task, k.mode, k.window, groups[k], showMode))
	}
	for _, k := range totalKeys {
		b.WriteString(row("**all**", k.mode, k.window, totals[k], showMode))
	}
	if len(skipped) > 0 {
		names := make([]string, 0, len(skipped))
		for n := range skipped {
			names = append(names, n)
		}
		sort.Strings(names)
		b.WriteString("\nNot run (setup failed):\n")
		for _, n := range names {
			fmt.Fprintf(&b, "- %s: %s\n", n, skipped[n])
		}
	}
	return b.String()
}

func modeOf(r Result) string {
	if r.Mode == "" {
		return "solo"
	}
	return r.Mode
}

func row(name, mode string, window int, rs []Result, showMode bool) string {
	n := len(rs)
	var pass, in, sub, peak, peakSub, calls, deleg, refused, comp, prune, over int
	var secs float64
	est := false
	for _, r := range rs {
		if r.Passed {
			pass++
		}
		in += r.InputTokens
		sub += r.SubInputTokens
		peak = max(peak, r.PeakInput)
		peakSub = max(peakSub, r.PeakSubInput)
		calls += r.ToolCalls
		deleg += r.Delegations
		refused += r.LeadRefused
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
	if !showMode {
		return fmt.Sprintf("| %s | %s | %d/%d | %s%s | %s | %.1f | %d | %d | %d | %.0fs |\n",
			name, kTok(window), pass, n, tilde, kTok(in/n), kTok(peak), float64(calls)/float64(n), comp, prune, over, secs/float64(n))
	}
	share := "–"
	if in > 0 && sub > 0 {
		share = fmt.Sprintf("%.0f%%", 100*float64(sub)/float64(in))
	}
	subPeak := "–"
	if peakSub > 0 {
		subPeak = kTok(peakSub)
	}
	return fmt.Sprintf("| %s | %s | %s | %d/%d | %s%s | %s | %s | %s | %.1f | %.1f | %d | %d | %d | %d | %.0fs |\n",
		name, mode, kTok(window), pass, n, tilde, kTok(in/n), share, kTok(peak), subPeak,
		float64(calls)/float64(n), float64(deleg)/float64(n), refused, comp, prune, over, secs/float64(n))
}

func kTok(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}
