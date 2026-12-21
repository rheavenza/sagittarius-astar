package agent

import (
	"fmt"
	"sort"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
)

// Lean mode is the profile for models with small context windows (8k–32k
// tokens): the fixed part of every request (tool schemas, prompt) shrinks,
// rarely used tools are loaded only when the model asks for them, and the
// sizes of reads and stored outputs follow the window. Window-scaled sizes
// apply in every mode; they only bite below about 48k tokens.

// LeanMode chooses when lean mode is on.
type LeanMode int32

const (
	// LeanAuto turns lean mode on for windows below LeanWindow.
	LeanAuto LeanMode = iota
	// LeanOn always uses lean mode.
	LeanOn
	// LeanOff never does.
	LeanOff
)

// LeanWindow is the window (tokens) below which LeanAuto turns lean mode on.
const LeanWindow = 48_000

// ParseLeanMode parses the config value: "", "auto", "on" or "off".
func ParseLeanMode(s string) (LeanMode, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return LeanAuto, true
	case "on", "true", "yes":
		return LeanOn, true
	case "off", "false", "no":
		return LeanOff, true
	}
	return LeanAuto, false
}

// IsLean reports whether mode turns lean mode on for window.
func IsLean(mode LeanMode, window int) bool {
	switch mode {
	case LeanOn:
		return true
	case LeanOff:
		return false
	}
	return window > 0 && window < LeanWindow
}

// SetLeanMode sets when lean mode is on.
func (a *Agent) SetLeanMode(m LeanMode) { a.leanMode.Store(int32(m)) }

// Lean reports whether lean mode is on for the current window.
func (a *Agent) Lean() bool {
	w, _ := a.budget.get()
	return IsLean(LeanMode(a.leanMode.Load()), w)
}

// Sizes as shares of the window, at ~4 bytes per token.
const (
	readShare   = 0.08 // one read_file answer
	searchShare = 0.06 // one search_regex answer
	minRead     = 2048
	minSearch   = 1536
)

// windowBytes is share of window tokens in bytes, within [lo, hi].
func windowBytes(window int, share float64, lo, hi int) int {
	return min(max(int(float64(window)*share*4), lo), hi)
}

// toolLimits sizes reads and searches for the current window.
func (a *Agent) toolLimits() tools.Limits {
	w, _ := a.budget.get()
	return tools.Limits{
		ReadBytes:   windowBytes(w, readShare, minRead, tools.DefaultLimits.ReadBytes),
		SearchBytes: windowBytes(w, searchShare, minSearch, tools.DefaultLimits.SearchBytes),
	}
}

// outputLimits are the stored-output sizes for the current window: results
// above spill are stored and shown as head and tail of preview bytes each;
// one read_output answer is at most readMax. A full read_file answer stays
// under spill, so it is never cut to head and tail.
func (a *Agent) outputLimits() (spill, preview, readMax int) {
	spill = a.toolLimits().ReadBytes + 1024
	if spill >= largeOutputBytes {
		return largeOutputBytes, outputPreviewBytes, readOutputMax
	}
	return spill, spill / 5, spill
}

// optionalTools are left out of requests in lean mode until the model
// enables them with more_tools.
var optionalTools = map[string]string{
	"git":        "read git state (status, diff, log, show, blame)",
	"web_search": "search the web",
	"web_fetch":  "fetch a web page as text",
	"repo_map":   "map of a directory's definitions with line numbers",
}

const moreToolsName = "more_tools"

// leanDefs shrinks defs for lean mode: optional and MCP tools the model has
// not enabled are dropped (more_tools lists them), and descriptions are cut
// to their first sentence. defs is not modified.
func (a *Agent) leanDefs(defs []llm.Tool) []llm.Tool {
	enabled := a.enabledTools()
	var hidden []string
	out := make([]llm.Tool, 0, len(defs)+1)
	for _, d := range defs {
		_, optional := optionalTools[d.Name]
		isMCP := a.mcp != nil && a.mcp.IsMCPTool(d.Name)
		if (optional || isMCP) && !enabled[d.Name] {
			hidden = append(hidden, d.Name)
			continue
		}
		out = append(out, shortenTool(d))
	}
	if len(hidden) > 0 {
		out = append(out, moreToolsDefinition(hidden))
	}
	return out
}

