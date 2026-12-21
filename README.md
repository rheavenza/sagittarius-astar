# Sagittarius A\* — `aig`

> A cross-platform, terminal-based AI agent written in Go.

```
  ✦ aig — Sagittarius A*
  terminal AI agent  ·  type /help for commands
  ──────────────────────────────────────────────
  You
  why does `make test` fail?

  aig
  ⚡ run_command: make test
  ✓ Tool run_command done
  ⚙ Tool: read_file
  ✏️  edit_file: internal/config/config.go
  Diff preview: …
  💾 Write to internal/config/config.go? (y/Esc)
```

---

## Features

### Core Capabilities
- 🤖 **Multi-Provider & Model Integration** — Support for Google Gemini (official Go SDK, including `gemini-2.5-flash` (default), `gemini-2.5-pro`, etc.), DeepSeek (OpenAI-compatible, including `deepseek-v4-flash`, `deepseek-v4-pro`, etc.), and **NVIDIA NIM** (hosted at build.nvidia.com or self-hosted; any model in the catalog, browsable live with `/models`). Switch providers and models on-the-fly inside the active session.
- 🔌 **Model Context Protocol (MCP) Host** — Dynamic host architecture supporting any stdio transport MCP server. Discovers schemas via `tools/list` on startup, translates them dynamically into LLM function declarations, and runs RPC tool calls asynchronously.
- 🧠 **Interleaved Reasoning & PAR Loops** — Renders model thinking phases in real-time under a separate, styled deliberating section (Catppuccin subtext, left border, status badge). Dynamically enforces a **Plan-Action-Reflection (PAR)** directive when tools are active to optimize tool-calling ergonomics.
- ⚡ **Autonomous Tool-Calling Agent Loop** — Runs multi-turn tool loops sequentially to resolve complex tasks (e.g., read file, search, write/edit file, run test command, repeat).
- 🌊 **Real-time Streaming TUI** — Built on Bubble Tea and Bubbles, featuring live token streaming, interactive spinners, and status bar updates.
- 🎨 **Premium Aesthetics** — Custom Catppuccin Mocha themed UI, rounded borders, and dynamic status bars highlighting current state, active model, persona, and auto-approve mode status.
- 📝 **Live Markdown Rendering** — Renders markdown responses on-the-fly using Glamour with automatic dark/light theme detection.
- 🖥️ **Cross-Platform** — Native shell/sandbox support for Linux (bash/sh) and Windows (PowerShell) execution.

### Integrated Agent Tools
The agent can autonomously invoke these tools:
- 📂 **File Utilities**:
  - `read_file` — Reads small files whole, a line range (`start_line`/`end_line`), one definition (`symbol`, e.g. `Agent.Run`) or a file's outline (`outline`). A large source file read without a range returns its outline; reads stop at 15 KB on a line boundary.
  - `write_file` — Overwrites or creates new files (prompts user with a unified diff preview).
  - `edit_file` — Surgery-grade text replacements using exact old/new snippets (verifies single-match uniqueness and displays a diff).
  - `list_directory` — Lists entries with file sizes (like `ls`), or with `depth` 2-6 an indented, `.gitignore`-aware tree.
  - `git` — Read-only git (status, diff, log, show, blame) without approval.
- 🔍 **Search & Mapping**:
  - `search_regex` — Runs recursive regex matching across files (similar to `grep -rn`), grouped by file with totals, optional context lines, or just the matching files with counts (`output_mode: files`).
- 🌐 **Web Scraper & Search**:
  - `web_search` — DuckDuckGo query search returning titles, snippets, and source links.
  - `web_fetch` — Fetches raw HTML page text, preserves code blocks, strips noise (scripts, CSS, headers, footers), and formats content for documentation reference.

### Safety & Command Sandboxing
- 🛡️ **Interactive Gating**: Full confirmation dialogs for file mutations (`write_file`, `edit_file`) showing unified diffs.
- ⚡ **Auto-Approve Mode**: Enable auto-approve (`/approve-tools on` or CLI flag) to execute commands (`run_command`), MCP tools, `web_fetch` and out-of-workspace reads without confirmation prompts (fetches to local or private addresses and sudo with a cached password still ask). Without it, reads inside the working directory run freely; everything else asks first.
- 🔐 **Sudo via KDE dialog**: In a graphical session with `ksshaskpass` (or `$SUDO_ASKPASS`) available, `sudo` is run as `sudo -A` so the password goes through a desktop dialog and is never seen by aig.
- 🔁 **Provider retries**: A 5xx error or dropped connection is retried up to 3 times with backoff (2, 4, 8 s), as long as nothing has streamed yet. A rate limit (429) is retried up to 6 times over about 3 minutes (5, 10, 20, 40, 60, 60 s), long enough for NIM's per-minute budget to refill even when something else spent it. Client errors (bad key, unknown model) fail right away.
- 🔄 **Loop Breaker Circuit**: Automatically intercepts and blocks infinite loops or cascading errors. If the model invokes the exact same tool with identical arguments 3 times consecutively, or experiences 3 consecutive tool failures, execution is aborted, and a warning is injected to force re-evaluation.
- 🛑 **Graceful Interrupts**: Cancel active streams or executing sandbox commands safely using `Ctrl+C` without crashing the application.

