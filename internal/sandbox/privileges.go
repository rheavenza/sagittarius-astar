package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

// ErrPrivileged is returned when a command that may not gain root uses sudo.
var ErrPrivileged = errors.New("sudo is blocked: this turn was driven by another agent or from outside the private network. The user can send a message at the terminal (or from the tailnet) to use sudo")

// errRunningAsRoot: no_new_privs takes nothing away from a process that is
// already root.
var errRunningAsRoot = errors.New("commands are blocked: aig runs as root and this turn was driven by another agent or from outside the private network")

type noPrivilegesKey struct{}

// WithoutPrivileges makes every command executed with ctx run unable to gain
// root: sudo is refused, and on Linux the process gets no_new_privs, so
// setuid programs (sudo, su, pkexec) don't elevate even when a script calls
// them. Elsewhere only commands that name sudo are caught.
//
// It is not a sandbox: the command still has all the rights of the user.
func WithoutPrivileges(ctx context.Context) context.Context {
	return context.WithValue(ctx, noPrivilegesKey{}, true)
}

func withoutPrivileges(ctx context.Context) bool {
	on, _ := ctx.Value(noPrivilegesKey{}).(bool)
	return on
}

// checkUnprivileged refuses commands that can't run without privileges.
func checkUnprivileged(command string) error {
	if UsesSudo(command) {
		return ErrPrivileged
	}
	if os.Geteuid() == 0 {
		return errRunningAsRoot
	}
	return nil
}

// startCommand starts cmd, with no_new_privs when noPrivileges is set.
func startCommand(cmd *exec.Cmd, noPrivileges bool) error {
	if noPrivileges {
		return startNoNewPrivs(cmd)
	}
	return cmd.Start()
}
