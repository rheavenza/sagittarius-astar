package remote

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestRecoveryCodes(t *testing.T) {
	p := newPublicRelay(t)
	ctx := context.Background()
	old, err := p.admin.NewRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := p.admin.NewRecovery(ctx)
	if err != nil || len(rec.Codes) != RecoveryCodes || rec.URL != testPublicURL {
		t.Fatalf("recovery = %+v, %v", rec, err)
	}
	for _, c := range rec.Codes {
		if !regexp.MustCompile(`^([0-9A-HJKMNP-TV-Z]{4}-){3}[0-9A-HJKMNP-TV-Z]{4}$`).MatchString(c) {
			t.Errorf("code format %q", c)
		}
	}
	use := func(code string) *phone {
		d := newTestDevice(t)
		return p.connect(t, func(n string) Frame {
			return Frame{Type: TypePair, Code: code, Key: d.pub(), Sig: d.sign("relay.example.com", n)}
		})
	}
	// As typed on a phone: lower case, spaces instead of dashes.
	use(" "+strings.ToLower(strings.ReplaceAll(rec.Codes[0], "-", " "))).until("paired", func(f Frame) bool { return f.Type == TypePaired })
	use(rec.Codes[0]).refused("not valid")                     // once only
	use(old.Codes[0]).refused("not valid")                     // replaced
	use(strings.Repeat("0", recoveryLen)).refused("not valid") // wrong
	use(hashRecovery(rec.Codes[1])).refused("not valid")       // the stored form is no code
	if r, err := p.admin.Recovery(ctx); err != nil || r.Left != RecoveryCodes-1 || r.Codes != nil {
		t.Errorf("left = %+v, %v", r, err)
	}

	// Used codes stay used after a restart, and none is stored readable.
	again, err := OpenDevices(p.devices.path)
	if err != nil || again.RecoveryLeft() != RecoveryCodes-1 {
		t.Fatalf("reloaded: %v", err)
	}
	b, _ := os.ReadFile(p.devices.recoveryPath)
	if strings.Contains(string(b), rec.Codes[1]) || strings.Contains(string(b), strings.ReplaceAll(rec.Codes[1], "-", "")) {
		t.Error("a code is stored in clear")
	}
	if fi, _ := os.Stat(p.devices.recoveryPath); fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("file mode %v", fi.Mode())
	}
	if _, err := (Admin{Relay: p.public.URL, Token: p.token}).NewRecovery(ctx); err == nil {
		t.Error("codes can be made from the public side")
	}
}

func TestRecoveryCodeSurvivesBadSignatureAndNeedsStorage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	s, _ := OpenDevices(filepath.Join(dir, "d.json"))
	codes, err := s.NewRecovery()
	if err != nil {
		t.Fatal(err)
	}
	d := newTestDevice(t)
	if _, err := s.Pair(codes[0], "x", d.pub(), "h", "n", d.sign("h", "other")); err == nil || s.RecoveryLeft() != RecoveryCodes {
		t.Fatalf("bad signature: %v, %d left", err, s.RecoveryLeft())
	}
	// If its use can't be recorded, the code must not work.
	good := s.recoveryPath
	blocked := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(blocked, nil, 0o600)
	s.recoveryPath = filepath.Join(blocked, "r.json")
	if _, err := s.Pair(codes[0], "x", d.pub(), "h", "n", d.sign("h", "n")); err == nil || len(s.List()) != 0 {
		t.Fatalf("paired without recording the code: %v", err)
	}
	s.recoveryPath = good
	if _, err := s.Pair(codes[0], "x", d.pub(), "h", "n", d.sign("h", "n")); err != nil {
		t.Fatal(err)
	}
	if DeviceIdle != 90*24*time.Hour {
		t.Error("the README says 90 days")
	}
}
