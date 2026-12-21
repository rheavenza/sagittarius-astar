package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
)

// exploreMaxRounds bounds an explore subagent's tool rounds; after that it
// must answer with what it found.
const exploreMaxRounds = 20

// explorePrompt is the subagent's system prompt. Its answer goes to the main
// agent, not to the user.
const explorePrompt = `You are an exploration subagent inside aig, a coding agent. The main agent sent you one question about the codebase. Investigate it with your read-only tools and answer it.

# Rules
- You cannot modify files, run commands, browse the web, or ask anyone anything. Only local read-only tools work, inside the workspace.
- Be efficient: orient with repo_map, search_regex (output_mode "files" for a quick overview, context for a few lines around each hit) find_files and find_symbol (definition and every use, with the enclosing function), then read_file with symbol ("Type.Method") or a line range. Don't read whole large files.
- Make independent calls in the same response: they run in parallel.
- Stop as soon as you can answer well. Don't explore beyond the question.

# Answer
Your answer is read by the main agent, which has not seen your tool output, so make it self-contained:
- Lead with the direct answer.
- Cite evidence as path:line, with function and type names, and explain how the pieces connect (call flow, data flow).
- Quote code only when the exact text matters (a signature, a condition), and keep quotes short.
- Say what you did not verify or could not find.
- No preamble and no offers of further help. Aim for under 400 words unless the question needs more.`

// exploreLimitMsg is sent when the subagent runs out of rounds.
const exploreLimitMsg = "You have reached the exploration limit. Do not call more tools: answer the question now from what you have found, and say what remains unverified."

// maxParallelExplores caps how many explore subagents of one batch run at
// once (each is a stream of requests on the subagent key).
const maxParallelExplores = 3

// subagentTagKey holds a subagent's progress tag when several run in
// parallel: "explore 2", "worker 3".
type subagentTagKey struct{}

// subagentTag is the prefix of a subagent's progress notices: def ("explore"
// or "worker"), or the numbered tag when several run in parallel.
func subagentTag(ctx context.Context, def string) string {
	if s, ok := ctx.Value(subagentTagKey{}).(string); ok {
		return s
	}
	return def
}

// startParallelExplores starts the explore calls of a batch that has more
// than one, at most maxParallelExplores at a time, and likewise the
// delegate calls of a lead turn (at most maxParallelWorkers), through the
// normal execute path (so plan mode and sub-turn rules still apply).
// runCalls takes each outcome from parallel[i] in order. wait cancels the
// ones whose results were not used (a loop breaker or an abort ended the
// batch) and blocks until all have stopped, so none emits after the batch
// is over.
func (t *turn) startParallelExplores(ctx context.Context, calls []llm.ToolCall) (parallel map[int]chan outcome, wait func()) {
	if t.sub {
		return nil, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	parallel = map[int]chan outcome{}
	start := func(name string, limit int) {
		var idx []int
		for i, c := range calls {
			if c.Name == name {
				idx = append(idx, i)
			}
		}
		if len(idx) < 2 {
			return
		}
		if name == "delegate" {
			if !t.lead {
				return
			}
			// Before the workers start, so none of them writes it.
			t.ensureCheckpoint()
		}
		sem := make(chan struct{}, limit)
		for n, i := range idx {
			ch := make(chan outcome, 1)
			parallel[i] = ch
			wg.Add(1)
			go func(call llm.ToolCall, tag string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					ch <- outcome{err: fmt.Errorf("%s: aborted", name)}
					return
				}
				ch <- t.execute(context.WithValue(ctx, subagentTagKey{}, tag), call)
			}(calls[i], fmt.Sprintf("%s %d", tagWord(name), n+1))
		}
	}
	start("explore", maxParallelExplores)
	start("delegate", maxParallelWorkers)
	if len(parallel) == 0 {
		cancel()
		return nil, func() {}
	}
	return parallel, func() {
		cancel()
		wg.Wait()
	}
}

func tagWord(name string) string {
	if name == "delegate" {
		return "worker"
	}
	return name
}

// exploreDefs are the tools an explore subagent may use: local read-only
// tools, without explore itself (no recursion).
func (a *Agent) exploreDefs() []llm.Tool {
	var out []llm.Tool
	defs := append(tools.Definitions(), a.indexDefs()...)
	if !a.outputs.empty() {
		defs = append(defs, readOutputDefinition())
	}
	for _, d := range defs {
		if r, ok := tools.RiskOf(d.Name); ok && r == tools.RiskRead && d.Name != "explore" {
			out = append(out, d)
		}
	}
	return out
}