// shortenTool returns d with its description and its parameters'
// descriptions cut to the first sentence.
func shortenTool(d llm.Tool) llm.Tool {
	d.Description = firstSentence(d.Description, 240)
	if p, ok := d.Parameters.(map[string]any); ok {
		d.Parameters = shortenSchema(p)
	}
	return d
}

func shortenSchema(v map[string]any) map[string]any {
	if v == nil {
		return nil
	}
	out := make(map[string]any, len(v))
	for k, x := range v {
		switch y := x.(type) {
		case map[string]any:
			out[k] = shortenSchema(y)
		case string:
			if k == "description" {
				y = firstSentence(y, 120)
			}
			out[k] = y
		default:
			out[k] = x
		}
	}
	return out
}

// firstSentence returns s up to the end of its first sentence, at most max
// bytes (cut on a word boundary).
func firstSentence(s string, max int) string {
	s = strings.TrimSpace(s)
	for i := 0; i+1 < len(s); i++ {
		if (s[i] == '.' || s[i] == ';') && (s[i+1] == ' ' || s[i+1] == '\n') {
			s = s[:i+1]
			break
		}
	}
	if len(s) <= max {
		return s
	}
	cut := tools.TruncateUTF8(s, max)
	if i := strings.LastIndexByte(cut, ' '); i > max/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

func moreToolsDefinition(hidden []string) llm.Tool {
	sort.Strings(hidden)
	return llm.Tool{
		Name:        moreToolsName,
		Description: "Enable extra tools for the rest of the session. Available: " + strings.Join(hidden, ", ") + ". Call without enable to see what each does.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"enable": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tool names to enable"},
			},
		},
	}
}

func (a *Agent) enabledTools() map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]bool, len(a.extraTools))
	for k := range a.extraTools {
		out[k] = true
	}
	return out
}

// runMoreTools enables optional tools, or describes them.
func (a *Agent) runMoreTools(call llm.ToolCall) outcome {
	var names []string
	if list, ok := call.Args["enable"].([]any); ok {
		for _, x := range list {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				names = append(names, strings.TrimSpace(s))
			}
		}
	}
	known := func(n string) string {
		if d, ok := optionalTools[n]; ok {
			return d
		}
		if a.mcp != nil && a.mcp.IsMCPTool(n) {
			return "MCP tool"
		}
		return ""
	}
	if len(names) == 0 {
		var b strings.Builder
		b.WriteString("Tools you can enable with more_tools {\"enable\": [names]}:\n")
		var all []string
		for n := range optionalTools {
			all = append(all, n)
		}
		if a.mcp != nil {
			for _, t := range a.mcp.LLMTools() {
				all = append(all, t.Name)
			}
		}
		sort.Strings(all)
		for _, n := range all {
			desc := known(n)
			if desc == "MCP tool" {
				for _, t := range a.mcp.LLMTools() {
					if t.Name == n {
						desc = "MCP: " + firstSentence(t.Description, 120)
					}
				}
			}
			fmt.Fprintf(&b, "- %s: %s\n", n, desc)
		}
		return outcome{result: strings.TrimSpace(b.String())}
	}
	var ok, bad []string
	a.mu.Lock()
	if a.extraTools == nil {
		a.extraTools = map[string]bool{}
	}
	for _, n := range names {
		if known(n) == "" {
			bad = append(bad, n)
			continue
		}
		a.extraTools[n] = true
		ok = append(ok, n)
	}
	a.mu.Unlock()
	var parts []string
	if len(ok) > 0 {
		parts = append(parts, "Enabled: "+strings.Join(ok, ", ")+". They are available from your next response on.")
	}
	if len(bad) > 0 {
		parts = append(parts, "Unknown: "+strings.Join(bad, ", ")+". Call more_tools without enable to list them.")
	}
	return outcome{result: strings.Join(parts, " ")}
}

// budgetNote is the context-usage line sent at the end of a request once
// the history fills a good part of the window (40% in lean mode, 60%
// otherwise), so the model reads more narrowly as room runs out.
func budgetNote(used, window int, lean bool) string {
	at := 0.6
	if lean {
		at = 0.4
	}
	if window <= 0 || float64(used) < float64(window)*at {
		return ""
	}
	return fmt.Sprintf("%s ~%s of %s tokens used. Read narrowly (symbol, outline, line ranges, search with output_mode \"files\") and don't re-read code already shown.",
		budgetNotePrefix, kTokens(used), kTokens(window))
}

const budgetNotePrefix = "Context:"
