# AGENTS.md — aig (Sagittarius A*)

Instructions for AI agents (aig itself, Claude Code, Codex, …) working on this repository.
`PROJECT_STATUS.md` has the change history; `roadmap.md` has what is planned.

## Commands
- Build: `make build` (or `go build ./...`)
- Test: `make test` (`go test -race ./...`). Tests that touch the summary cache must set `XDG_CACHE_HOME`.
- Vet / format: `make vet`, `make fmt`
- The project checks in `.aig/config.json` (build, vet, test) are the definition of done.

## Architecture
- **`internal/agent/`**: the agent loop, independent of any UI. `Agent.Run(ctx, history)` returns an event channel (`StreamStartEvent`, `TokenEvent`, `MessageEvent`, `ToolStartEvent`, `ToolResultEvent`, `ApprovalEvent`, `NoticeEvent`, final `DoneEvent`). Approval policy lives in `execute.go`; loop breakers and "every tool_call gets a result" in `agent.go`.
- **`internal/tools/`**: native tool definitions and implementations (read/search/find/edit/multi_edit/write/run/web), edit matching (`edits.go`), post-edit checks (`checks.go`), risk levels (`risk.go`).
- **`internal/tui/`**: Bubble Tea front-end. `turn.go` maps agent events to display and answers `ApprovalRequest`s; `model.go` holds state, slash commands, layout; `providers.go` provider/model switching.
- **`internal/prompt/`**: environment block + instruction files (AGENTS.md…), project checks and repo map sections appended to the system prompt.
- **`internal/repomap/`**: repository map (definitions + reference ranking + token budget). `Build` → `Map.Render(Options)`. Used by the `repo_map` tool and by `startRepoMap` in `cmd/aig/main.go`.
- **`internal/summary/`**: `/summarize` index. `Scan` builds a `Plan` (cost preview); `Plan.Run` summarizes files, then folders deepest-first, then the project; `Index.Lookup` serves `project_overview`. The store is `os.UserCacheDir()/aig/index/<base>-<sha12>/`.
- **`internal/workspace/`**: `ListFiles` (git ls-files or a walk that skips ignored dirs), `IsIgnoredDir`, workspace containment checks.
- **`internal/llm/`**: providers (Gemini, OpenAI-compatible DeepSeek/NIM), history pruning, `ThinkSplitter` for inline `<think>` reasoning.
- **`internal/sandbox/`**: command execution (process groups, output caps, askpass sudo, stdin wiring).
- **`internal/checkpoint/`**: workspace checkpoints (git snapshot commits under `refs/aig/checkpoints/<session>/`, or an in-memory journal outside git) backing `/undo`, `/redo`, `/diff`.
- **`internal/remote/`**: remote control. `relay.go` (`aig relay`: phone page from `web/`, `/ws/host`, `/ws/client`, per-session state replayed on attach), `host.go` (desktop link, reconnects), `proto.go` (`Frame`). The TUI side is `tui/remote.go`.
- **`internal/mcp/`**, **`internal/config/`**, **`internal/session/`**: MCP host, configuration, persistence. Session search is `session.Index` (name + user/assistant messages), used by the `/history` picker (`tui/sessions.go`) and `aig --list-sessions` (`cmd/aig/sessions.go`).

