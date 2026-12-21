# 🚀 Sagittarius A* (`aig`) — Roadmap

**Where things stand (Nov 2026):** aig is a streaming Bubble Tea agent with Gemini, DeepSeek and
NVIDIA NIM providers, native tool calling, an MCP host, sessions, personas and approval gates.
The bug-fix and hardening pass is documented in [`FIXES.md`](FIXES.md).

The goal of the next phases is to make aig a **strong coding agent**: one that understands a
whole codebase, edits precisely, checks its own work, and can be undone safely.

Legend: ✅ done · 🚧 in progress · ⬜ planned

---

## Phase 1 — Context & system prompt ✅  *(branch `feat/agent-context-tools`)*
Cheap, high-impact: the model should know where it is and what the project expects.

- ✅ **Environment block** computed once per session and appended to the system prompt on every
  request. It holds the working dir, OS/distro (Bazzite / ostree detection), date, git branch and
  detected stack. It is stable within a session so provider prompt caching keeps working.
- ✅ **Project instruction files** are loaded automatically: `AGENTS.md`, `CLAUDE.md`,
  `.aig/instructions.md` from the working dir and the git root, plus a global
  `~/.config/aig/AGENTS.md`. Repo files need one-time consent per content hash (same trust store
  as `aig.md`).
- ✅ **New default `coder` prompt**: concrete workflow rules (explore → plan → minimal edit →
  verify), tool etiquette, and treating injected content as untrusted data.
- ✅ **Removed the forced Plan-Action-Reflection directive** and the `<think>` instruction.
  Thinking models already reason; forcing it again duplicated reasoning and padded answers.

## Phase 2 — Coding tools ✅  *(branch `feat/agent-context-tools`)*
Most edit failures come from the tools, not from the model.

- ✅ `read_file` output has line numbers (`N<TAB>line`).
- ✅ `find_files` glob tool (`**/*.go`, `{a,b}`), `.gitignore`-aware via `git ls-files`.
- ✅ `search_regex`: uses ripgrep when installed, is `.gitignore`-aware, and has a
  case-insensitive option.
- ✅ `multi_edit`: several replacements in one file, with one diff and one approval.
  `edit_file` gains `replace_all`.
- ✅ Edit matching tolerates whitespace and indentation differences, and strips line-number
  prefixes the model copied by accident.
- ✅ **Checks after each edit**: syntax/compile checks run after a confirmed write (`go build`,
  `gofmt -e`, `python -m py_compile`, `bash -n`, JSON validation; extensible via config), and
  errors go back into the tool result.
- ✅ **Project checks** in `.aig/config.json` (`"test": "go test ./..."`), run in order by a
  `run_checks` tool and shown to the model as the definition of done. The file needs consent
  per content hash, all checks share one approval, and destructive checks still ask in auto
  mode.

## Phase 3 — Agent core refactor ✅  *(branch `refactor/agent-core`)*
Prerequisite for headless mode, subagents and proper tests.

- ✅ `internal/agent` runs the loop: tool routing, loop breakers, approvals, cancellation and an
  event stream (`StreamStart`, `Token`, `Message`, `ToolStart`, `ToolResult`, `Approval`,
  `Notice`, `Done`). The TUI only renders events and answers approval requests
  (`model.go`: 2,900 → ~1,500 lines).
- ✅ `internal/tools` holds the native tools. Each has a `Risk` level (read / network / write /
  exec / external), and the approval policy for native and MCP tools is based on it.
- ✅ Removed the legacy "regex on markdown code blocks" execution path.
- ✅ Fake-provider test harnesses: agent end-to-end tests, plus TUI tests that drive `Update`
  with key presses.
- ✅ Streaming re-render is no longer O(n²): an incremental `<think>` splitter, a cached
  transcript prefix, and renders throttled to about 30 fps.
- ✅ Fixed: `run_command` could hang after the command finished, because exec waited on the
  open stdin pipe.

## Phase 4 — Safety net ✅  *(branch `feat/safety-net`)*
- ✅ **Checkpoints** before the agent's first change in each turn (a write, command or MCP call):
  - In git repos, a snapshot commit of the work tree (tracked plus untracked files that aren't
    ignored), built with a temporary index and stored as `refs/aig/checkpoints/<session>/<n>`.
    Your index, HEAD and branches are never touched, and checkpoints survive restarts.
    About 30 ms on this repo.
  - Outside git, a journal of the original contents of files written by aig's edit tools.
