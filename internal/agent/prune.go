package agent

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
)

// Pruning keeps tool output from piling up between compactions, without a
// summary request: earlier reads of a file that was read again or edited
// are replaced by a one-line note (superseded), and large tool outputs from
// older user turns are cut to a short preview (masked). It runs in one batch
// when the history passes pruneAt of the window and takes it down to
// pruneTo, so the rewritten prefix stays stable (and cacheable) for many
// requests instead of changing on every one.
const (
	// pruneAt is the share of the window at which old tool output is pruned.
	pruneAt = 0.50
	// pruneTo is the share masking stops at.
	pruneTo = 0.30
	// pruneKeepTurns: tool output of this many recent user turns is never
	// masked (identical re-reads are still superseded).
	pruneKeepTurns = 2
	// pruneMinBytes: smaller outputs are not worth masking.
	pruneMinBytes = 1024
	// pruneMinSave: a prune that saves less than this share of the window
	// is not applied (it would only churn the cached prefix).
	pruneMinSave = 0.05
	// maskPreviewBytes of a masked output stay in the history.
	maskPreviewBytes = 300
)

const supersededPrefix = "[superseded:"

// pruneHistory returns history with stale and old tool outputs shortened,
// until its raw token estimate is at most target, and how many outputs it
// superseded and masked.
func pruneHistory(history []llm.Message, target int) (out []llm.Message, superseded, masked int) {
	out = append([]llm.Message(nil), history...)

	calls := map[string]llm.ToolCall{}
	for _, m := range out {
		for _, c := range m.ToolCalls {
			calls[c.ID] = c
		}
	}

	// keepFrom: index of the first message of the last pruneKeepTurns user turns.
	keepFrom, seen := len(out), 0
	for i := len(out) - 1; i >= 0 && seen < pruneKeepTurns; i-- {
		if out[i].Role == llm.RoleUser {
			keepFrom, seen = i, seen+1
		}
	}
	if seen < pruneKeepTurns {
		keepFrom = 0
	}

	// Supersede reads, newest first: remember what later messages read and
	// wrote, per path.
	type later struct {
		reads  map[string]bool // read_file argument hashes
		writes bool
	}
	after := map[string]*later{}
	get := func(p string) *later {
		l := after[p]
		if l == nil {
			l = &later{reads: map[string]bool{}}
			after[p] = l
		}
		return l
	}
	for i := len(out) - 1; i >= 0; i-- {
		m := out[i]
		switch {
		case m.Role == llm.RoleAssistant:
			// A write's call precedes its result; mark it when we pass the
			// call, so reads before the call count as stale.
			for _, c := range m.ToolCalls {
				if tools.IsWriteTool(c.Name) {
					if p := pathArg(c); p != "" {
						get(p).writes = true
					}
				}
			}
		case m.Role == llm.RoleTool && m.ToolName == "read_file" && !isShortened(m.Content):
			c, ok := calls[m.ToolCallID]
			p := pathArg(c)
			if !ok || p == "" || strings.HasPrefix(m.Content, "Error") {
				continue
			}
			l := get(p)
			h := hashArguments(c.Args)
			why := ""
			switch {
			case l.reads[h]:
				why = "the same read was repeated later"
			case l.writes && i < keepFrom:
				why = "the file was edited later"
			}
			l.reads[h] = true
			if why != "" {
				out[i].Content = fmt.Sprintf("%s read_file %s output removed: %s. Read it again if you need its current text.]", supersededPrefix, p, why)
				superseded++
			}
		}
	}

	total := llm.EstimateHistoryTokens(out)
	for i := 0; i < keepFrom && total > target; i++ {
		m := out[i]
		if m.Role != llm.RoleTool || len(m.Content) < pruneMinBytes || isShortened(m.Content) ||
			m.ToolName == "explore" || m.ToolName == "todo_write" {
			continue
		}
		total -= llm.EstimateMessageTokens(m)
		what := m.ToolName
		if c, ok := calls[m.ToolCallID]; ok {
			what = describeCall(c)
		}
		out[i].Content = fmt.Sprintf("%s %d bytes of %s output from an earlier turn removed to save context. Run it again if you need it.]\n%s",
			elidedPrefix, len(m.Content), what, tools.TruncateUTF8(m.Content, maskPreviewBytes))
		total += llm.EstimateMessageTokens(out[i])
		masked++
	}
	return out, superseded, masked
}

func isShortened(s string) bool {
	return strings.HasPrefix(s, elidedPrefix) || strings.HasPrefix(s, supersededPrefix)
}

// pathArg is a call's file path, cleaned, or "".
func pathArg(c llm.ToolCall) string {
	p, _ := c.Args["path"].(string)
	if p == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// prune shortens old tool output when the history passes pruneAt of the
// window. The front-end is told with a HistoryEvent.
func (t *turn) prune(est, window int, factor float64) {
	if float64(est) <= float64(window)*pruneAt {
		return
	}
	target := int(float64(window) * pruneTo / factor)
	out, sup, mask := pruneHistory(t.history, target)
	if sup+mask == 0 {
		return
	}
	before := llm.EstimateHistoryTokens(t.history)
	after := llm.EstimateHistoryTokens(out)
	if float64(before-after)*factor < float64(window)*pruneMinSave {
		return
	}
	t.history = out
	t.emit(HistoryEvent{History: append([]llm.Message(nil), out...), Reason: "pruned"})
	t.emit(NoticeEvent{Level: NoticeInfo, Text: fmt.Sprintf("✂ Pruned %d old tool outputs: ~%s → ~%s tokens of %s",
		sup+mask, kTokens(int(float64(before)*factor)), kTokens(int(float64(after)*factor)), kTokens(window))})
}