---

## Installation

### From Source

```bash
git clone github.com/clitorhea/sagittarius-astar.git
cd sagittarius-astar
go mod tidy
make build          # current OS
make build-all      # linux-amd64 + windows-amd64
./bin/aig
````

### Nix (Development Shell)

```bash
nix develop         # enters the dev shell with Go, gopls, golangci-lint
nix build           # builds the aig package (update vendorHash first)
```

---

## Configuration

`aig` resolves settings from the following sources, in order of priority:
1. CLI Flags (`--provider`, `--model`, `--persona`, etc.)
2. Environment variables (`GEMINI_API_KEY`, `DEEPSEEK_API_KEY`, `NVIDIA_API_KEY`, `NIM_BASE_URL`)
3. JSON Configuration File (`~/.config/aig/config.json`), whose API keys can live in the OS keychain (below)

On first launch, `aig` generates a default `config.json` at:
- **Linux/macOS:** `~/.config/aig/config.json`
- **Windows:** `%AppData%\aig\config.json`

### `config.json` Structure
```json
{
  "default_provider": "gemini",
  "default_model": "",
  "default_persona": "coder",
  "gemini_api_key": "YOUR_GEMINI_KEY",
  "deepseek_api_key": "YOUR_DEEPSEEK_KEY",
  "nvidia_api_key": "nvapi-...",
  "nim_base_url": "",
  "personas": {
    "reviewer": "Your own persona. Built-ins (default, sysadmin, coder) are always available; entries here override them."
  },
  "mcp_servers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/home/user/workspace"],
      "env": {
        "NODE_ENV": "production"
      },
      "trusted": false
    }
  }
}
```

### API keys in the OS keychain
`aig key` keeps API keys in the operating system's secure store instead of plain text in `config.json`: Windows Credential Manager, the macOS Keychain, or the Secret Service on Linux (GNOME Keyring, KWallet 5.97+, KeePassXC). No admin rights are needed.

```sh
aig key set nim          # prompts for the key, input hidden (or pipe it: echo $KEY | aig key set nim)
aig key set subagent     # the subagent block's own key
aig key list             # where each key comes from; shows only the last 4 characters
aig key migrate          # move every plain-text key in config.json into the keychain
aig key delete deepseek
```

- `config.json` then holds only a reference: `"nvidia_api_key": "keyring:nim"`, `"subagent": {"api_key": "keyring:subagent"}`. Names are `gemini`, `deepseek`, `nim` (or `nvidia`) and `subagent`; any other name stores a key you reference yourself as `"keyring:<name>"`.
- Order for each key: environment variable, then `config.json` (a reference or a plain-text key, which keeps working), then the keychain entry of that name when `config.json` leaves it empty.
- On Windows the entries show in Credential Manager → Windows Credentials as `aig:<name>`.
- When the keychain can't be reached (headless Linux without a Secret Service, a container), `aig key set` fails without touching `config.json`, and a `keyring:` reference fails with a message pointing at the environment variable. Plain-text keys and environment variables don't need the keychain. `AIG_NO_KEYRING=1` turns it off entirely.

### Model Context Protocol (MCP) Support
`aig` acts as a dynamic MCP host. If the optional `mcp_servers` map is configured:
1. **Subprocess Management**: Spawns configured servers as subprocesses using stdio pipes at startup.
2. **Dynamic Discovery**: Automatically sends the `initialize` handshake and queries `tools/list` over the pipe.
3. **LLM Translation**: Translates discovered schemas on-the-fly to function declarations for Gemini and OpenAI/DeepSeek models.
4. **Asynchronous Execution**: Dispatches requested tools in non-blocking Bubble Tea commands with `Ctrl+C` interrupt support.
5. **Namespacing & approval**: Tools are exposed as `mcp__<server>__<tool>` so they never shadow built-ins. Each call asks for confirmation unless the server has `"trusted": true` or `/approve-tools on` is active.
6. **Fault isolation**: A server that fails to start or to answer discovery is skipped; its stderr is written to the aig log.

### Safety net: checkpoints, undo, plan mode
- Before the agent's first change in a turn (a file write, command or MCP call), aig saves a **checkpoint**:
  - In a git repo, it snapshots the whole working tree, tracked and untracked files that aren't ignored, into hidden refs `refs/aig/checkpoints/<session>/…`. Your index, HEAD and branches are never touched, and checkpoints survive restarts.
  - Outside git, it keeps the original contents of the files written by aig's edit tools. Changes made by shell commands can't be undone there.
- `/undo` restores the state before the last agent turn and saves a redo point first. `/redo` re-applies it. Repeated `/undo` walks further back.
- `/diff` shows everything that changed since the session's first checkpoint. `/checkpoints` lists them.
- **Permission modes**: press **Shift+Tab** to cycle, or use `/mode <ask|edits|auto|plan>`. The current mode shows in the status bar.
  | Mode | File edits in workspace | Commands | MCP / web_fetch / outside reads |
  |---|---|---|---|
  | ask (default) | ask | ask | ask |
  | accept edits | auto | ask | ask |
  | auto | auto | auto, except destructive ones (`rm -rf`, `rm -r` outside the tree, `find -delete`, force-push, `git branch -D`, `mkfs`, `rpm-ostree rebase`, …) and sudo that would reuse a cached password | auto, except `web_fetch` to localhost / LAN / tailnet / metadata addresses |
  | plan | blocked | blocked | read-only tools only |

  Writes outside the workspace always ask. Set the startup mode with `"permission_mode": "accept-edits"` in config. `/approve-tools on|off` is a shortcut for `/mode auto|ask`.
- `/plan [task]` turns on **plan mode**: the agent can only read and search, then replies with a numbered plan. `/go` approves it and the agent implements it; `/plan off` leaves plan mode.
- `/lead [on|off]` turns on **lead mode** (also `--lead`, or `"lead_mode": true` in config): the agent acts as a tech lead. It investigates, splits the task, hands each piece to a coding worker with `delegate`, and verifies the result by reading the worker's diff and running the build and tests. It may still make tiny edits itself (up to 5 changed lines); larger ones are refused with a pointer to `delegate`. See [Lead mode](#lead-mode-coding-workers).
- To remove old checkpoint refs: `git for-each-ref --format='%(refname)' refs/aig/ | xargs -n1 git update-ref -d`

### Display
- `?` (empty input) or `/help` opens the help panel; type to filter, Enter inserts the command, Esc closes.
- `/theme dark|light|auto` switches colors; `"theme": "light"` in config keeps it (auto follows the terminal background).
- `/mouse select` turns off mouse reporting so the terminal selects text natively (and Quick Edit works in the classic Windows console); scroll with PgUp/PgDn. `/mouse scroll` (default) makes the wheel scroll the conversation; hold Shift to select. `"mouse": "select"` in config keeps it.
- Each turn ends with a summary line: time, tool calls, and tokens in / out (`~` = estimated).
- On Windows, use Windows Terminal: the classic console can't draw emoji (aig shows a tip when it detects it).

### Project context & instructions
On startup aig builds a context block that is appended to the system prompt of every request (never stored in the session):
- **Environment**: working dir, git root and branch, OS (with Bazzite/ostree hints), date, detected stack (`go.mod`, `package.json`, …), and useful CLI tools on PATH.
- **Instruction files**: `AGENTS.md`, `CLAUDE.md`, `.aig/instructions.md` in the working directory and the git root (each needs one-time consent, re-asked when the file changes), plus your global `~/.config/aig/AGENTS.md` (always trusted).
- **Repository map** (git repos only): the most-referenced definitions in the repo, about 1,000 tokens. It's built in the background at startup and skipped if it isn't ready within 3 s. Set the size with `"repo_map_tokens": 2048`, or turn it off with `-1`.

### Coding tools
| Tool | What it does |
|---|---|
| `read_file` | Line-numbered output (`N<TAB>line`), line ranges, `symbol` (one function/type/method with its doc comment: Go via go/parser, Python/JS/TS/Rust/shell by patterns), `outline`; a large source file without a range returns its outline; cut off at 15 KB on a line boundary |
| `find_files` | Glob search (`*.go`, `internal/**/*_test.go`, `*.{ts,tsx}`), `.gitignore`-aware |
| `search_regex` | ripgrep when installed, Go fallback; `.gitignore`-aware, skips binaries and dependency/build dirs (`node_modules`, `vendor`, `target`, …), `case_insensitive`; results grouped by file (50 lines, 8 per file, with totals), `context` (0-5 lines), `output_mode: files` (matching files with counts) |
| `edit_file` | Exact replace, `replace_all`, tolerant of whitespace/indentation differences and copied line numbers |
| `multi_edit` | Several edits to one file, applied atomically with one diff and one confirmation |
| `repo_map` | Definitions and signatures (with line numbers), grouped by file and ranked by how often they're referenced, cut to a token budget. `dir`, `focus` (paths or symbol names to rank first), `max_tokens` |
| `git` | Read-only `status`, `diff` (`staged`, `ref`, `stat`, `path`), `log`, `show`, `blame` (`start_line`/`end_line`). No approval; refs and paths can't be options; pagers, external diff drivers and fsmonitor are turned off |
| `list_directory` | `depth` 1: entries with sizes. `depth` 2-6: a `.gitignore`-aware tree, deeper directories as `name/ (N files)` (replaces `map_workspace` and `/map`) |
| `run_command` `background` | Starts a dev server, watcher or long build and returns a job id after 3 s (with early output). The `job` tool reads new output (`wait_seconds` to wait for exit), stops it, or lists jobs. Up to 8 jobs; no sudo; all are killed when aig exits |
| `web_search` | Brave Search API when a key is set (`BRAVE_API_KEY`, `aig key set brave`, or `search.brave_api_key`), else a SearXNG instance (`search.searxng_url`, JSON format enabled), else DuckDuckGo. A failing API falls back to DuckDuckGo. `search.provider` forces one |
| `find_symbol` | Where a function, method, type or variable is defined and every line that uses it, each tagged with its enclosing function (the callers). Go is matched on the syntax tree (no comments or strings); for `Type.Method` only selector uses count, and only in the defining package and files that import it. Python, JS/TS, Rust and shell by whole word. Not type-checked. `name`, `dir` |
| `todo_write` | The model's todo list for a multi-step task (pending / in progress / done). It lives in the conversation and is copied into the summary when the history is compacted, so long tasks keep their plan |
| `explore` | Hands a codebase question to a subagent that starts with a fresh context and has only local read-only tools. Only its answer comes back, so the raw tool output never enters the main context. Several explore calls in one response run in parallel (up to 3 at a time) |
| `delegate` | Lead mode only. Hands one coding task to a worker subagent with a fresh context: `task`, `files` (the only files it may create or change), `context` (pointers such as path:line and signatures) and `check` (a command it runs before reporting). Returns the worker's report, a list of its files and a diff of them sized to the context window |
| `project_overview` | Reads the `/summarize` index: the project overview and folder list, one folder, or one file. Files that changed since are flagged. Offered once an index exists |
| `run_checks` | Runs the project checks from `.aig/config.json` (only offered when some are configured) |

After each confirmed write aig runs a quick check and returns the result to the model: `go vet` on the package (or `gofmt -e`), `python3 -m py_compile`, `bash -n`, `node --check`, JSON validation. Override or extend per extension:
```json
"post_edit_checks": { ".ts": "npx tsc --noEmit -p {dir}", ".py": "off" }
```

### Context management
- **Status bar:** shows how much of the model's context window the last request used, e.g. `ctx 34% (45k/131k)`. The numbers come from the API when the provider reports them; `~` marks an estimate.
- **Windows:** context windows come from a built-in table. Override them with `"context_windows": {"moonshotai/kimi-k3": 262144}`.
- **Small windows:** reads, search results and stored tool outputs are sized to the window (one `read_file` is about 8% of it, capped at 15 KB), so an 8k model gets ~2.5 KB reads and a large file is outlined sooner. If the provider refuses a request as too long for the context, aig takes the limit from the error, prunes or compacts to it and retries once; set `context_windows` to make that limit permanent. Once the history passes 60% of the window (40% in lean mode), each request ends with a one-line note on how much is used.
- **Lean mode:** for models whose window is under 48k tokens, aig uses a shorter system prompt (for the built-in `coder` persona) and one-line tool descriptions. It leaves out `git`, `web_search`, `web_fetch`, `repo_map` and MCP tools until the model turns them on with `more_tools`, and sizes the repo map and project instructions (AGENTS.md…) to the window. That takes the fixed part of a request from about 10k tokens down to about 3–4k. Set `"lean": "on"` or `"off"` in config.json to force it; the default is `"auto"`. The startup model decides the prompt part; switching models later only resizes reads and tools.
- **Measuring it:** `make eval` runs four coding tasks headless at 8k, 16k and 32k windows and prints pass rates and token use (see [eval/README.md](eval/README.md)). `--context-window N` makes aig use an N-token window for any model, and `--lean auto|on|off` overrides the config.
- **Cost:** the footer under each turn shows its cost, and the session total, at list price, e.g. `12k in (8k cached) / 1.1k out · $0.012 · session 140k / 12k · $0.31`. A built-in table covers the default Gemini and DeepSeek models. Models without a known price show no cost. Prices change (DeepSeek also has off-peak rates), so set your own in USD per million tokens:
  ```json
  "prices": {
    "deepseek-v4-pro": { "input": 0.435, "cached_input": 0.0036, "output": 0.87 },
    "meta/llama-3.3-70b-instruct": {}
  }
  ```
  `{}` marks a model free. Optional `long_above`, `long_input`, `long_cached_input` and `long_output` set a separate price for prompts longer than `long_above` tokens.
- **Pruning:** at about 50% of the window, aig first shortens old tool output, with no extra request: an earlier `read_file` of a file that was read again with the same arguments or edited later becomes a one-line note, and large outputs from before the last two user turns are cut to a short preview (explore answers and todo lists are kept). It runs in one batch, down to about 30%, so the rewritten history stays cacheable for many requests. A ✂ notice shows the before/after size.
- **Automatic compaction:** at about 80% of the window, aig summarizes the older turns with the current model and keeps the recent ones word for word. A 📦 notice shows the before/after size.
  - If a single long turn fills the context, its older large tool outputs are shortened instead.
  - `/compact` does it on demand.
- **Large tool outputs** (over 16 KB) stay out of the conversation. The model sees the first and last 3 KB plus an ID, and fetches the rest with `read_output` (a line range or a regex).

### Project summary (`/summarize`)
- `/summarize` only previews: how many source files, how many are already cached, an estimated token count, and which model would be used.
- `/summarize go` builds the summary in the background while you keep working. A cheap model writes 2–4 sentences per file, then a paragraph per folder, then a project overview.
- Results go to `~/.cache/aig/index/<repo>-<hash>/` (`index.json`, `PROJECT_SUMMARY.md`). Nothing is written into the repo.
- Summaries are cached by content, so re-runs only pay for changed files and the folders above them. A folder whose summary came out the same doesn't trigger new requests above it.
- Skipped: tests, generated and vendored files, and non-source files. Each file sends at most 24 KB to the model.
- `/summarize stop` cancels; finished summaries are kept and `go` resumes. `/summarize show` prints the overview.
- After a run, the agent gets the `project_overview` tool, and the overview is added to the system prompt from the next session.
- Choose the model with `"summary_model": "deepseek:deepseek-v4-flash"` (`provider:model`, or just a model of the current provider). Without it, the session's model is used.

### Project checks (definition of done)
Put the project's checks in `.aig/config.json` (working directory or git root). They run in the order listed, from the directory that contains `.aig/`:
```json
{
  "checks": {
    "build": "go build ./...",
    "vet":   "go vet ./...",
    "test":  "go test ./..."
  },
  "checks_timeout_seconds": 300
}
```
- The model sees them in a *Definition of done* prompt section and gets a `run_checks` tool (`names` optional, all checks by default). It is told a change isn't finished until they pass.
- `run_checks` asks for one approval that covers every check it runs. Auto mode runs them without asking, unless a check matches a destructive pattern. Plan mode blocks it.
- The result has PASS/FAIL per check; only failing checks include output (head and tail). Each check gets 300 s by default, up to 1800 s.
- A repository can ship this file, so it needs the same one-time consent as `AGENTS.md`. To keep checks local, add `.aig/` to `.git/info/exclude`.

### NVIDIA NIM
- Provider name `nim` (alias `nvidia`). Uses the OpenAI-compatible API at `https://integrate.api.nvidia.com/v1`, or `nim_base_url` / `NIM_BASE_URL` for a self-hosted NIM (no API key needed then).
- `/model` and `/models <filter>` fetch the live model list from the endpoint, so new catalog models work without an aig update.
- Tool calling depends on the model: check its card on build.nvidia.com. Models without tool support may reject requests that include tools.
- Mid-conversation system messages are folded into user turns, since many open-model chat templates reject them.

