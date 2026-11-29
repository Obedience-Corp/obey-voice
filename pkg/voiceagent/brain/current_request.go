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

func currentRequestReminder(cfg *config.Config, opts StreamOptions) string {
	reminder := ""
	if hasCurrentRequest(cfg, opts) {
		reminder = "\n\n" + systemPrompt(cfg, "current-request-reply", map[string]string{"agent_name": currentAgentName(cfg)})
	}
	return reminder + todoListLine(cfg, opts) + localTimeLine(cfg, opts)
}

// localTimeLine states the local date and time on a turn the host keeps
// timers for, so "at 3" can be understood. It sits beside the newest input,
// not in the system prompt, so the prompt prefix stays the same from minute
// to minute.
func localTimeLine(cfg *config.Config, opts StreamOptions) string {
	if cfg == nil || !cfg.VoiceTimers || !opts.Timers {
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
		cfg.IsWorker {
		return false
	}
	return true
}