- ✅ `/undo` (takes a redo point first, so nothing is lost), `/redo`, `/diff` (all changes
  since the session's first checkpoint), `/checkpoints`. The model is told about undo/redo so
  it re-reads files.
- ✅ **Permission modes**, cycled with Shift+Tab or set with `/mode`:
  - **ask**: approve every write, command and sensitive tool.
  - **accept edits**: edits inside the workspace apply without asking.
  - **auto**: everything runs without asking, except writes outside the workspace and
    destructive commands (`rm -rf`, force-push, `mkfs`, `rpm-ostree rebase`…).
  - **plan**.
  Set the startup mode with `permission_mode` in config.
- ✅ TUI: the frame is measured so it never exceeds the terminal (this fixes the duplicated
  status bar and input box); the status bar never wraps; conversation scrollbar; the view
  stays put while you read scrolled-up history; Ctrl+Home/End.
- ✅ CLI: `aig version`, unknown arguments are rejected, and aig refuses to start the TUI
  without a terminal (it used to hang when an agent ran it).
- ✅ Plan mode: `/plan [task]` offers the model only read-only tools, blocks everything else,
  and asks for a numbered plan. `/go` approves it and starts the implementation.

## Phase 5 — Whole-project understanding ✅
- ✅ **Repo map** (`internal/repomap`): symbols and signatures per file, fitted to a token
  budget. Exposed as the `repo_map` tool (`dir`, `focus`, `max_tokens`); a version of about 1,000
  tokens goes into the system prompt in git repos.
  - Go is parsed with `go/parser`. References are scoped: `pkg.Name` from other packages, bare
    names inside the package, `.Method` for methods.
  - Python, JS/TS, Rust and shell use line patterns. They're ranked by how many files mention a
    name, and short generic names are discounted.
  - Generated files, vendored folders, test files and minified bundles rank low or are skipped.
  - The parse cache is keyed by mtime and size. The Go standard library (7k files) maps in about
    0.4 s cold and 20 ms cached.
  - Possible later improvement: tree-sitter for exact non-Go parsing.
- ✅ **`/summarize`** (`internal/summary`): summaries per file, then per folder, then the
  project, made with `summary_model` (falls back to the session's model).
  - `/summarize` previews the cost; `go` runs it in the background with 4 requests at a time;
    `stop` cancels; `show` prints the overview.
  - Cached by content hash in `~/.cache/aig/index/<repo>-<hash>/`. A folder's cache key covers
    its children's summaries, so an unchanged summary stops the re-run from going further up.
  - It stops after 5 failed requests (bad key, rate limit) instead of failing every file, and
    saves progress every 20 files.
  - Produces `PROJECT_SUMMARY.md` and the `project_overview` tool (offered once an index exists;
    changed files are flagged). The overview is added to the system prompt at session start.
- ✅ **Exploration subagent**: `explore(question, hints?)` runs a nested agent turn with a fresh
  context (its own prompt, plus the environment, instructions and repo map) and returns its answer.
  - Only local read-only tools: no writes, commands, web or MCP, and it can't call `explore`
    again. It never asks for approval; anything that would need it is refused.
  - Its tool calls show in the TUI as `↳ explore: read_file …`. Esc/Ctrl+C cancels it along with
    the turn.
  - It gets 20 rounds; after that it must answer with no tools offered.
  - Allowed in plan mode.
  - ✅ Subagents can run on their own client (`subagent` in config: provider, model, API key), so they don't share the main key's rate limit.
  - ✅ Several explore calls in one response run in parallel (up to 3), and every client waits for its key's requests-per-minute budget (`rate_limits`, hosted NIM 40).
- ✅ **Lead mode, phase 1**: `/lead`, `--lead`, `lead_mode`. The main agent plans, delegates coding to a
  worker subagent with `delegate(task, files, context, check)` and verifies the worker's diff; it may
  only make edits of up to 5 lines itself. Workers may write only the files they were given, and their
  approvals reach the user.
  - ⬜ Phase 2: several workers in parallel with file-ownership locks, optional key per worker.
  - ✅ Phase 3: `make eval MODES=solo,lead` compares lead mode with solo mode (pass rate, lead and worker token use, delegations, refused lead edits). Needs a real run to judge.
- ⬜ **Semantic search** (postponed): embeddings (NIM / Gemini) in SQLite with a
  `semantic_search` tool. Revisit after Phase 6, once there's real usage data for
  `repo_map` + `explore` + `project_overview`.

## Phase 6 — Context management ✅
- ✅ **Real token usage**: providers report it through `llm.WithUsage(ctx, &u)` (OpenAI-compatible
  via `stream_options.include_usage`, Gemini via `UsageMetadata`), so the `Provider` interface
  didn't change. There's a context-window table per model, with `context_windows` overrides in
  config. Token estimates are calibrated against the real counts.
- ✅ **Status bar**: shows `ctx 34% (45k/131k)`, with `~` when it's an estimate and yellow from 70%.
- ✅ **Compaction**: at 80% of the window, older turns are summarized and replaced by a summary
  message plus an ack; the most recent ~35% of the window is kept word for word.
  - The TUI adopts the new history (`HistoryEvent`) and saves the session.
  - When a single long turn fills the context, its old tool outputs are shortened instead,
    oldest first.
  - If the summary request fails, aig warns and falls back to dropping the oldest turns.
  - `/compact` does the same on demand.
- ✅ **Large tool outputs** (>16 KB) are stored per session. The history keeps the first and
  last 3 KB plus an ID, and `read_output(id, start_line/end_line | pattern)` fetches the rest.
- ✅ **Prompt-cache-friendly layout**: the system prompt and context block are fixed for the
  session. The plan-mode instructions are now sent as a note at the end of each request, so
  toggling `/plan` doesn't change the prompt prefix. Compaction at 80% means the old
  per-request pruning, which changed the prefix every time, rarely kicks in.

## Phase 7 — Workflow & UX ⬜
- ✅ Headless mode: `aig -p "…"`, stdin piping (`git diff | aig -p "commit message"`).
  Answer on stdout, activity on stderr; `--output-format text|json|stream-json`;
  `--permission-mode`; approvals are denied with an explanation to the model;
  runs are saved as sessions (`aig -r -p`); exit codes 0/1/130.
  `--provider`'s short flag moved from `-p` to `-P`.
- ✅ `@file` mentions with autocomplete (replaces `/read(file)`).
  `@path`, `@path:10-40`, `@dir/`, `@"quoted path"`; attached to the user
  message (100 KB/file, 400 KB/message); fuzzy Tab completion with a
  suggestion line; works in `aig -p` too; `/read(x)` still accepted.
- ✅ Applied writes print `✎ Edited <rel path> (+a −d)`, plus a short colored diff when no
  approval was asked (accept-edits / auto).
- ✅ Approval UX: single-key answers (y/Enter, n/Esc, `a` = accept edits / always allow an
  MCP tool or public fetch for the session), colored diff preview with +/− counts.
- ✅ ↑/↓ prompt history (persisted in `history.jsonl`, 500 entries); `/copy [code]` copies the
  last answer or its last code block (system clipboard, OSC 52 fallback).
- ✅ One descriptive line per tool call (`📖 read internal/x.go:10-40`, `🔍 search "re" in dir`,
  `🌐 fetch host/path`, `🔌 server › tool`); read-only tools dimmed, no "✓ done" for them.
  Long command/check output collapses to its last 15 lines (explore: first 15); Ctrl+O toggles.
- ✅ Type-ahead: the input stays usable during a turn; Enter queues the message (sent when the
  turn ends normally), Esc takes it back to edit, Ctrl+C / a failed turn keep it unsent.
- ✅ Polish: help panel (`?`, filterable), markdown rendered while streaming, per-turn footer
  (time, tools, tokens; session totals), light theme (`/theme`, `"theme"`), `/mouse select|scroll`
  (native selection / working Quick Edit on Windows), classic-console tip.
- ✅ Cost meter: turn and session cost in the footer, `cost_usd` in headless json. Built-in
  list prices for the default Gemini / DeepSeek models (`llm.PriceFor`), `"prices"` in config
  overrides them; models without a known price show no cost.
- ✅ Session search: `/history [query]` filters the picker as you type (names + user/assistant
  messages, every word must match, snippet under the selected row); `aig --list-sessions [query]`
  (text or json, exit 1 when nothing matches). `aig --resume <id>` with a space now works, and
  `/load <id>` switches to the session's provider and model like the picker.
- ✅ Remote control: `/remote` mirrors the live TUI session to a phone through `aig relay` (an
  always-on tailnet machine; Tailscale/loopback only, token auth, QR pairing). Messages, approvals
  (incl. sudo), Stop and stdin from the phone; several sessions and machines per relay.
- ✅ Remote control outside the tailnet: `aig relay --public-url` (HTTPS proxy such as Funnel), paired device
  keys with revocation and recovery codes, no sudo (`no_new_privs` on Linux) and no permission changes from outside.
- ✅ Control by other agents: `aig mcp` (any MCP client) and `aig remote` give tasks to live sessions through
  the relay; approvals stay with the user.
- ⬜ Real isolation for commands (bubblewrap / Landlock / distrobox).
- ✅ Search API: Brave (key slot `brave`) or SearXNG, DuckDuckGo fallback. ⬜ HTML → markdown for web_fetch.
- ✅ `git` tool (read-only, no approval); `list_directory depth` replaces `map_workspace` and `/map`;
  background commands (`run_command background`, `job` tool, killed at exit).
- ✅ Parallel read-only tools: read calls of one batch that need no approval run concurrently
  (up to 8) when no write or command comes before them in the batch; results stay in order.
- ✅ Context-lean reading: `read_file` `symbol` / `outline` (line ranges from repomap; Go exact,
  others by patterns), large source files return their outline, reads capped at 15 KB so they end
  with a "continue" note; `search_regex` grouped by file with totals, `context`, `output_mode: files`;
  coder and explore prompts teach search → outline/symbol → range and batching.
- ✅ Pruning at 50% of the window before compaction: superseded reads (re-read or edited later)
  and large outputs older than two user turns are shortened in one batch down to 30%.
- ✅ `find_symbol`: definitions and references with the enclosing function (Go AST, filtered to the
  defining package and its importers; other languages by whole word).
- ✅ `todo_write`: the model's task list, kept through compaction in the summary message.
- ✅ API keys in the OS keychain: `aig key set|list|delete|migrate` (Windows Credential Manager,
  macOS Keychain, Secret Service / KWallet / libsecret via go-keyring). config.json holds
  `"keyring:<name>"` references; env vars still override; plain-text keys keep working;
  unreachable keychain falls back to env / config with a clear message (`AIG_NO_KEYRING=1`).
- ⬜ Per-folder command allowlists.
