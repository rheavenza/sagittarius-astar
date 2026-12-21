package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/config"
)

// parseModelSpec splits "provider:model" (a known provider) or a bare
// model of the current provider.
func parseModelSpec(spec string) (provider, model string) {
	if p, rest, ok := strings.Cut(spec, ":"); ok {
		for _, known := range config.Providers() {
			if config.NormalizeProvider(p) == known {
				return string(known), strings.TrimSpace(rest)
			}
		}
	}
	return "", spec
}

// subagentFileConfig is fc with this session's /subagent override applied
// (a shallow copy; fc is not modified).
func (m *Model) subagentFileConfig(fc *config.FileConfig) *config.FileConfig {
	if m.subagentOverride == "" {
		return fc
	}
	cp := *fc
	sc := config.SubagentConfig{}
	if fc.Subagent != nil {
		sc = *fc.Subagent
	}
	prov, model := parseModelSpec(m.subagentOverride)
	if prov != "" {
		if config.NormalizeProvider(prov) != config.NormalizeProvider(sc.Provider) {
			sc.BaseURL = "" // belongs to the configured provider
		}
		sc.Provider = prov
	}
	sc.Model = model
	cp.Subagent = &sc
	return &cp
}

// subagentStatus describes the client subagents will use next turn.
func (m *Model) subagentStatus() string {
	fc := m.subagentFileConfig(config.LoadFileConfig())
	spec, ok, err := config.ResolveSubagent(fc, m.activeProvider, m.activeModel)
	rate := func(p config.ProviderName, baseURL string, own int) string {
		rpm := own
		if rpm <= 0 {
			rpm = config.RPMFor(fc, p, baseURL)
		}
		if rpm <= 0 {
			return "no rate limit"
		}
		return fmt.Sprintf("%d requests/min", rpm)
	}
	switch {
	case !ok:
		main := config.NormalizeProvider(m.activeProvider)
		ep, _ := config.ResolveEndpoint(main)
		return fmt.Sprintf("Subagents share the main client (%s:%s, %s). Run `aig key set subagent`, set \"subagent\": {\"api_key\": …} in %s, or set %s, to give them their own key.",
			main, m.activeModel, rate(main, ep.BaseURL, 0), config.Path(), config.SubagentKeyEnv)
	case err != nil:
		return "Subagent config is broken, so subagents use the main client: " + err.Error()
	}
	key := "the provider's usual key"
	if spec.OwnKey {
		key = "their own key"
	}
	s := fmt.Sprintf("Subagents use %s with %s (%s).", spec.Label(), key, rate(spec.Provider, spec.BaseURL, spec.RPM))
	if n := len(spec.WorkerKeys); n > 0 {
		s += fmt.Sprintf(" Lead-mode workers also spread over %d worker key(s) of their own.", n)
	}
	if m.subagentOverride != "" {
		s += " Model set by /subagent for this session; /subagent reset goes back to the config."
	}
	return s
}

// handleSubagentCommand handles /subagent [provider:model | model | reset].
// ok is false if input isn't /subagent.
func (m Model) handleSubagentCommand(input string) (Model, tea.Cmd, bool) {
	cmd, arg, _ := strings.Cut(input, " ")
	if cmd != "/subagent" {
		return m, nil, false
	}
	arg = strings.TrimSpace(arg)
	sub := lipgloss.NewStyle().Foreground(colorSubtext)
	switch strings.ToLower(arg) {
	case "":
	case "reset", "default", "config":
		m.subagentOverride = ""
	default:
		m.subagentOverride = arg
	}
	m.appendOutput(sub.Render("🤖 " + m.subagentStatus()))
	m.refreshViewport()
	return m, nil, true
}