### Lead mode (coding workers)
In lead mode the main agent never has to hold large files or long test logs: each piece of work goes to a worker that starts fresh, and only its short report and diff come back. This suits small-context models, and the lead can run on a stronger model than the workers.

- Workers are subagents, so they use the `subagent` client below (its own key and model when configured). Phase 1 runs one worker at a time.
- A worker reads files, edits only the files the lead listed in `files` (writes elsewhere are refused and it says so in its report), and runs commands in the foreground. It can't explore, delegate or start background jobs, and gets 30 rounds.
- A worker's edits to its own files and its `check` command (exactly as the lead gave it, or `run_checks`) run without asking, in every permission mode: the lead chose both, and one checkpoint covers the lead's turn, so `/undo` reverts the workers' changes too. Destructive commands still ask. Any other command a worker runs follows the permission mode (the prompt says `worker ·`). Set `"lead_workers_ask": true` to make workers ask for everything like the main agent.
- Plan mode takes precedence: with both on, the agent only plans.

### Subagents on their own key
Subagents (`explore`) use the session's client by default, so their requests count against the same rate limit (hosted NIM allows 40 requests per minute). A `subagent` block gives them their own client:

```json
"subagent": {
  "provider": "nim",
  "model": "meta/llama-3.3-70b-instruct",
  "api_key": "nvapi-..."
}
```

