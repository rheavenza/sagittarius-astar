package secrets

import (
	"errors"
	"testing"
	"time"
)

type slowStore struct{ MapStore }

func (s *slowStore) Get(string) (string, error) { time.Sleep(time.Second); return "late", nil }

func TestGetSetDelete(t *testing.T) {
	t.Setenv(DisableEnv, "")
	m := &MapStore{}
	defer Use(m)()

	if _, err := Get("nim"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get on empty store: %v, want ErrNotFound", err)
	}
	if err := Set("nim", "nvapi-1"); err != nil {
		t.Fatal(err)
	}
	// Set drops the cached miss.
	if v, err := Get("nim"); err != nil || v != "nvapi-1" {
		t.Fatalf("Get = %q, %v", v, err)
	}
	if err := Set("Bad Name", "x"); err == nil {
		t.Fatal("Set accepted an invalid name")
	}
	if err := Delete("nim"); err != nil {
		t.Fatal(err)
	}
	if err := Delete("nim"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete: %v, want ErrNotFound", err)
	}
	if _, err := Get("nim"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete: %v", err)
	}
}

func TestCacheExpires(t *testing.T) {
	t.Setenv(DisableEnv, "")
	m := &MapStore{M: map[string]string{"gemini": "a"}}
	defer Use(m)()
	clock := time.Unix(0, 0)
	now = func() time.Time { return clock }
	defer func() { now = time.Now }()

	if v, _ := Get("gemini"); v != "a" {
		t.Fatalf("Get = %q", v)
	}
	m.M["gemini"] = "b" // changed by another process
	if v, _ := Get("gemini"); v != "a" {
		t.Fatalf("cached Get = %q, want a", v)
	}
	clock = clock.Add(cacheTTL + time.Second)
	if v, _ := Get("gemini"); v != "b" {
		t.Fatalf("Get after TTL = %q, want b", v)
	}
}

func TestUnavailable(t *testing.T) {
	t.Setenv(DisableEnv, "")
	defer Use(&MapStore{Err: errors.New("dbus: no session bus")})()
	if _, err := Get("nim"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Get: %v, want ErrUnavailable", err)
	}
	if err := Set("nim", "x"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Set: %v, want ErrUnavailable", err)
	}
}

func TestDisabledByEnv(t *testing.T) {
	defer Use(&MapStore{M: map[string]string{"nim": "x"}})()
	t.Setenv(DisableEnv, "1")
	if _, err := Get("nim"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Get with %s=1: %v, want ErrUnavailable", DisableEnv, err)
	}
}

func TestTimeout(t *testing.T) {
	t.Setenv(DisableEnv, "")
	defer Use(&slowStore{})()
	prev := Timeout
	Timeout = 20 * time.Millisecond
	defer func() { Timeout = prev }()
	if _, err := Get("nim"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Get on a hung store: %v, want ErrUnavailable", err)
	}
}
