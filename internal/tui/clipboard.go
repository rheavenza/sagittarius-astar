package tui

// /copy: put the last answer (or its last code block) on the clipboard.
// With mouse reporting on, selecting text in the terminal needs Shift, and
// Windows Quick Edit can't be used, so this is the easy way to copy.

import (
	"encoding/base64"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

var reCodeBlock = regexp.MustCompile("(?s)```[^\\n]*\\n(.*?)\\n?```")

// lastAnswer returns the content of the newest assistant message with text.
func lastAnswer(history []llm.Message) string {
	for i := len(history) - 1; i >= 0; i-- {
		if m := history[i]; m.Role == llm.RoleAssistant && strings.TrimSpace(m.Content) != "" {
			return strings.TrimSpace(m.Content)
		}
	}
	return ""
}

// lastCodeBlock returns the body of the last fenced code block in s.
func lastCodeBlock(s string) (string, bool) {
	all := reCodeBlock.FindAllStringSubmatch(s, -1)
	if len(all) == 0 {
		return "", false
	}
	return all[len(all)-1][1], true
}

// copyText selects what /copy [code] copies.
func copyText(history []llm.Message, arg string) (text, what string, err error) {
	ans := lastAnswer(history)
	if ans == "" {
		return "", "", fmt.Errorf("nothing to copy yet")
	}
	switch arg {
	case "":
		return ans, "last answer", nil
	case "code":
		code, ok := lastCodeBlock(ans)
		if !ok {
			return "", "", fmt.Errorf("the last answer has no code block")
		}
		return code, "last code block", nil
	}
	return "", "", fmt.Errorf("usage: /copy [code]")
}

// copyToClipboard uses the system clipboard and falls back to OSC 52, which
// Windows Terminal and most modern terminals (also over SSH) support.
// writeClipboard is replaced in tests.
var writeClipboard = func(s string) (string, error) {
	if err := clipboard.WriteAll(s); err == nil {
		return "clipboard", nil
	}
	seq := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(s)) + "\a"
	if _, err := os.Stdout.WriteString(seq); err != nil {
		return "", err
	}
	return "terminal clipboard (OSC 52)", nil
}

// copyDoneMsg reports the result of a /copy.
type copyDoneMsg struct {
	what, via string
	n         int
	err       error
}

func copyCmd(text, what string) tea.Cmd {
	return func() tea.Msg {
		via, err := writeClipboard(text)
		return copyDoneMsg{what: what, via: via, n: len([]rune(text)), err: err}
	}
}
