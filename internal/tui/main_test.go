package tui

import (
	"os"
	"testing"
)

// Never read the developer's real keychain while resolving keys.
func TestMain(m *testing.M) {
	os.Setenv("AIG_NO_KEYRING", "1")
	os.Exit(m.Run())
}
