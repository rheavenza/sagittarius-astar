package tui

// Markdown while streaming: the completed blocks of the live answer are
// rendered with glamour as soon as they are complete, and only the block
// still being written is shown raw. The final render replaces all of it
// when the message ends, so small differences don't last.

import "strings"

// stableCut returns the length of the prefix of s made of complete
// markdown blocks: up to the last blank line, or closing code fence, that
// is not inside a code fence.
func stableCut(s string) int {
	inFence := false
	cut, pos := 0, 0
	for {
		nl := strings.IndexByte(s[pos:], '\n')
		if nl < 0 {
			return cut // the last line is still being written
		}
		line := strings.TrimSpace(s[pos : pos+nl])
		end := pos + nl + 1
		switch {
		case strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~"):
			inFence = !inFence
			if !inFence {
				cut = end
			}
		case !inFence && line == "":
			cut = end
		}
		pos = end
	}
}

// liveMarkdown renders the streamed content c for display.
func (m *Model) liveMarkdown(s *streamState, c string) string {
	cut := stableCut(c)
	if cut != s.mdCut {
		s.mdCut = cut
		s.mdRendered = ""
		if cut > 0 && m.renderer != nil {
			if r, err := m.renderer.Render(c[:cut]); err == nil {
				s.mdRendered = strings.TrimRight(r, "\n")
			} else {
				s.mdRendered = c[:cut]
			}
		}
	}
	tail := strings.TrimLeft(c[cut:], "\n")
	if tail != "" {
		// Match glamour's left margin.
		tail = "  " + strings.ReplaceAll(tail, "\n", "\n  ")
	}
	switch {
	case s.mdRendered == "":
		return tail
	case tail == "":
		return s.mdRendered
	}
	return s.mdRendered + "\n" + tail
}
