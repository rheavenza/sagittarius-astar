//go:build !windows

package sandbox

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestBackgroundJobOutputAndStop(t *testing.T) {
	j, err := StartBackground(context.Background(), "echo start; sleep 30; echo never", Options{})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var out string
	var off int64
	for time.Now().Before(deadline) && !strings.Contains(out, "start") {
		var s string
		s, off, _ = j.Read(off)
		out += s
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(out, "start") {
		t.Fatalf("no output: %q", out)
	}
	if running, _, _, _, _ := j.State(); !running {
		t.Fatal("job ended early")
	}
	j.Stop()
	running, _, _, _, stopped := j.State()
	if running || !stopped {
		t.Fatalf("after Stop: running=%v stopped=%v", running, stopped)
	}
	if s, _, _ := j.Read(off); strings.Contains(s, "never") {
		t.Fatal("job ran past Stop")
	}
}

func TestBackgroundJobExitAndBuffer(t *testing.T) {
	j, err := StartBackground(context.Background(), "head -c 1100000 /dev/zero | tr '\\0' x; exit 3", Options{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-j.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("job did not exit")
	}
	_, code, _, _, stopped := j.State()
	if code != 3 || stopped {
		t.Fatalf("code %d stopped %v", code, stopped)
	}
	out, next, dropped := j.Read(0)
	if len(out) != MaxJobBuffer || dropped != 1100000-MaxJobBuffer || next != 1100000 {
		t.Fatalf("len %d dropped %d next %d", len(out), dropped, next)
	}
	if _, err := StartBackground(context.Background(), "sudo true", Options{}); err == nil {
		t.Fatal("sudo accepted")
	}
}

func TestStopAllJobs(t *testing.T) {
	j, err := StartBackground(context.Background(), "sleep 30", Options{})
	if err != nil {
		t.Fatal(err)
	}
	StopAllJobs()
	if running, _, _, _, _ := j.State(); running {
		t.Fatal("still running")
	}
}
