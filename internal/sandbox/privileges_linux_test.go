package sandbox

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

const showNNP = "grep NoNewPrivs /proc/self/status"

func TestWithoutPrivileges(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	ctx := WithoutPrivileges(context.Background())
	res, err := Execute(ctx, showNNP)
	if err != nil || !strings.Contains(res.Stdout, "\t1") {
		t.Fatalf("no_new_privs not set: %+v, %v", res, err)
	}
	if _, err := Execute(ctx, "cd /tmp && sudo id"); !errors.Is(err, ErrPrivileged) {
		t.Errorf("sudo: %v", err)
	}
	// sudo the check can't see: the kernel stops it.
	res, err = Execute(ctx, `s=su; "${s}do" -n id -u`)
	if err != nil || res.ExitCode == 0 {
		t.Errorf("hidden sudo ran: %+v, %v", res, err)
	}

	j, err := StartBackground(ctx, showNNP, Options{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-j.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("job never ended")
	}
	if out, _, _ := j.Read(0); !strings.Contains(out, "\t1") {
		t.Errorf("background job: %q", out)
	}
	if _, err := StartBackground(ctx, "sudo id", Options{}); err == nil {
		t.Errorf("background sudo: %v", err)
	}

	// The flag must not leak into aig's other threads, or sudo would stop
	// working for commands approved at the terminal.
	for range 50 {
		res, err := Execute(context.Background(), showNNP)
		if err != nil || !strings.Contains(res.Stdout, "\t0") {
			t.Fatalf("normal command is restricted: %+v, %v", res, err)
		}
	}
}
