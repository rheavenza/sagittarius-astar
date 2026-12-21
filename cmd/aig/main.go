// Command aig — Sagittarius A* terminal AI agent.
//
// Usage:
//
//	aig [flags]
//	aig -p "explain internal/agent"        # headless: answer on stdout
//	git diff | aig -p "write a commit message"
//	aig --provider gemini --model gemini-2.0-flash
//	aig --provider deepseek --model deepseek-chat
//	aig --provider nim --model meta/llama-3.3-70b-instruct
//	aig --persona sysadmin         # use custom prompt persona
//	aig --resume 20260521-120000   # resume previous session
//	aig --log-level debug          # verbose file logging
//	aig --version                  # print version and exit
package main

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/checkpoint"
	"github.com/clitorhea/sagittarius-astar.git/internal/config"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/logger"
	"github.com/clitorhea/sagittarius-astar.git/internal/mcp"
	"github.com/clitorhea/sagittarius-astar.git/internal/prompt"
	"github.com/clitorhea/sagittarius-astar.git/internal/repomap"
	"github.com/clitorhea/sagittarius-astar.git/internal/sandbox"
	"github.com/clitorhea/sagittarius-astar.git/internal/session"
	"github.com/clitorhea/sagittarius-astar.git/internal/summary"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
	"github.com/clitorhea/sagittarius-astar.git/internal/tui"
)

var (
	flagProvider string
	flagModel    string
	flagPersona  string
	flagResume   string
	flagLogLevel string
	flagLogFile  string

	flagPrint          bool
	flagOutputFormat   string
	flagQuiet          bool
	flagPermissionMode string
	flagListSessions   bool
	flagLead           bool
	flagContextWindow  int
	flagLean           string

	version = "dev" // Injected by LDFLAGS during build
)

