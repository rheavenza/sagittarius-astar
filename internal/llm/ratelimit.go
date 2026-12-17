package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// rateWindow is the window a requests-per-minute limit counts over.
const rateWindow = time.Minute

// Limiter keeps one API key under a requests-per-minute limit: Wait blocks
// until a request fits in the last minute's budget. Clients that share a
// key share its Limiter (see LimiterFor), so a main agent and a subagent on
// the same key never exceed the limit together.
type Limiter struct {
	mu           sync.Mutex
	rpm          int
	sent         []time.Time // start times of requests in the last window, oldest first
	blockedUntil time.Time   // set after a 429: the provider says the budget is spent
	now          func() time.Time
}

// NewLimiter returns a limiter for rpm requests per minute (rpm > 0).
func NewLimiter(rpm int) *Limiter { return &Limiter{rpm: rpm, now: time.Now} }

var (
	limitersMu sync.Mutex
	limiters   = map[string]*Limiter{}
)

// LimiterFor returns the process-wide limiter for a key identity (any
// string; it is hashed, never stored), creating it or updating its rpm.
func LimiterFor(key string, rpm int) *Limiter {
	sum := sha256.Sum256([]byte(key))
	id := hex.EncodeToString(sum[:])
	limitersMu.Lock()
	defer limitersMu.Unlock()
	l := limiters[id]
	if l == nil {
		l = NewLimiter(rpm)
		limiters[id] = l
	}
	l.mu.Lock()
	l.rpm = rpm
	l.mu.Unlock()
	return l
}

// RPM is the limit in requests per minute.
func (l *Limiter) RPM() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rpm
}

// reserve claims a slot and returns 0, or returns how long to wait before
// trying again.
func (l *Limiter) reserve() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cut := now.Add(-rateWindow)
	i := 0
	for i < len(l.sent) && !l.sent[i].After(cut) {
		i++
	}
	l.sent = l.sent[i:]
	if l.blockedUntil.After(now) {
		return l.blockedUntil.Sub(now)
	}
	if len(l.sent) < l.rpm {
		l.sent = append(l.sent, now)
		return 0
	}
	return l.sent[0].Add(rateWindow).Sub(now)
}

// Wait blocks until a request may be sent, or ctx ends. notify, if not
// nil, is called once with the expected wait before blocking.
func (l *Limiter) Wait(ctx context.Context, notify func(time.Duration)) error {
	notified := false
	for {
		d := l.reserve()
		if d <= 0 {
			return nil
		}
		if !notified && notify != nil {
			notify(d)
			notified = true
		}
		t := time.NewTimer(d)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
	}
}

// Penalize records a 429 from the provider: the key's budget is spent
// (perhaps by another program using it), so hold requests until a slot of
// the window frees up, at least one request interval and at most a minute.
func (l *Limiter) Penalize() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	d := rateWindow / time.Duration(max(l.rpm, 1))
	if len(l.sent) > 0 {
		d = max(d, l.sent[0].Add(rateWindow).Sub(now))
	}
	d = min(d, rateWindow)
	if until := now.Add(d); until.After(l.blockedUntil) {
		l.blockedUntil = until
	}
}

type waitNoticeKey struct{}

// WithWaitNotice returns a context whose rate-limited StreamChat calls
// report an upcoming wait to fn (for a "waiting for the rate limit" notice).
func WithWaitNotice(ctx context.Context, fn func(wait time.Duration, rpm int)) context.Context {
	return context.WithValue(ctx, waitNoticeKey{}, fn)
}

// RateLimited wraps p so every request first waits for l. A nil l returns
// p unchanged.
func RateLimited(p Provider, l *Limiter) Provider {
	if l == nil || p == nil {
		return p
	}
	return &limitedProvider{Provider: p, l: l}
}

type limitedProvider struct {
	Provider
	l *Limiter
}

// Unwrap returns the wrapped client.
func (p *limitedProvider) Unwrap() Provider { return p.Provider }

func (p *limitedProvider) StreamChat(ctx context.Context, messages []Message, tools []Tool, tokenChan chan<- string) ([]ToolCall, string, error) {
	var notify func(time.Duration)
	if fn, ok := ctx.Value(waitNoticeKey{}).(func(time.Duration, int)); ok && fn != nil {
		rpm := p.l.RPM()
		notify = func(d time.Duration) { fn(d, rpm) }
	}
	if err := p.l.Wait(ctx, notify); err != nil {
		close(tokenChan)
		return nil, "", err
	}
	calls, reasoning, err := p.Provider.StreamChat(ctx, messages, tools, tokenChan)
	if HTTPStatus(err) == 429 {
		p.l.Penalize()
	}
	return calls, reasoning, err
}