## Rules & quirks
- **Reasoning Prefix (`\x00`)**: Providers prefix native reasoning tokens with a null byte; `agent.stream` turns them into `TokenEvent{Reasoning: true}`. Keep the prefix in providers.
- **MCP Server Graces**: When adding or managing MCP servers, ensure `Registry.Shutdown()` is called *before* `Manager.Shutdown()` to drain pending requests safely before closing the pipes.
- **History ownership**: during a turn the agent owns the conversation; the TUI appends each `MessageEvent.Msg` to `m.history` in order and must not modify history while `m.events != nil`. Type-ahead (`tui/typeahead.go`) only stores the next message in `m.queued`; `finishTurn` submits it after the turn ends.
- **Bubble Tea copies the Model by value**: keep `strings.Builder` / splitters behind pointers (`*streamState`).
- **stdin for commands**: never hand `os/exec` a non-`*os.File` reader that stays open — use `sandbox.ExecuteWithStdin`, which wires an OS pipe (`attachStdin`).
- **Checkpoints**: `agent.turn.ensureCheckpoint` runs once per turn right before the first mutation (after approval). Any new mutating tool must call it. Git snapshots must never touch the user's index: always use `GIT_INDEX_FILE` with a temp copy (`gitRepo.tempIndex`).
- **Plan mode** is snapshotted per turn (`turn.planMode`); it filters tool definitions to read/network risk and denies everything else in `execute`.
- **Layout is measured, not hard-coded** (`layout.go`): `recalculateDimensions` runs after every update and sizes the viewport from the rendered header/status/input heights; `View` clamps the frame to the terminal height. Render input-area boxes with `m.activeBox`/`m.idleBox` (fixed width) and conversation rules with `m.convDivider()` (viewport width, which is one column narrower for the scrollbar). A frame taller than the terminal causes duplicated lines.
- **Viewport text hygiene** (`tui/sanitize.go`): untrusted text (file contents, diffs, command output, tool args, reasoning) goes through `cleanText` before styling, and bordered blocks are rendered with `m.block(style, s)` so they never exceed the viewport width. Content reaches the viewport only via `setViewportContent`/`fitContent` (no `\r`, no tabs, no line wider than the viewport). Avoid emoji with variation selectors (U+FE0F); terminals disagree on their width, Windows especially.
- **Themes** (`tui/styles.go`): colors and package-level styles are (re)built by `setPalette`; never capture a color in a long-lived value without refreshing it in `Model.setTheme`. New help entries go in `helpEntries` (`tui/help.go`), the only help list.
- **Context budget** (`agent/context.go`): `budget` holds the window (`SetContextWindow`, called by the TUI in `startTurn`, or `Options.MaxContextTokens` in tests) and a calibration factor (real/estimated tokens). `turn.fitContext` runs before every request: compaction at `compactAt`, then `PruneHistory` as a hard backstop.
  - Compaction emits `HistoryEvent`; front-ends must replace their history with it.
  - `turn.tailNote` (plan mode) is appended per request and never stored.
  - `shrinkOutput` stores tool results over 16 KB in `Agent.outputs` for `read_output`.
  - Cost: `llm.PriceFor(model, fc.Prices)` + `Price.Cost(usage)` per request (TUI `turnStats`, headless `cost_usd`). Add a model to the built-in table in `llm/pricing.go` only with a checked list price (update the "Checked" date); an unknown model must show no cost, never a guess.
  - Providers report usage only via `llm.ReportUsage(ctx, …)`; the OpenAI stream keeps reading after `finish_reason=tool_calls` to get the usage chunk.
