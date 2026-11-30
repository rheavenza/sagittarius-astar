//go:build windows

package tui

import (
	"os"

	"golang.org/x/sys/windows"
)

// setQuickEdit switches the classic console's Quick Edit Mode (mouse
// selection without Shift). Bubble Tea sets the input mode once when its
// input reader starts (mouse + window input, no Quick Edit), so this must
// run after that. ENABLE_EXTENDED_FLAGS is required for the Quick Edit bit
// to take effect. Windows Terminal ignores Quick Edit; there, selection
// depends on whether the app asked for mouse reporting.
func setQuickEdit(on bool) {
	h := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return
	}
	mode |= windows.ENABLE_EXTENDED_FLAGS
	if on {
		mode |= windows.ENABLE_QUICK_EDIT_MODE
	} else {
		mode &^= windows.ENABLE_QUICK_EDIT_MODE
	}
	_ = windows.SetConsoleMode(h, mode)
}

// classicConsole reports whether aig runs in the old Windows console host
// (conhost) rather than Windows Terminal or another modern terminal; conhost
// can't render emoji and draws some box characters poorly.
func classicConsole() bool {
	for _, k := range []string{"WT_SESSION", "TERM_PROGRAM", "ConEmuANSI", "ALACRITTY_WINDOW_ID", "WEZTERM_PANE", "TERM"} {
		if os.Getenv(k) != "" {
			return false
		}
	}
	return true
}
