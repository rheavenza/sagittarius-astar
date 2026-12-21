package main

import (
	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/config"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/logger"
)

// leanProfile is the startup decision about lean mode (agent/lean.go): the
// parts of the prompt fixed at startup (persona, instructions, repo map)
// are sized to the starting model's window. Switching to a model with
// another window later resizes reads and tools, not these.
type leanProfile struct {
	mode   agent.LeanMode
	window int
	on     bool
}

// applyLean decides lean mode for cfg's model and, when it is on, swaps a
// built-in persona for its lean variant.
func applyLean(cfg *config.Config) leanProfile {
	fc := config.LoadFileConfig()
	if flagContextWindow > 0 {
		llm.ForcedContextWindow = flagContextWindow
	}
	setting := firstNonEmpty(flagLean, fc.Lean)
	mode, ok := agent.ParseLeanMode(setting)
	if !ok {
		logger.L.Warn("unknown lean setting, using auto", "value", setting)
	}
	p := leanProfile{mode: mode, window: llm.ContextWindow(cfg.Model, fc.ContextWindows)}
	p.on = agent.IsLean(mode, p.window)
	if p.on {
		if prompt, ok := config.LeanPersona(cfg.Persona, fc); ok {
			cfg.SystemPrompt = prompt
		}
		logger.L.Info("lean mode on", "model", cfg.Model, "window", p.window)
	}
	return p
}

// instructionBytes is the share of the window project instructions
// (AGENTS.md, …) may take in lean mode: about 10%.
func (p leanProfile) instructionBytes() int {
	return max(p.window*4/10, 2048)
}

// repoMapTokens sizes the startup repo map in lean mode: about 3% of the
// window, none below 256 tokens.
func (p leanProfile) repoMapTokens(configured int) int {
	t := min(configured, p.window/32)
	if t < 256 {
		return 0
	}
	return t
}
