package agent

import (
	"fmt"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

// The todo list lives in the conversation itself: the latest todo_write
// call's arguments are the current list. Compaction copies the list into
// its summary message (after todoMarker), so it survives even when the
// call itself is summarized away.

const todoMarker = "\n\nCurrent todo list (kept from before compaction; update it with todo_write):\n"

// maxTodos bounds one list.
const maxTodos = 50

func todoDefinition() llm.Tool {
	return llm.Tool{
		Name: "todo_write",
		Description: "Keep a todo list for a multi-step task (3 or more steps): write the whole list each time, with each item's status. " +
			"Mark an item in_progress when you start it and done as soon as it is finished; keep exactly one in_progress while working. " +
			"The list survives context compaction, so it keeps long tasks on track. Skip it for simple questions and one-step changes.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"todos": map[string]any{
					"type":        "array",
					"description": "The full list, in order. It replaces the previous one.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"content": map[string]any{"type": "string", "description": "What to do, in a few words"},
							"status":  map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "done"}},
						},
						"required": []string{"content", "status"},
					},
				},
			},
			"required": []string{"todos"},
		},
	}
}

type todoItem struct {
	content, status string
}

// parseTodos validates todo_write arguments.
func parseTodos(args map[string]any) ([]todoItem, error) {
	raw, ok := args["todos"].([]any)
	if !ok {
		return nil, fmt.Errorf("todo_write: 'todos' must be an array of {content, status}")
	}
	if len(raw) > maxTodos {
		return nil, fmt.Errorf("todo_write: at most %d items", maxTodos)
	}
	var out []todoItem
	for i, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("todo_write: item %d is not an object", i+1)
		}
		content, _ := m["content"].(string)
		content = strings.Join(strings.Fields(content), " ")
		if content == "" {
			return nil, fmt.Errorf("todo_write: item %d has no content", i+1)
		}
		status, _ := m["status"].(string)
		switch status {
		case "pending", "in_progress", "done":
		case "completed":
			status = "done"
		case "":
			status = "pending"
		default:
			return nil, fmt.Errorf("todo_write: item %d has status %q; use pending, in_progress or done", i+1, status)
		}
		out = append(out, todoItem{content, status})
	}
	return out, nil
}

// TodoSummary is a one-line summary of todo_write arguments for display
// ("2/5 done · now: add tests"); "" when they don't parse.
func TodoSummary(args map[string]any) string {
	items, err := parseTodos(args)
	if err != nil {
		return ""
	}
	done, now := 0, ""
	for _, it := range items {
		switch it.status {
		case "done":
			done++
		case "in_progress":
			if now == "" {
				now = it.content
			}
		}
	}
	s := fmt.Sprintf("%d/%d done", done, len(items))
	if now != "" {
		s += " · now: " + now
	}
	return s
}

func renderTodos(items []todoItem) string {
	if len(items) == 0 {
		return "(empty)"
	}
	var b strings.Builder
	for _, it := range items {
		mark := "[ ]"
		switch it.status {
		case "done":
			mark = "[x]"
		case "in_progress":
			mark = "[~]"
		}
		fmt.Fprintf(&b, "%s %s\n", mark, it.content)
	}
	return strings.TrimRight(b.String(), "\n")
}

// writeTodos runs todo_write.
func writeTodos(call llm.ToolCall) outcome {
	items, err := parseTodos(call.Args)
	if err != nil {
		return outcome{err: err}
	}
	done := 0
	for _, it := range items {
		if it.status == "done" {
			done++
		}
	}
	return outcome{result: fmt.Sprintf("Todo list updated (%d/%d done):\n%s", done, len(items), renderTodos(items))}
}

// currentTodos returns the latest todo list in history as text ([x] done,
// [~] in progress, [ ] pending), or "" if there is none.
func currentTodos(history []llm.Message) string {
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		for j := len(m.ToolCalls) - 1; j >= 0; j-- {
			if c := m.ToolCalls[j]; c.Name == "todo_write" {
				if items, err := parseTodos(c.Args); err == nil {
					return renderTodos(items)
				}
			}
		}
		if m.Role == llm.RoleUser && strings.HasPrefix(m.Content, CompactedPrefix) {
			if _, list, ok := strings.Cut(m.Content, todoMarker); ok {
				return strings.TrimSpace(list)
			}
		}
	}
	return ""
}

func hasTodoCall(msgs []llm.Message) bool {
	for _, m := range msgs {
		for _, c := range m.ToolCalls {
			if c.Name == "todo_write" {
				return true
			}
		}
	}
	return false
}
