package pipeline

import (
	"context"
	"fmt"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/todo"
)

// Lines the host says, or shows, for a persona's todo call.
const (
	todoFailedLine     = "I couldn't do that."
	todoNoTextLine     = "I didn't catch what to add."
	todoNoItemLine     = "I didn't catch which item."
	todoEmptyLine      = "Your list is empty."
	todoReadFailedLine = "I couldn't read your todo list."
	todoSaveFailedLine = "I couldn't save your todo list."
	todoNotLiveNotice  = "A todo call arrived after its turn stopped, so the list was not changed."
)

// todoSpokenItems is how many items a reply reads aloud; the chat shows all.
const todoSpokenItems = 10

// todoOutcome is what the host did with one todo call. Line is spoken; Shown,
// when set, is what the chat and history keep in its place.
type todoOutcome struct {
	Todo    *brain.Todo
	Refusal string
	Result  string
	Line    string
	Shown   string
	Notice  string
}

// handleTodo settles the todo call a live turn ended at: it reads the list
// fresh, changes it at most once, and speaks one line of its own after
// whatever the persona had already said.
func (a *Agency) handleTodo(ctx context.Context, turn *turnConductor, metrics *turnMetrics) {
	p := a.pipeline
	call := metrics.todo
	out := a.decideTodo(ctx, metrics, call)
	if call != nil {
		if spoken := strings.TrimSpace(brain.CleanForVoice(call.Spoken)); spoken != "" {
			if !metrics.controlSpoken && out.Refusal != refusedNotLive {
				p.speakUnrecorded(ctx, turn, metrics, speakableFromResponse(p.gateForSpeech(spoken, metrics), responseMentionName(ctx)))
			}
			if metrics.routedSpeech != nil {
				*metrics.routedSpeech = append(*metrics.routedSpeech, spoken)
			}
		}
	}
	if out.Notice != "" {
		p.emit(events.Info{Message: out.Notice})
	}
	if out.Shown != "" {
		if metrics.routedSpeech != nil {
			*metrics.routedSpeech = append(*metrics.routedSpeech, out.Shown)
		}
		p.speakUnrecorded(ctx, turn, metrics, out.Line)
	} else if out.Line != "" {
		if err := p.speakStandalone(ctx, turn, metrics, out.Line); err != nil {
			p.emit(events.Info{Message: fmt.Sprintf("todo speech failed: %v", err)})
		}
	}
	state, message, action := controlApplied, out.Result, ""
	if out.Refusal != "" {
		state, message = controlRefused, out.Refusal
	}
	if call != nil {
		action = string(call.Action)
	}
	settled := a.routeDecisionEvent(RouteDecision{Kind: RouteTodo}, state, "", message)
	settled.Action = action
	p.emit(settled)
}

func (a *Agency) todoFile() string {
	if a.todoPath != "" {
		return a.todoPath
	}
	return config.TodoFile()
}

func (a *Agency) decideTodo(ctx context.Context, metrics *turnMetrics, call *brain.Todo) todoOutcome {
	out := todoOutcome{Todo: call}
	refuse := func(reason, line, notice string) todoOutcome {
		out.Refusal, out.Line, out.Notice = reason, line, notice
		return out
	}
	if ctx.Err() != nil || metrics.interrupted || metrics.speechStopped() {
		return refuse(refusedNotLive, "", todoNotLiveNotice)
	}
	if call == nil || call.Refusal == brain.TodoNotOffered {
		return refuse(string(brain.TodoNotOffered), todoFailedLine, "")
	}
	if call.Request == nil {
		if call.Refusal == brain.TodoMissing {
			if call.Action == brain.TodoAdd {
				return refuse(string(call.Refusal), todoNoTextLine, "")
			}
			return refuse(string(call.Refusal), todoNoItemLine, "")
		}
		return refuse(string(call.Refusal), todoFailedLine, "")
	}
	req := call.Request
	path := a.todoFile()
	failed := func(line string, err error) todoOutcome {
		a.pipeline.emit(events.Error{Stage: "todo", Message: err.Error()})
		return refuse("failed", line, "")
	}
	switch req.Action {
	case brain.TodoAdd:
		var added string
		list, err := todo.Update(path, func(l *todo.List) (bool, error) {
			added = l.Add(req.Text)
			return true, nil
		})
		if err != nil {
			return failed(todoSaveFailedLine, err)
		}
		out.Result, out.Line = "added", fmt.Sprintf("Added \"%s\". %s", added, todoCount(len(list.Open())))
	case brain.TodoList:
		list, err := todo.Read(path)
		if err != nil {
			return failed(todoReadFailedLine, err)
		}
		open := list.Open()
		out.Result = "listed"
		if len(open) == 0 {
			out.Line = todoEmptyLine
			break
		}
		count := strings.TrimSuffix(todoCount(len(open)), ".")
		out.Line = count + ". " + spokenItems(open)
		out.Shown = count + ":\n" + shownItems(open)
	case brain.TodoDone, brain.TodoRemove:
		var matches []todo.Match
		list, err := todo.Update(path, func(l *todo.List) (bool, error) {
			matches = l.Resolve(req.Item)
			if len(matches) != 1 {
				return false, nil
			}
			if req.Action == brain.TodoDone {
				return true, l.Done(matches[0].Number)
			}
			return true, l.Remove(matches[0].Number)
		})
		if err != nil {
			return failed(todoSaveFailedLine, err)
		}
		switch {
		case len(matches) == 0:
			out.Result = "not_found"
			if n, ok := todo.Number(req.Item); ok {
				out.Line = fmt.Sprintf("There's no number %d on your list.", n)
			} else {
				out.Line = fmt.Sprintf("I couldn't find \"%s\" on your list.", req.Item)
			}
		case len(matches) > 1:
			out.Result = "ambiguous"
			lead := fmt.Sprintf("More than one item matches \"%s\"", req.Item)
			out.Line = lead + ". " + spokenItems(matches) + " Which one?"
			out.Shown = lead + ":\n" + shownItems(matches) + "\nWhich one?"
		case req.Action == brain.TodoDone:
			out.Result, out.Line = "done", fmt.Sprintf("Ticked off \"%s\". %s", matches[0].Text, todoCount(len(list.Open())))
		default:
			out.Result, out.Line = "removed", fmt.Sprintf("Removed \"%s\". %s", matches[0].Text, todoCount(len(list.Open())))
		}
	}
	return out
}

func todoCount(n int) string {
	switch n {
	case 0:
		return "Your list is empty."
	case 1:
		return "You have 1 thing on your list."
	}
	return fmt.Sprintf("You have %d things on your list.", n)
}

// spokenItems reads the first todoSpokenItems items and says how many more
// there are.
func spokenItems(items []todo.Match) string {
	var b strings.Builder
	for i, item := range items {
		if i == todoSpokenItems {
			fmt.Fprintf(&b, "And %d more.", len(items)-i)
			break
		}
		fmt.Fprintf(&b, "%d, %s. ", item.Number, strings.TrimRight(item.Text, ".!?"))
	}
	return strings.TrimSpace(b.String())
}

func shownItems(items []todo.Match) string {
	lines := make([]string, len(items))
	for i, item := range items {
		lines[i] = fmt.Sprintf("%d. %s", item.Number, item.Text)
	}
	return strings.Join(lines, "\n")
}
