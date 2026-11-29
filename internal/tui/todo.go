package tui

import (
	"fmt"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// todoChecklist is a persona's working list as the chat shows it: a header
// line, then one line per item, the item in progress marked.
func todoChecklist(e events.TodoChanged) string {
	head := "todo · " + todoOwner(e)
	if len(e.Items) == 0 {
		return head + " · empty"
	}
	lines := []string{head}
	for _, item := range e.Items {
		lines = append(lines, todoMark(item.Status)+" "+item.Text)
	}
	return strings.Join(lines, "\n")
}

// todoSummary is the activity log's line for a changed list.
func todoSummary(e events.TodoChanged) string {
	done, now := 0, ""
	for _, item := range e.Items {
		switch item.Status {
		case "completed":
			done++
		case "in_progress":
			now = item.Text
		}
	}
	line := fmt.Sprintf("%s · %d of %d done", todoOwner(e), done, len(e.Items))
	if now != "" {
		line += " · now: " + now
	}
	return line
}

func todoOwner(e events.TodoChanged) string {
	if name := strings.TrimSpace(e.Name); name != "" {
		return name
	}
	return e.Persona
}

func todoMark(status string) string {
	switch status {
	case "completed":
		return "✓"
	case "in_progress":
		return "▸"
	}
	return "○"
}