func main() {
	if err := rootCmd.Execute(); err != nil {
		if code, ok := exitCode(err); ok {
			os.Exit(code)
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

var rootCmd = &cobra.Command{
	Use:   "aig",
	Short: "aig — terminal-based AI agent (Sagittarius A*)",
	Long: `aig is a cross-platform, terminal-based AI agent that supports
multiple LLM providers (Gemini, DeepSeek, NVIDIA NIM) and can securely execute
shell commands with your explicit consent.

Configuration file is located at: ~/.config/aig/config.json
Sessions are saved to: ~/.local/share/aig/sessions/
Logs are written to: ~/.cache/aig/aig.log

Headless mode (-p) runs one prompt without the TUI and prints the answer
on stdout. Piped stdin is attached to the prompt. Calls that need approval
in the permission mode are denied, since nobody can be asked.

Examples:
  aig
  aig -p "where is the retry logic?"
  git diff --staged | aig -p "write a commit message"
  aig -p --permission-mode accept-edits "fix the failing test"
  aig -p --output-format json "summarize README.md" | jq -r .result
  aig -r -p "continue"                  # follow up on the latest session
  aig --provider deepseek
  aig --provider nim --model meta/llama-3.3-70b-instruct   # NVIDIA_API_KEY
  aig --persona sysadmin
  aig --resume 20260521-170000
  aig --list-sessions wayland scaling   # find a session to resume
  aig --log-level debug
  aig --version`,
	// Positional arguments are only the -p prompt; runRoot rejects them
	// otherwise, so a typo or unknown subcommand doesn't start the TUI.
	Args: cobra.ArbitraryArgs,
	RunE: runRoot,
	// Runtime errors are printed once by main(); usage only for flag errors.
	SilenceUsage:  true,
	SilenceErrors: true,
	// Enables --version; the value is injected by LDFLAGS (see Makefile),
	// "dev" otherwise. `aig version` is a subcommand below.
	Version: version,
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the aig version",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		fmt.Fprintf(cmd.OutOrStdout(), "aig version %s\n", version)
	},
}

func init() {
	rootCmd.AddCommand(versionCmd)
	rootCmd.PersistentFlags().StringVarP(
		&flagProvider, "provider", "P", "",
		"LLM provider to use (gemini | deepseek | nim)",
	)
	rootCmd.Flags().BoolVarP(
		&flagPrint, "print", "p", false,
		"Headless: run the prompt given as arguments (and/or piped stdin), print the answer and exit",
	)
	rootCmd.Flags().StringVar(
		&flagOutputFormat, "output-format", "text",
		"With -p: text | json (one result object) | stream-json (one event per line)",
	)
	rootCmd.Flags().BoolVarP(
		&flagQuiet, "quiet", "q", false,
		"With -p: don't show tool activity, denials or consent notices on stderr",
	)
	rootCmd.Flags().BoolVar(
		&flagListSessions, "list-sessions", false,
		"List saved sessions (newest first) whose name or messages contain every word given as arguments, then exit (--output-format json for json)",
	)
	rootCmd.PersistentFlags().StringVar(
		&flagPermissionMode, "permission-mode", "",
		"default | accept-edits | auto | plan (overrides permission_mode in config)",
	)
	rootCmd.PersistentFlags().BoolVar(
		&flagLead, "lead", false,
		"Lead mode: the agent plans and verifies, and delegates coding to worker subagents (also lead_mode in config, /lead)",
	)
	rootCmd.PersistentFlags().StringVarP(
		&flagModel, "model", "m", "",
		"Model name (defaults to provider's recommended model)",
	)
	rootCmd.PersistentFlags().StringVarP(
		&flagPersona, "persona", "s", "",
		"System prompt persona to use (defaults to coder, or default_persona from config)",
	)
	rootCmd.PersistentFlags().StringVarP(
		&flagResume, "resume", "r", "",
		"Resume a previous conversation by session ID (defaults to 'latest' if flag is present but no ID is provided)",
	)
	rootCmd.PersistentFlags().Lookup("resume").NoOptDefVal = "latest"
	rootCmd.PersistentFlags().IntVar(
		&flagContextWindow, "context-window", 0,
		"Use this context window (tokens) for every model, e.g. to test how aig works with a small one",
	)
	rootCmd.PersistentFlags().StringVar(
		&flagLean, "lean", "",
		"Small-context profile: auto | on | off (overrides lean in config)",
	)
	rootCmd.PersistentFlags().StringVar(
		&flagLogLevel, "log-level", "info",
		"Log verbosity written to file (debug | info | warn | error)",
	)
	rootCmd.PersistentFlags().StringVar(
		&flagLogFile, "log-file", "",
		"Override log file path (default: ~/.cache/aig/aig.log)",
	)
}

// runRoot starts the TUI, or runs one prompt headless with -p.
func runRoot(cmd *cobra.Command, args []string) error {
	defer sandbox.StopAllJobs() // background jobs end with aig
	if _, ok := agent.ParseLeanMode(flagLean); !ok {
		return fmt.Errorf("unknown --lean %q (auto | on | off)", flagLean)
	}
	if flagContextWindow < 0 {
		return fmt.Errorf("--context-window must be positive")
	}
	if flagListSessions {
		return listSessions(cmd.OutOrStdout(), args)
	}
	// "--resume ID" with a space: the flag's optional value makes pflag
	// read "latest" and leave the ID as an argument. Take it back when a
	// session with that ID exists ("-r -p continue" keeps meaning latest).
	if flagResume == "latest" && len(args) > 0 && session.Exists(args[0]) {
		flagResume, args = args[0], args[1:]
	}
	if flagPrint {
		return runHeadless(cmd, args)
	}
	if len(args) > 0 {
		return fmt.Errorf("unexpected argument %q (to run a prompt without the TUI: aig -p %q)", args[0], strings.Join(args, " "))
	}
	if flagOutputFormat != "text" || flagQuiet {
		return fmt.Errorf("--output-format and --quiet only apply with -p")
	}
	// The TUI needs a real terminal. Without one (e.g. when aig itself is
	// run by an agent's shell tool) it would hang until killed.
	if !isTerminal(os.Stdin) || !isTerminal(os.Stdout) {
		return fmt.Errorf("aig needs an interactive terminal (stdin and stdout must be a TTY); use 'aig -p \"prompt\"' from scripts")
	}

	rt, err := setup()
	if err != nil {
		return err
	}
	defer rt.close()

	// ── TUI ─────────────────────────────────────────────────────────────────────────────────
	model, err := tui.NewModel(rt.agent, rt.session, rt.cfg.SystemPrompt, version, string(rt.cfg.Provider), rt.cfg.Model, rt.cfg.Persona)
	if err != nil {
		logger.L.Error("TUI init failed", "error", err)
		return fmt.Errorf("failed to initialize TUI: %w", err)
	}
	model.SetCheckpoints(rt.checkpoints)

	opts := []tea.ProgramOption{tea.WithAltScreen()}
	if !tui.MouseSelect(config.LoadFileConfig().Mouse) {
		opts = append(opts, tea.WithMouseCellMotion())
	}
	p := tea.NewProgram(model, opts...)

	logger.L.Debug("entering TUI event loop")
	if _, err := p.Run(); err != nil {
		logger.L.Error("TUI exited with error", "error", err)
		return fmt.Errorf("TUI error: %w", err)
	}

	logger.L.Info("aig exited cleanly")
	return nil
}

// runtime is everything a front-end (TUI or headless) needs.
type runtime struct {
	cfg         *config.Config
	session     *session.Session
	provider    llm.Provider
	agent       *agent.Agent
	checkpoints *checkpoint.Manager
	prices      map[string]llm.Price // config overrides for llm.PriceFor
	closers     []func()
}

func (r *runtime) close() {
	for i := len(r.closers) - 1; i >= 0; i-- {
		r.closers[i]()
	}
}

// setup loads logging, config, the session, the provider, MCP servers and
// the agent. The caller must call close on success.
func setup() (_ *runtime, err error) {
	rt := &runtime{}
	defer func() {
		if err != nil {
			rt.close() // error returns are (nil, err): close what was opened
		}
	}()

	// ── Logging ──────────────────────────────────────────────────────────────
	logLevel, lerr := logger.ParseLevel(flagLogLevel)
	if lerr != nil {
		fmt.Fprintf(os.Stderr, "warning: %v — defaulting to info\n", lerr)
		logLevel = slog.LevelInfo
	}

	cleanupLog, lerr := logger.Init(logLevel, flagLogFile)
	if lerr != nil {
		fmt.Fprintf(os.Stderr, "warning: logging disabled: %v\n", lerr)
	}
	rt.closers = append(rt.closers, cleanupLog)

	// Build the repo map in the background while config, consent prompts
	// and MCP servers start up.
	repoMapSection := startRepoMap()

	// ── Local ./aig.md prompt (requires one-time consent per content hash) ───
	if flagPersona == "" {
		flagPersona = resolveLocalPrompt()
	}

	// ── Configuration ─────────────────────────────────────────────────────────
	cfg, err := config.Load(config.ProviderName(flagProvider), flagModel, flagPersona)
	if err != nil {
		logger.L.Error("config load failed", "error", err)
		return nil, fmt.Errorf("configuration error: %w\n\nRun 'aig --help' for usage", err)
	}

	lean := applyLean(cfg)

	// ── Session Resolution ───────────────────────────────────────────────────
	var activeSession *session.Session
	if flagResume != "" {
		if flagResume == "latest" {
			activeSession, err = session.LoadLatest()
			if err != nil {
				logger.L.Error("failed to load latest session", "error", err)
				return nil, fmt.Errorf("failed to resume latest session: %w", err)
			}
		} else {
			activeSession, err = session.Load(flagResume)
			if err != nil {
				logger.L.Error("failed to load session to resume", "id", flagResume, "error", err)
				return nil, fmt.Errorf("failed to resume session %q: %w", flagResume, err)
			}
		}
		logger.L.Info("resuming session", "id", activeSession.ID, "turns", len(activeSession.History))

		// Override provider and model from session if not explicitly requested on CLI
		if flagProvider == "" && activeSession.Provider != "" {
			flagProvider = activeSession.Provider
		}
		if flagModel == "" && activeSession.Model != "" {
			flagModel = activeSession.Model
		}
		// Re-load configuration with the updated provider/model
		cfg, err = config.Load(config.ProviderName(flagProvider), flagModel, flagPersona)
		if err != nil {
			logger.L.Error("config reload failed for resumed session", "error", err)
			return nil, fmt.Errorf("configuration error: %w", err)
		}
		lean = applyLean(cfg)
	} else {
		activeSession = &session.Session{
			ID:        session.GenerateID(),
			Name:      "Untitled",
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
			Provider:  string(cfg.Provider),
			Model:     cfg.Model,
		}
		if cfg.SystemPrompt != "" {
			activeSession.History = []llm.Message{{
				Role:    llm.RoleSystem,
				Content: cfg.SystemPrompt,
			}}
		}
		logger.L.Info("created fresh session", "id", activeSession.ID)
	}

	logger.L.Info("aig starting",
		"provider", cfg.Provider,
		"model", cfg.Model,
		"persona", cfg.Persona,
		"log_file", logger.LogPath,
	)

	// ── Provider ──────────────────────────────────────────────────────────────
	provider, err := config.NewProvider(config.LoadFileConfig(), cfg.Provider, cfg.Model, config.Endpoint{APIKey: cfg.APIKey, BaseURL: cfg.BaseURL})
	if err != nil {
		logger.L.Error("provider init failed", "provider", cfg.Provider, "error", err)
		return nil, fmt.Errorf("failed to initialize provider: %w", err)
	}
	logger.L.Debug("provider initialised", "provider", cfg.Provider, "model", cfg.Model)

	// ── MCP Server Bootstrap ─────────────────────────────────────────────────────────────────
	// Spawn MCP servers declared in the config's mcp_servers map.
	// Failures are non-fatal: aig degrades gracefully to native-tools-only mode.
	var mcpRegistry *mcp.Registry
	fc := config.LoadFileConfig()
	if len(fc.MCPServers) > 0 {
		mcpMgr := mcp.NewManager()

		// Convert config.MCPServerConfig → mcp.ServerConfig (identical fields; kept
		// separate to prevent a config → mcp import cycle in the config package).
		serverConfigs := make(map[string]mcp.ServerConfig, len(fc.MCPServers))
		for name, sc := range fc.MCPServers {
			serverConfigs[name] = mcp.ServerConfig{
				Command: sc.Command,
				Args:    sc.Args,
				Env:     sc.Env,
				Trusted: sc.Trusted,
			}
		}

		// Use context.Background() for subprocess lifetime — the processes must
		// live for the entire session, not just the 15-second discovery window.
		if err := mcpMgr.Start(context.Background(), serverConfigs); err != nil {
			logger.L.Warn("MCP: failed to start servers, continuing without MCP tools", "error", err)
		} else {
			mcpRegistry = mcp.NewRegistry(mcpMgr)

			// Short-lived context just for the RPC handshake + tools/list calls.
			discoverCtx, discoverCancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer discoverCancel()

			if err := mcpRegistry.Discover(discoverCtx); err != nil {
				logger.L.Warn("MCP: tool discovery failed, continuing without MCP tools", "error", err)
				mcpRegistry.Shutdown()
				mcpMgr.Shutdown(context.Background())
				mcpRegistry = nil
			} else {
				logger.L.Info("MCP: tools registered",
					"servers", len(fc.MCPServers),
					"tools", mcpRegistry.ToolCount(),
				)
				// Shut down registry clients before the manager closes the pipes.
				rt.closers = append(rt.closers, func() {
					mcpRegistry.Shutdown()
					shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer shutCancel()
					mcpMgr.Shutdown(shutCtx)
				})
			}
		}
	} else {
		logger.L.Debug("MCP: no servers configured, skipping bootstrap")
	}

	configureWebSearch(fc)

	// ── Agent ───────────────────────────────────────────────────────────────────────────────
	cwd, _ := os.Getwd()
	env := prompt.DetectEnv(cwd)
	projectChecks, checksSection := loadProjectChecks(cwd, env.GitRoot)
	checkpoints := checkpoint.New(cwd, activeSession.ID)
	logger.L.Info("checkpoints enabled", "mode", checkpoints.Mode())
	ag := agent.New(agent.Options{
		Checkpoints:    checkpoints,
		Provider:       provider,
		MCP:            mcpRegistry,
		WorkspaceRoot:  cwd,
		ContextBlock:   buildContextBlock(cwd, env, lean, checksSection, overviewSection(cwd), repoMapSection(lean)),
		PostEditChecks: fc.PostEditChecks,
		ProjectChecks:  projectChecks,
	})

	if pm := firstNonEmpty(flagPermissionMode, fc.PermissionMode); pm != "" {
		if strings.EqualFold(pm, "plan") {
			ag.SetPlanMode(true)
		} else if mode, ok := agent.ParseMode(pm); ok {
			ag.SetMode(mode)
		} else if flagPermissionMode != "" {
			return nil, fmt.Errorf("unknown --permission-mode %q (default | accept-edits | auto | plan)", pm)
		} else {
			logger.L.Warn("unknown permission_mode in config, using default", "value", pm)
		}
	}
	if flagLead || fc.LeadMode {
		ag.SetLeadMode(true)
	}
	ag.SetWorkersAsk(fc.LeadWorkersAsk)
	ag.SetContextWindow(lean.window)
	ag.SetLeanMode(lean.mode)
	if sp, workers, label, _, err := config.SubagentClient(fc, string(cfg.Provider), cfg.Model); sp != nil || err != nil {
		ag.SetSubagentProvider(sp, label, err)
		ag.SetWorkerProviders(workers, label)
		if err != nil {
			logger.L.Warn("subagent config ignored", "error", err)
		} else {
			logger.L.Info("subagents use their own client", "model", label)
		}
	}

	rt.cfg, rt.session, rt.provider, rt.agent, rt.checkpoints = cfg, activeSession, provider, ag, checkpoints
	rt.prices = fc.Prices
	return rt, nil
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// resolveLocalPrompt returns "aig.md" if a ./aig.md exists and the user has
// approved its current content (now or previously); otherwise "".
func resolveLocalPrompt() string {
	info, err := os.Stat(config.LocalPromptFile)
	if err != nil || info.IsDir() {
		return ""
	}
	if askTrust(config.LocalPromptFile, "It would REPLACE your system prompt") {
		return config.LocalPromptFile
	}
	return ""
}

// buildContextBlock loads instruction files (AGENTS.md, CLAUDE.md,
// .aig/instructions.md in cwd and the git root, plus the user's global
// ~/.config/aig/AGENTS.md) and joins them with the environment and the
// project checks section. Repo files need consent.
func buildContextBlock(cwd string, env prompt.Env, lean leanProfile, sections ...string) string {

	var files []prompt.InstructionFile
	if g := prompt.GlobalInstructionFile(filepath.Dir(config.Path())); g != "" {
		if f, err := prompt.LoadInstructionFile(g, true); err == nil {
			files = append(files, f)
		}
	}
	for _, p := range prompt.FindInstructionFiles(cwd, env.GitRoot) {
		if !askTrust(p, "It will be added to the agent's instructions") {
			continue
		}
		if f, err := prompt.LoadInstructionFile(p, false); err == nil {
			files = append(files, f)
		}
	}
	if lean.on {
		files = prompt.FitInstructions(files, lean.instructionBytes())
	}
	logger.L.Info("context block built", "git_root", env.GitRoot, "instruction_files", len(files))
	return prompt.BuildContextBlock(env, files, sections...)
}

// overviewSection returns the /summarize project overview for the system
// prompt, if the project has one.
func overviewSection(cwd string) string {
	ix, err := summary.Load(summary.RootFor(cwd))
	if err != nil {
		logger.L.Warn("summary index unreadable", "error", err)
		return ""
	}
	if ix == nil {
		return ""
	}
	return prompt.RenderOverview(ix.Updated.Format("2006-01-02"), ix.Overview())
}

// repoMapStartupTimeout bounds the startup repo map; on a huge repo the
// prompt simply goes without it (the repo_map tool still works).
const repoMapStartupTimeout = 3 * time.Second

// startRepoMap builds the system-prompt repository map in the background
// (git repos only, so aig started in $HOME doesn't crawl it) and returns a
// function that waits for the rendered section ("" if off, failed or slow).
func startRepoMap() func(lean leanProfile) string {
	budget := config.LoadFileConfig().RepoMapTokens
	if budget < 0 {
		return func(leanProfile) string { return "" }
	}
	if budget == 0 {
		budget = 1024
	}
	cwd, err := os.Getwd()
	if err != nil {
		return func(leanProfile) string { return "" }
	}
	type built struct {
		root string
		m    *repomap.Map
	}
	ch := make(chan built, 1)
	start := time.Now()
	go func() {
		root := gitRoot(cwd)
		if root == "" {
			ch <- built{}
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), repoMapStartupTimeout)
		defer cancel()
		m, err := repomap.Build(ctx, root)
		if err != nil {
			logger.L.Warn("repo map skipped", "root", root, "error", err)
			ch <- built{}
			return
		}
		files, syms := m.Stats()
		logger.L.Info("repo map built", "root", root, "files", files, "symbols", syms, "took", time.Since(start))
		ch <- built{root, m}
	}()
	return func(lean leanProfile) string {
		var b built
		select {
		case b = <-ch:
		case <-time.After(repoMapStartupTimeout + time.Second):
		}
		if b.m == nil {
			return ""
		}
		tokens := budget
		if lean.on {
			tokens = lean.repoMapTokens(budget)
		}
		if tokens <= 0 {
			return ""
		}
		return prompt.RenderRepoMap(b.root, b.m.Render(repomap.Options{MaxTokens: tokens}))
	}
}

func gitRoot(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// loadProjectChecks reads .aig/config.json (cwd, then git root) after
// consent and returns its checks plus the "Definition of done" prompt section.
// A broken file is reported on stderr and ignored.
func loadProjectChecks(cwd, gitRoot string) (tools.ProjectChecks, string) {
	path := config.FindProjectConfig(cwd, gitRoot)
	if path == "" {
		return tools.ProjectChecks{}, ""
	}
	pc, err := config.LoadProjectConfig(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aig: ignoring project config: %v\n", err)
		logger.L.Warn("invalid project config", "path", path, "error", err)
		return tools.ProjectChecks{}, ""
	}
	if len(pc.Checks) == 0 {
		return tools.ProjectChecks{}, ""
	}
	if !askTrust(path, "The agent will run its checks as shell commands") {
		return tools.ProjectChecks{}, ""
	}
	out := tools.ProjectChecks{Root: pc.Root, Timeout: time.Duration(pc.ChecksTimeoutSeconds) * time.Second}
	var section []prompt.Check
	for _, c := range pc.Checks {
		out.Checks = append(out.Checks, tools.ProjectCheck{Name: c.Name, Command: c.Command})
		section = append(section, prompt.Check{Name: c.Name, Command: c.Command})
	}
	logger.L.Info("project checks loaded", "path", path, "checks", len(out.Checks))
	return out, prompt.RenderChecks(path, section)
}

// askTrust returns true if path was previously approved with its current
// content, or the user approves it now on the terminal (before the TUI
// starts). Approval is remembered by content hash; edits invalidate it.
//
// Any repository can ship such files, so they are never used silently.
func askTrust(path, effect string) bool {
	if config.IsPromptTrusted(path) {
		return true
	}
	// Only ask when we can actually talk to a human.
	if !isTerminal(os.Stdin) || !isTerminal(os.Stderr) {
		logger.L.Warn("ignoring untrusted prompt file (no terminal to ask for consent)", "path", path)
		if !flagQuiet {
			fmt.Fprintf(os.Stderr, "aig: not using %s: it isn't approved yet (start aig in a terminal once to review it)\n", path)
		}
		return false
	}

	data, _ := os.ReadFile(path)
	preview := strings.TrimSpace(string(data))
	if len(preview) > 400 {
		preview = strings.ToValidUTF8(preview[:400], "") + "\n…"
	}
	fmt.Fprintf(os.Stderr, "\nFound %s (%d bytes). %s:\n\n%s\n\nUse it and remember this version? [y/N] ",
		path, len(data), effect, preview)

	answer, _ := stdinReader.ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer != "y" && answer != "yes" {
		fmt.Fprintf(os.Stderr, "→ ignoring %s for this run.\n", path)
		return false
	}
	if err := config.TrustPrompt(path); err != nil {
		logger.L.Warn("failed to record prompt trust", "path", path, "error", err)
	}
	return true
}

// stdinReader is shared so consecutive prompts don't lose buffered input.
var stdinReader = bufio.NewReader(os.Stdin)

// isTerminal reports whether f is a terminal (not /dev/null or a pipe).
func isTerminal(f *os.File) bool {
	return term.IsTerminal(f.Fd())
}

// configureWebSearch picks web_search's backend from config.json (search)
// and the Brave key slot (BRAVE_API_KEY, keychain, or config).
func configureWebSearch(fc *config.FileConfig) {
	st := tools.SearchSettings{}
	if fc.Search != nil {
		st.Provider, st.SearXNGURL = fc.Search.Provider, fc.Search.SearXNGURL
	}
	if slot, ok := config.LookupKeySlot("brave"); ok {
		r := config.ResolveKey(slot, fc)
		if r.Err != nil {
			logger.L.Warn("web search: brave key unavailable", "error", r.Err)
		}
		st.BraveKey = r.Value
	}
	tools.SetSearch(st)
	logger.L.Info("web search backend", "backend", tools.SearchBackend())
}