- Every field is optional. `provider` defaults to the session's provider. `model` defaults to the session's model on the same provider, else that provider's default model. `api_key` defaults to the provider's usual key, and `AIG_SUBAGENT_API_KEY` overrides it; `aig key set subagent` keeps it in the OS keychain instead. `base_url` (NIM only) points subagents at a self-hosted NIM.
- Setting only `api_key` (or only `AIG_SUBAGENT_API_KEY`) keeps the session's provider and model and just moves subagent traffic to the second key.
- `rpm` sets the subagent key's requests-per-minute limit, overriding `rate_limits` (below).
- `/subagent` shows what subagents will use; their tokens and cost (at their own model's price) are included in the turn footer.
- Changes are picked up at the next message. A broken block (unknown provider, missing key) shows a warning and subagents fall back to the session's client.

### Rate limits
aig keeps each API key under a requests-per-minute limit and waits for a free slot (with a "Rate limit … waiting" notice) instead of running into HTTP 429. Clients on the same key share its budget, so the main agent, subagents and `/summarize` never exceed it together.

- Hosted NIM (build.nvidia.com) defaults to 40 per minute. Other providers and self-hosted NIM have no limit unless you set one.
- Set limits per provider with `"rate_limits": {"nim": 40, "deepseek": 60}`; `0` turns a limit off.
- A 429 that still happens (for example from another program using the same key) holds that key's requests until a slot frees up, then the request is retried.

### Per-directory prompt (`./aig.md`)
If the working directory contains `aig.md`, aig asks once before using it as the system prompt, and remembers the approval (by content hash) in `~/.config/aig/trusted_prompts.json`. If the file changes, aig asks again.


---

## Usage

```bash
# Default (Gemini)
aig

# Specify provider and model
aig --provider deepseek --model deepseek-v4-pro

# NVIDIA NIM (hosted) — key from https://build.nvidia.com
export NVIDIA_API_KEY=nvapi-...
aig --provider nim --model meta/llama-3.3-70b-instruct

# Self-hosted NIM container (no key needed)
NIM_BASE_URL=http://localhost:8000/v1 aig --provider nim --model <model-id>
aig -P deepseek -m deepseek-v4-flash      # -P is --provider (-p is headless mode)

# Use a custom system prompt persona
aig --persona sysadmin
aig -s coder

# Resume the most recent session
aig -r
aig --resume

# Resume a specific conversation by ID
aig -r 20260521-170000

# Find one: sessions whose name or messages contain every word
aig --list-sessions wayland scaling
aig --list-sessions --output-format json | jq -r '.[0].id'
```

### Headless mode (`-p`)

`aig -p` runs one prompt without the TUI: the final answer goes to stdout,
tool activity and warnings to stderr, so it composes in pipes and scripts.
Piped stdin is attached to the prompt (or is the prompt, if none is given).

```bash
aig -p "where is the retry logic?"
git diff --staged | aig -p "write a commit message" | git commit -F -
aig -p --permission-mode accept-edits "fix the failing test"
aig -p --output-format json "summarize README.md" | jq -r .result
aig -p --output-format stream-json "…"   # one JSON event per line
aig -r -p "and now the tests"            # continue the latest session
```

- Nobody can approve anything, so calls that need approval in the permission
  mode are **denied** and the model is told why (destructive commands are
  still denied in `auto`). Choose the mode with `--permission-mode`.
- Untrusted `AGENTS.md` / `.aig/config.json` / `aig.md` are skipped without a
  terminal to ask; approve them once in the TUI.
- Every run is saved as a session (`aig -r` resumes it in the TUI or with `-p`).
- `--output-format json` prints one object: `result`, `is_error`, `error`,
  `session_id`, `usage` (summed over requests), `cost_usd` (list price;
  absent when the model's price is unknown), `requests`, `tool_calls`,
  `denied`, `duration_ms`. `stream-json` usage events carry `cost_usd` too;
  a subagent's events also carry `"subagent": true` (and `model` when it runs on its own client).
- Exit codes: `0` success, `1` error (provider failure, tool-round limit),
  `130` interrupted. `-q` hides tool activity and notices.

### Remote control (`/remote`)

Continue a running TUI session from your phone: the reply streams live, and you can send messages, answer approvals (commands, edits, MCP tools, sudo passwords) and press Stop. The terminal and the phone stay in sync, and either can answer.

```
aig (TUI) ──connects out──▶ aig relay (always-on machine) ◀── phone browser
```

The desktop never listens on a port. The relay passes the conversation through and keeps it in memory only; the agent, your files and API keys stay on the desktop.

1. **Relay.** On an always-on machine of your tailnet (a NAS, a phone with Termux, a Pi):
   ```bash
   aig relay              # first run creates the token; aig relay --show-token prints it
   ```
   It listens only on the machine's Tailscale addresses, or on `127.0.0.1` when tailscaled runs in userspace-networking mode (which forwards tailnet connections there). It never listens on the LAN. Use `--listen` to choose the address. For Termux, build with `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/aig`, run `termux-wake-lock`, and turn off battery optimization for Termux.
2. **Desktop.** In `config.json`:
   ```json
   "remote": { "relay": "http://rhea:7878", "token": "<aig relay --show-token>", "auto": false }
   ```
   (`$AIG_REMOTE_RELAY` / `$AIG_REMOTE_TOKEN` override it.) `"auto": true` connects every session at startup.
3. **Phone.** Run `/remote` in aig and scan the QR code once. The page remembers the token. Afterwards, open the relay's address to see every live session (several machines and terminals are fine).

| Command | Description |
|---|---|
| `/remote` | Connect and show the pairing QR code |
| `/remote on` / `off` | Connect without the QR code / disconnect |
| `/remote qr` | Show the pairing QR code again |
| `/remote pair` | Pair one phone for use outside the tailnet (see below) |

From the phone you can send messages (queued while a turn runs) and `/new`, `/clear`, `/compact`, `/plan`, `/go`, `/lead`, `/undo`, `/redo`, `/mode …` and `/model <id>`. Other commands only work in the terminal. Anyone with the token controls your sessions, sudo included. Keep it private: the QR code contains it, and `aig relay` writes it to `relay_token` with mode 0600.

#### Outside the tailnet

The relay can also be reached over the internet, by phones and computers without Tailscale. On the relay machine:

```bash
tailscale funnel status                     # which of 443, 8443 and 10000 are free?
tailscale funnel --bg --https=8443 7879     # public HTTPS → the relay's public port, on loopback
aig relay --public-url https://<relay host>.<tailnet>.ts.net:8443
```

Funnel only has those three ports, and turning it on for a port replaces what was served there. Give the relay a port of its own: pages on the same host and port could use a paired phone's key.

Any HTTPS proxy that forwards WebSockets to `127.0.0.1:7879` works, but one that ends TLS elsewhere (Cloudflare Tunnel, for example) can read the traffic. Funnel ends it on the relay machine. Never expose the private port, 7878.

- **Phones** are paired one by one: run `/remote pair` on a computer in the tailnet, or `aig relay pair` on the relay, and scan the code (it works once, for 10 minutes). The phone creates a key its browser can't export. The relay token opens nothing from outside. `aig relay devices` lists paired phones, `aig relay revoke <id>` disconnects one, and a phone unused for 90 days must pair again.
- **Recovery codes** pair a phone when you can't reach a computer, for example after clearing the browser's data. `aig relay recovery` prints five; keep them in a password manager. Open the relay's public address and enter one. Each works once, and making new ones cancels the old.
- **Computers** outside the tailnet use the `https://` address as `"relay"` in `config.json`, with the same token. Plain `http://` is refused outside private networks.
- **No sudo.** A turn started or approved from outside can't use sudo, or the cached sudo password, until you send a message from the terminal or the tailnet. On Linux its commands run with `no_new_privs`, so a script can't call sudo either. "Always allow" and the accept-edits and auto modes can't be turned on from outside.

This limits root, not your user account: a paired phone can still approve commands that read or change your files, and in auto mode commands run without asking. On macOS only commands that name `sudo` are caught. MCP servers are separate processes and are not restricted. Revoke a lost phone right away.

### Control by other agents (`aig mcp`)

Claude Code, Codex, Gemini CLI, Cursor or any other MCP client can give tasks to an aig session that is already running, on this computer or another one, while you watch it live:

```bash
claude mcp add aig -- aig mcp        # Claude Code
codex mcp add aig -- aig mcp         # Codex
```

Other clients take the same command, usually as `"mcpServers": {"aig": {"command": "aig", "args": ["mcp"]}}`. It needs the relay (`"remote"` in `config.json`, see above), its private address, and `/remote on` in the session to control (or `"auto": true`).

The tools are `list_sessions`, `read_session`, `send_message`, `wait` and `stop`. Agents and scripts without MCP can use `aig remote sessions | read | send | wait | stop`, with `--json` for machine-readable output.

Agents get less access than your phone:

- They can't approve anything. The call returns `waiting_approval`, and you answer at the terminal or on your phone.
- Their turns can't use sudo. Slash commands and `@file` in their messages do nothing.
- They can only start a turn when aig is idle, and only stop turns that an agent started.
- aig shows each message with the agent's name. The name is what the agent claims to be, not a verified identity.

In auto mode aig runs an agent's tasks without asking, like yours. An agent that can read your `config.json` could take the relay token and act as your phone, so these limits guard against mistakes, not against a malicious program running as you.

### In-session commands

| Command | Action |
| ------------- | ------------------------------ |
| `/help` or `/?` | Display help menu listing all commands and shortcuts |
| `/remote [on\|off\|qr\|pair]` | Control this session from your phone (see Remote control) |
| `/history [query]` | Pick a saved conversation. Type to search names and messages (every word must match); the selected row shows the matching text. `Del` deletes |
| `/load [id]` | Resume a conversation by its session ID (switches to its provider and model); without an ID, opens the picker |
| `/save <name>` or `/rename <name>` | Save/rename the current session with a friendly name |
| `/delete <id>` | Permanently delete a saved conversation |
| `/new` | Start a fresh conversation thread, resetting history but preserving the persona |
| `/clear` | Clear the viewport display while retaining the system prompt |
| `/model` | List available models for the current active provider |
| `/model <id>` | Switch the active model on-the-fly (keeps conversation history) |
| `/models [filter]` | Pick a model from the provider's live list (NIM fetches its catalog), e.g. `/models qwen` |
| `/subagent [model\|reset]` | Show which client, key and rate limit subagents use; `/subagent nim:qwen/qwen3-coder` sets their model for this session, `reset` goes back to the config |
| `/undo` / `/redo` | Revert / re-apply the agent's last turn of file changes |
| `/diff` | Show all changes since the session's first checkpoint |
| `/checkpoints` | List workspace checkpoints |
| `/mode [ask\|edits\|auto\|plan]` | Permission mode (Shift+Tab cycles) |
| `/plan [task]` / `/go` | Plan mode (read-only investigation → plan), then approve and implement |
| `/lead [on\|off]` | Lead mode: the agent plans, delegates coding to worker subagents and verifies; it only makes tiny edits itself |
| `/provider` | List available providers |
| `/provider <name>` | Switch the active provider on-the-fly (keeps conversation history) |
| `/persona` | List available personas configured |
| `/persona <name>` | Switch the system prompt/persona on-the-fly (takes effect on next message) |
| `/approve-tools on\|off` | Shortcut for `/mode auto` / `/mode ask` |
| `/exit` | Exit the application |
| `Ctrl+C` | Cancel a running command / token stream |
| `Enter` | Send message |
| `Shift+Enter` | Insert a newline in the text area |

### `@file` mentions

Mention files in a message to attach them — in the TUI and with `aig -p`:

```
explain @internal/agent/agent.go
compare @a.go:10-40 with @"dir with space/b.go"
what's in @internal/tools/ ?
```

- `@path` attaches the file (up to 100 KB; longer files are cut with a note
  telling the model to `read_file` the rest), `@path:10-40` a line range,
  `@dir/` a directory listing. At most 400 KB per message.
- Type `@` and press **Tab** to complete from the workspace's files (fuzzy;
  Tab again cycles). Suggestions show under the input.
- Mentions that don't name a file (`@alice`, e-mail addresses) are left
  alone; a path-like mention that doesn't exist is flagged with ⚠.
- The transcript shows `📎 path (N lines)`; the content goes to the model
  only. The old `/read(path)` macro still works and means `@path`.

---

## Architecture

```
cmd/aig            CLI entry: config, MCP bootstrap, context block, agent + TUI / headless (-p) wiring
internal/agent     the agent loop (UI-independent) → event stream + approval requests
internal/tools     native tools, edit matching, post-edit checks, risk levels
internal/tui       Bubble Tea front-end: renders events, answers approvals
internal/llm       providers (Gemini, OpenAI-compatible DeepSeek / NVIDIA NIM), pruning, <think> splitting
internal/mention   @file mentions: attachment blocks, path completion
internal/prompt    environment block + AGENTS.md / CLAUDE.md instructions
internal/repomap   repository map: Go via go/parser, Python/JS/TS/Rust/shell via line patterns, reference ranking
internal/sandbox   command execution (process groups, output caps, askpass sudo)
internal/mcp       MCP host (stdio servers, namespaced tools)
internal/config    config file, personas, provider endpoints, prompt trust store
internal/session   JSON session persistence
```

### Turn lifecycle

```
user message
   │
   ▼
agent.Run(ctx, history) ──► StreamStartEvent, TokenEvent… ──► TUI live preview (≈30 fps)
   │
   ├─ no tool calls ──► MessageEvent(assistant) ──► DoneEvent
   │
   └─ tool calls ──► for each call:
                       policy: read in workspace → run
                               write → ApprovalEvent (diff)        ─┐
                               run_command / MCP / web_fetch /      │ TUI answers:
                               outside workspace → ApprovalEvent   ─┘ Approve / Deny
                       ToolStartEvent → execute → ToolResultEvent + MessageEvent(tool)
                     loop breakers (3 identical calls / 3 errors) answer the rest and re-plan
                     ──► stream again (up to 50 rounds)

Ctrl+C at any point cancels ctx: remaining calls are answered "aborted", DoneEvent{Aborted}.
```

The TUI mirrors the conversation by appending every `MessageEvent` to its history and saving the session. The agent never touches the UI, so it can also drive a headless mode or subagents. The tests drive both layers with a fake provider.

---

## Development

```bash
make test     # go test -race ./...
make vet      # go vet ./...
make fmt      # gofmt -w .
make tidy     # go mod tidy
```

---

## License

MIT
