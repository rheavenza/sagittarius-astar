package llm

import (
	"context"
	"errors"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func fakeClock(l *Limiter) *time.Time {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	return &now
}

func TestLimiterSlidingWindow(t *testing.T) {
	l := NewLimiter(3)
	now := fakeClock(l)
	for i := range 3 {
		if d := l.reserve(); d != 0 {
			t.Fatalf("request %d waited %s", i, d)
		}
		*now = now.Add(10 * time.Second)
	}
	// 3 requests at 0s, 10s, 20s; now 30s: the next slot frees at 60s.
	if d := l.reserve(); d != 30*time.Second {
		t.Fatalf("wait = %s, want 30s", d)
	}
	*now = now.Add(30 * time.Second)
	if d := l.reserve(); d != 0 {
		t.Fatalf("after the window moved: wait = %s", d)
	}
}

func TestLimiterPenalize(t *testing.T) {
	l := NewLimiter(40)
	now := fakeClock(l)
	// A 429 with no requests of our own: someone else spent the key's
	// budget, so wait one interval (60s / 40 = 1.5s).
	l.Penalize()
	if d := l.reserve(); d != 1500*time.Millisecond {
		t.Fatalf("wait = %s, want 1.5s", d)
	}
	*now = now.Add(1500 * time.Millisecond)
	if d := l.reserve(); d != 0 {
		t.Fatalf("wait = %s", d)
	}
	// With our own request 10s ago, wait for it to leave the window.
	*now = now.Add(10 * time.Second)
	l.Penalize()
	if d := l.reserve(); d != 50*time.Second {
		t.Fatalf("wait = %s, want 50s", d)
	}
}

func TestLimiterForSharesByKey(t *testing.T) {
	a := LimiterFor("nim||key-a", 40)
	if LimiterFor("nim||key-a", 20) != a || a.RPM() != 20 {
		t.Fatal("same key must share one limiter (with the latest rpm)")
	}
	if LimiterFor("nim||key-b", 40) == a {
		t.Fatal("different keys must not share a limiter")
	}
}

type stubProvider struct {
	calls int
	err   error
}

func (s *stubProvider) StreamChat(ctx context.Context, _ []Message, _ []Tool, ch chan<- string) ([]ToolCall, string, error) {
	defer close(ch)
	s.calls++
	return nil, "", s.err
}

func TestRateLimitedWaitsAndNotifies(t *testing.T) {
	l := NewLimiter(1)
	inner := &stubProvider{}
	p := RateLimited(inner, l)
	if _, _, err := p.StreamChat(context.Background(), nil, nil, make(chan string, 1)); err != nil {
		t.Fatal(err)
	}
	// The second request must wait about a minute: it is notified, then
	// gives up when its context ends, closing the token channel.
	var waited time.Duration
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ctx = WithWaitNotice(ctx, func(d time.Duration, rpm int) { waited = d })
	ch := make(chan string, 1)
	_, _, err := p.StreamChat(ctx, nil, nil, ch)
	if !errors.Is(err, context.DeadlineExceeded) || waited < 59*time.Second || inner.calls != 1 {
		t.Fatalf("err=%v waited=%s calls=%d", err, waited, inner.calls)
	}
	if _, open := <-ch; open {
		t.Fatal("token channel left open")
	}
}

func TestRateLimitedPenalizesOn429(t *testing.T) {
	l := NewLimiter(60)
	fakeClock(l)
	p := RateLimited(&stubProvider{err: &openai.APIError{HTTPStatusCode: 429}}, l)
	p.StreamChat(context.Background(), nil, nil, make(chan string, 1))
	if d := l.reserve(); d <= 0 {
		t.Fatal("a 429 must hold the next request")
	}
}