- **Explore subagent** (`agent/explore.go`): a nested `turn` with `sub: true` and its own `toolDefs`. It shares the provider and the context block (without the plan directive). `turn.ask` refuses when `sub` is set, and `execute` lets sub turns use only `RiskRead` tools inside the workspace. Its events go to a private channel: `ToolStartEvent` becomes a `NoticeEvent`, everything else is dropped. A new tool with `RiskRead` becomes available to subagents automatically, so keep `RiskRead` for side-effect-free tools.
- **Summary cache keys** include `promptVersion`: bump it when the summary prompts change. A folder's key hashes its children's summaries, not their contents. Tests must set `XDG_CACHE_HOME`, or they write to the real cache.
- **Repo map ranking**: Go reference keys are scoped (`pkg.Name`, bare names in the package, `.Method`); non-Go names count referencing files and are discounted when generic. Change scores in `rank` and check the result on a real repo, because the unit tests only pin the relative order.
- **Project checks**: `.aig/config.json` → `config.LoadProjectConfig` (keeps the JSON key order) → `tools.ProjectChecks` on `agent.Options`. `run_checks` is offered only when checks exist, it is RiskExec (so plan mode blocks it), and `agent.runChecks` asks once for all checks. `sandbox.Options.MaxTimeout` raises the 120 s command ceiling for it.
- **Permission modes** live in `agent.Mode` (+ `PlanMode`); the policy is in `agent/execute.go`. Shift+Tab also works during a turn (`tui/modeswitch.go`): stricter modes apply at once, more permissive ones after `modeSettle` without another press, and plan mode is left out of the mid-turn cycle (it is snapshotted per turn). Destructive command patterns: `tools.DangerousCommand` (regexes plus `riskyRecursiveRm`; add a case to `TestDangerousCommand` for each new pattern, safe and dangerous). In auto mode, sudo that would reuse the cached password still asks.
- **Remote control** (`tui/remote.go`): the TUI owns the session; `syncRemote` runs after every `Update` and sends only what changed (history items by prefix hash, throttled live text, status, approval, notices). `loadHistory` marks the history dirty. On (re)connection, or after `Host.NeedResync`, everything is resent. Phone input goes through the same paths as keys (`m.answer`, Enter on the textarea, `m.queued` while a turn runs). Phone slash commands are limited to `remoteCommands`. The relay and host never log frame contents (sudo passwords pass through). The phone page builds the DOM with text nodes only, never `innerHTML`; keep the CSP (`script-src 'self'`) working.
- **Private network**: `web_fetch` to loopback/private/link-local/CGNAT/`.local`/`.ts.net` targets always asks (`tools.PrivateURL`); only an approved call gets `tools.WithPrivateNetwork(ctx)`, and `guardedClient` refuses redirects into private addresses otherwise. New HTTP tools should use `guardedClient` and `http.NewRequestWithContext`.
- **`tools.Execute(ctx, call)`**: pass the turn's ctx so Ctrl+C cancels network and search tools.
- **Provider retries** (`agent.stream`): transient errors (`llm.IsRetryable`) are retried up to `maxStreamRetries` times, only while nothing has streamed and no tool calls came back. Tests shorten `retryDelay`.
- **Loop breakers** are per turn (state on `agent.turn`), so they reset automatically for each user message.
- **Every tool_call needs a result**: Any path that stops a tool batch early (loop breaker, user abort, denial, cancelled write/sudo) MUST append a tool message for each unanswered call (`turn.answer` / `SkippedToolResults` in `internal/agent/agent.go`). OpenAI-compatible APIs return HTTP 400 otherwise.
- **Gemini system messages**: Only the first `RoleSystem` message becomes Gemini's system instruction; later ones are sent as `[system note]` user text (`buildGeminiContents`). Don't reintroduce "last one wins".
- **MCP names**: MCP tools are exposed as `mcp__<server>__<tool>` (`mcp.ExposedName`); the registry maps back to the original name for `tools/call`.
- **Tool approvals**: `run_command`, writes, MCP tools (unless `trusted`), `web_fetch`, and filesystem reads outside `workspaceRoot` require confirmation unless the permission mode allows them (see `agent/execute.go`). New sensitive tools ask through `turn.ask(ctx, newRequest(...))`. Set `ApprovalRequest.Allowable` only where "always allow this tool" is safe (MCP tools, public `web_fetch`); `Agent.AllowTool` is reset on `/new` and `/load`. The TUI answers write/tool approvals with single keys (`tui/approval.go`: y/Enter, n/Esc, a).
- **Sudo**: Prefer the askpass path (`sandbox.AskpassHelper`). Never write to an `io.Pipe` synchronously — writes block until read (`runCommand` writes the password from a goroutine).
- **Goroutines in tea.Cmds** must use snapshotted values, never read the live `Model`.
- **Context block**: `prompt.BuildContextBlock` (env + instruction files) is computed once at startup in `main.go` and appended to the first system message of the outgoing copy only (`agent.WithContextBlock`). Keep it stable within a session (prompt caching); don't put per-request data (timestamps, git dirty state) in it.
- **read_file line numbers**: output is `%6d\t` prefixed. `applyEdit` strips accidentally copied prefixes; keep both in sync if the format changes.
- **Write tools**: `write_file`, `edit_file`, `multi_edit` all go through `stateConfirmingWrite`; `PostEditCheck` runs in the commit goroutine.
- **Dynamic Context Injection**: Dynamic system instructions (like the PAR loop directive) should only be injected into the *outgoing* history array during streaming, keeping the session database/history clean.