// explore runs a subagent with a fresh context on the question and returns
// its final answer. Its tool calls are reported as progress notices.
func (t *turn) explore(ctx context.Context, call llm.ToolCall) outcome {
	question, _ := call.Args["question"].(string)
	question = strings.TrimSpace(question)
	if question == "" {
		return outcome{err: fmt.Errorf("explore: missing 'question' argument")}
	}
	if hints, _ := call.Args["hints"].(string); strings.TrimSpace(hints) != "" {
		question += "\n\nHints from the main agent: " + strings.TrimSpace(hints)
	}

	tag := subagentTag(ctx, "explore")
	t.emit(ToolStartEvent{Call: call, Auto: true})

	provider, own := t.subagentProvider()
	subModel := ""
	if own {
		_, subModel, _ = strings.Cut(t.a.subagentClient().label, ":")
		t.emit(NoticeEvent{Level: NoticeInfo, Text: "  ↳ " + tag + " on " + t.a.subagentClient().label})
	}

	ch := make(chan Event, 64)
	sub := &turn{
		a:            t.a,
		provider:     provider,
		ownProvider:  own,
		subModel:     subModel,
		contextBlock: t.a.contextBlockSnapshot(),
		history: []llm.Message{
			{Role: llm.RoleSystem, Content: explorePrompt},
			{Role: llm.RoleUser, Content: question},
		},
		ch:       ch,
		sub:      true,
		toolDefs: t.a.exploreDefs(),
	}

	type result struct {
		answer       string
		rounds, uses int
		err          error
	}
	done := make(chan result, 1)
	go func() {
		defer close(ch)
		ans, rounds, uses, err := sub.runSub(ctx)
		done <- result{ans, rounds, uses, err}
	}()
	for ev := range ch {
		switch e := ev.(type) {
		case ToolStartEvent:
			t.emit(NoticeEvent{Level: NoticeInfo, Text: "  ↳ " + tag + ": " + describeCall(e.Call)})
		case UsageEvent: // the subagent's tokens and cost
			t.emit(e)
		case NoticeEvent: // rate-limit waits, retries
			e.Text = "  ↳ " + tag + ": " + e.Text
			t.emit(e)
		case ApprovalEvent:
			e.Req.Deny() // unreachable: sub turns never ask (see turn.ask)
		}
	}
	res := <-done

	if res.err != nil {
		if ctx.Err() != nil {
			return outcome{err: fmt.Errorf("explore: aborted by user")}
		}
		return outcome{err: fmt.Errorf("explore: %w", res.err)}
	}
	answer := strings.TrimSpace(res.answer)
	if answer == "" {
		answer = "(the explore subagent returned no answer)"
	}
	return outcome{result: fmt.Sprintf("%s\n\n(explore subagent: %d tool calls in %d rounds; its tool output is not in your context — read files yourself before editing them)", answer, res.uses, res.rounds)}
}

// subagentProvider picks the client for a subagent: the configured
// subagent client, else the turn's own. A broken subagent configuration is
// reported once per turn and falls back to the turn's client.
func (t *turn) subagentProvider() (p llm.Provider, own bool) {
	sc := t.a.subagentClient()
	if sc.err != nil {
		if t.subErrShown.CompareAndSwap(false, true) {
			t.emit(NoticeEvent{Level: NoticeWarn, Text: "Subagent config: " + sc.err.Error() + "; using the main model."})
		}
		return t.provider, false
	}
	if sc.provider == nil {
		return t.provider, false
	}
	return sc.provider, true
}

// runSub is the subagent loop: like run, but it returns the final text
// instead of emitting a DoneEvent, and forces an answer at the round limit.
func (t *turn) runSub(ctx context.Context) (answer string, rounds, uses int, err error) {
	maxRounds, limitMsg := exploreMaxRounds, exploreLimitMsg
	if t.maxRounds > 0 {
		maxRounds, limitMsg = t.maxRounds, t.limitMsg
	}
	for round := 0; ; round++ {
		final := round >= maxRounds
		if final {
			t.toolDefs = []llm.Tool{} // no tools: the model must answer
			t.history = append(t.history, llm.Message{Role: llm.RoleUser, Content: limitMsg})
		}
		text, _, calls, err := t.stream(ctx)
		if err != nil {
			return "", round, uses, err
		}
		if len(calls) == 0 || final {
			return text, round, uses, nil
		}
		t.appendMsg(llm.Message{Role: llm.RoleAssistant, Content: text, ToolCalls: calls})
		uses += len(calls)
		if stop := t.runCalls(ctx, calls); stop {
			return "", round + 1, uses, ctx.Err()
		}
	}
}

func describeCall(c llm.ToolCall) string { return DescribeCall(c) }

// DescribeCall is a one-line summary of a tool call for progress output.
func DescribeCall(c llm.ToolCall) string {
	arg := ""
	for _, k := range []string{"command", "path", "pattern", "glob", "dir", "query", "url", "question", "id"} {
		if v, ok := c.Args[k].(string); ok && v != "" {
			arg = v
			break
		}
	}
	if len(arg) > 80 {
		arg = tools.TruncateUTF8(arg, 77) + "…"
	}
	if arg == "" {
		return c.Name
	}
	return c.Name + " " + arg
}
