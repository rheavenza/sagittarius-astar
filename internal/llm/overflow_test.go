package llm

import (
	"errors"
	"testing"
)

func TestContextOverflow(t *testing.T) {
	cases := []struct {
		msg   string
		limit int
		ok    bool
	}{
		{"This model's maximum context length is 8192 tokens. However, you requested 9000 tokens (9000 in the messages, 0 in the completion).", 8192, true},
		{"The decoder prompt (length 40000) is longer than the maximum model length of 32768.", 32768, true},
		{"The input token count (1200000) exceeds the maximum number of tokens allowed (1048576).", 1048576, true},
		{"Input length 9000 exceeds maximum allowed token size 8192", 8192, true},
		{"error, status code: 400, message: context_length_exceeded", 0, true},
		{"prompt is too long", 0, true},
		{"rate limited", 0, false},
		{"invalid tool schema", 0, false},
	}
	for _, c := range cases {
		limit, ok := ContextOverflow(errors.New(c.msg))
		if limit != c.limit || ok != c.ok {
			t.Errorf("%q: got (%d, %v), want (%d, %v)", c.msg, limit, ok, c.limit, c.ok)
		}
	}
	if _, ok := ContextOverflow(nil); ok {
		t.Error("nil error is an overflow")
	}
}
