package llm

import (
	"regexp"
	"strconv"
	"strings"
)

// Providers word "the request is longer than the model's context window"
// differently; these are the ones seen from OpenAI-compatible servers (vLLM,
// NIM, OpenAI, DeepSeek) and Gemini.
var (
	// overflowLimitRes capture the window (tokens) from the message.
	overflowLimitRes = []*regexp.Regexp{
		regexp.MustCompile(`(?i)maximum context length (?:is|of) (\d+)`),                             // OpenAI, vLLM, DeepSeek
		regexp.MustCompile(`(?i)maximum model length (?:is |of )?(\d+)`),                             // vLLM "decoder prompt … longer than the maximum model length of N"
		regexp.MustCompile(`(?i)max(?:imum)?[_ ]model[_ ]len(?:gth)?\D{0,20}(\d+)`),                  // max_model_len (8192)
		regexp.MustCompile(`(?i)maximum number of tokens allowed \((\d+)\)`),                         // Gemini
		regexp.MustCompile(`(?i)context (?:length|window|size) (?:of |is |limit (?:of |is )?)(\d+)`), // "context length of 8192"
		regexp.MustCompile(`(?i)exceeds? (?:the )?(?:max(?:imum)? )?(?:allowed )?(?:token |context )?(?:size|length|limit) (?:of )?(\d+)`),
	}
	overflowPhrases = []string{
		"context length", "context_length_exceeded", "context window", "maximum context",
		"prompt is too long", "input is too long", "too many tokens", "maximum model length",
		"max_model_len", "maximum number of tokens allowed", "reduce the length",
		"input token count", "tokens exceed", "exceeds the context", "allowed token size",
	}
)

// ContextOverflow reports whether err says the request did not fit the
// model's context window, and the window it names (0 when it names none).
func ContextOverflow(err error) (limit int, ok bool) {
	if err == nil {
		return 0, false
	}
	if code := HTTPStatus(err); code != 0 && code != 400 && code != 413 && code != 422 {
		return 0, false
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	for _, p := range overflowPhrases {
		if strings.Contains(low, p) {
			ok = true
			break
		}
	}
	if !ok {
		return 0, false
	}
	for _, re := range overflowLimitRes {
		if m := re.FindStringSubmatch(msg); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 1024 {
				return n, true
			}
		}
	}
	return 0, true
}
