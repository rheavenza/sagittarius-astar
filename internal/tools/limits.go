package tools

import "context"

// Limits sizes what read-heavy tools return, so that a model with a small
// context window gets smaller reads and search results. The agent derives it
// from the window and passes it in the context of each call.
type Limits struct {
	// ReadBytes caps one read_file answer (text, outline or symbol). A file
	// larger than about this, read without a range, is outlined instead.
	ReadBytes int
	// SearchBytes caps a rendered search_regex result.
	SearchBytes int
}

// DefaultLimits are the limits for large windows.
var DefaultLimits = Limits{ReadBytes: maxReadBytes, SearchBytes: maxSearchOutput}

type limitsKey struct{}

// WithLimits returns ctx carrying l for the tools run with it.
func WithLimits(ctx context.Context, l Limits) context.Context {
	return context.WithValue(ctx, limitsKey{}, l)
}

// limitsFrom returns the limits in ctx, filling in defaults.
func limitsFrom(ctx context.Context) Limits {
	l, _ := ctx.Value(limitsKey{}).(Limits)
	if l.ReadBytes <= 0 || l.ReadBytes > maxReadBytes {
		l.ReadBytes = maxReadBytes
	}
	if l.SearchBytes <= 0 || l.SearchBytes > maxSearchOutput {
		l.SearchBytes = maxSearchOutput
	}
	return l
}
