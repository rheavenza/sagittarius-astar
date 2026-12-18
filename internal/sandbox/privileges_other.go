//go:build !linux

package sandbox

import "os/exec"

// startNoNewPrivs has no equivalent here: only the check for sudo in the
// command line applies.
func startNoNewPrivs(cmd *exec.Cmd) error { return cmd.Start() }
