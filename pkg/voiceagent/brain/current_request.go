package brain

import (
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
)

// requestClock dates the local-time line; tests replace it.
var requestClock = time.Now

// currentRequestContext belongs only to a new human conversational request.
// History is shared across personas, but selecting one does not assign it the
// unfinished requests in that history. Internal turns retain their own prompt
// contracts, and workers receive their explicit task brief instead.
func currentRequestContext(cfg *config.Config, opts StreamOptions) string {
	if !hasCurrentRequest(cfg, opts) {
		return ""
	}
	return "\n\n" + systemPrompt(cfg, "current-request", map[string]string{"agent_name": currentAgentName(cfg)})
}

// turnReminder is currentRequestReminder with the local time as it stood at
// the turn's first request. The line sits on the request itself, before the
// turn's tool calls, so a new minute during a tool loop would make every later
// round read the loop again. The todo list stays current: it changes only when
// the persona edits it.
func (o *OllamaBrain) turnReminder(opts StreamOptions) string {
	if !o.reminder.set || o.reminder.inputs != o.inputs {
		o.reminder.inputs, o.reminder.set, o.reminder.text = o.inputs, true, localTimeLine(o.cfg, opts)
	}
	return requestReplyLine(o.cfg, opts) + todoListLine(o.cfg, opts) + o.reminder.text
}

func currentRequestReminder(cfg *config.Config, opts StreamOptions) string {
	return requestReplyLine(cfg, opts) + todoListLine(cfg, opts) + localTimeLine(cfg, opts)
}

func requestReplyLine(cfg *config.Config, opts StreamOptions) string {
	if !hasCurrentRequest(cfg, opts) {
		return ""
	}
	return "\n\n" + systemPrompt(cfg, "current-request-reply", map[string]string{"agent_name": currentAgentName(cfg)})
}

// localTimeLine states the local date and time on a turn the host keeps
// timers for, so "at 3" can be understood. It sits beside the newest input,
// not in the system prompt, so the prompt prefix stays the same from minute
// to minute.
func localTimeLine(cfg *config.Config, opts StreamOptions) string {
	if cfg == nil || !cfg.VoiceTimers || !opts.Timers || customAgent(cfg) {
		return ""
	}
	now := requestClock()
	if cfg.RuntimeEnvLocation != nil {
		now = now.In(cfg.RuntimeEnvLocation)
	}
	return "\n\n" + systemPrompt(cfg, "local-time", map[string]string{"local_time": now.Format(prompts.DateLayout + ", 3:04 PM MST")})
}

func hasCurrentRequest(cfg *config.Config, opts StreamOptions) bool {
	if cfg == nil || strings.TrimSpace(cfg.ActivePersona) == "" {
		return false
	}
	if opts.Background || opts.AgentContinuation || opts.TransientHistory || opts.OmitTurnInstruction || opts.Discussion != nil ||
		cfg.IsWorker || customAgent(cfg) {
		return false
	}
	return true
}
