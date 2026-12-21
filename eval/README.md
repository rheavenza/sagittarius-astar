# Small-context eval

`aig-eval` runs aig headless on small coding tasks at several context
windows and checks whether each task was done. Use it to see whether a
change to context handling (lean mode, pruning, read sizes, prompts) helps
or hurts, instead of guessing.

```sh
make eval                                   # all tasks at 8k, 16k and 32k, one run each
make eval WINDOWS=8192,16384 RUNS=3
go run ./cmd/aig-eval -tasks fix-top-sellers -windows 8192 -model meta/llama-3.3-70b-instruct -provider nim
go run ./cmd/aig-eval -lean off             # compare against lean mode turned off
make eval MODES=solo,lead RUNS=3            # lead mode (aig --lead) against the agent coding itself
```

It builds aig from this checkout (or uses `-aig path`), and uses your aig
config and API keys. **Every run costs real tokens.** Each run happens in a
scratch copy of the fixture repository, with `--permission-mode auto` and
`--context-window N`. Sessions are saved in the scratch directory, not in your
history.

`--context-window` makes aig behave as if the model had that window, so a
large hosted model can stand in for a small one. Run a real small model too
before trusting the numbers.

## Output

Each run is appended as one JSON line to `eval-results.jsonl` (`-out`).
At the end, a markdown table is printed:

| column | meaning |
|---|---|
| passed | runs whose checks passed |
| avg tokens in | input tokens per run, summed over its requests (`~` = some were estimated) |
| peak request | the largest single request, which must stay under the window |
| tool calls | average per run |
| compactions / prunes / overflows | how often aig summarized history, shortened old tool output, or got a "context length exceeded" error |

Models vary from run to run, so use `RUNS=3` or more before comparing two
versions.

## Lead mode vs solo

`-modes solo,lead` (`MODES=solo,lead`) runs every task both ways: `solo` is
plain aig, `lead` adds `--lead`, so the main agent splits the task and hands
the coding to worker subagents. The two modes alternate within each run,
so a slow patch at the provider hits both. Workers use your `subagent`
config (and `worker_keys`), like in a normal session. When lead runs are
in the results, the table gets more columns:

| column | meaning |
|---|---|
| mode | `solo` or `lead` |
| subagent share | the part of the input tokens spent by subagents (workers, explore) |
| peak request | the largest request of the main agent (the lead), which is what lead mode should keep small |
| peak subagent request | the largest request of a worker or explore |
| delegations | delegate calls per run |
| lead edits refused | times the lead tried an edit over its 5-line limit |

What to look for: lead mode is worth it on a small window when it passes
more tasks than solo, or the same with fewer compactions and overflows,
at a token cost you accept. A high "lead edits refused" means the lead
keeps trying to code itself, which is a prompt problem. Each JSON line also
has `sub_requests`, `sub_input_tokens` and `peak_sub_input`.

## Tasks

The tasks live in `testdata/tasks/<name>/task.json` and work on the fixture
repositories in `testdata/repos/` (a small Go store back end, about 31 KB,
with a 19 KB `report.go` that won't fit a small window whole).

| task | what it tests |
|---|---|
| `fix-rounding` | find a bug from failing tests across several files |
| `fix-top-sellers` | fix a bug inside a large file (outline and symbol reads) |
| `add-fixed-coupon` | add a feature in the style of existing code; checked by a hidden test |
| `rename-find` | rename a method across files and tests |
| `checkout-order` | a new feature over several files: checkout with stock reservation and rollback, a new `Inventory` method used in three places |
| `qty-limit` | one rule enforced in four files (catalog, cart, inventory, receipt) |
| `basis-points` | replace a float method with an integer one and update every caller and test; checked for leftovers |

The last three are the multi-file tasks where splitting the work (lead mode) has room to help.

A `task.json` has:

- `repo`, `prompt` and `kind`.
- `patches`: `{file, old, new}` replacements that set up the starting point. Each `old` must occur exactly once.
- `hidden`: files (tests) written only before the checks.
- `check`: commands (argv lists) that must all exit 0.
- `unchanged`: files that must still match the fixture.
- `absent`: regular expressions that must match no `.go` file.
- `timeout_sec`: the time limit for the run.

When you add a task, add its solution to `solutions` in
`internal/eval/eval_test.go`. That test checks that every task fails as given
and passes when solved.
