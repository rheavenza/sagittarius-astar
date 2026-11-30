//go:build !windows

package tui

// setQuickEdit is a no-op outside Windows.
func setQuickEdit(bool) {}

// classicConsole is only meaningful on Windows.
func classicConsole() bool { return false }
