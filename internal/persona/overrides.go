package persona

import (
	"strconv"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// overrideProbe is a value no profile field could produce. A key that still
// holds it after Apply ran was not written; a key that lost it was.
const overrideProbe = "\x00persona-override-probe"

// personaRoutes is the universe of config keys Apply may overwrite: the right
// column of the persona routing table, in the order the profile's own fields
// appear. It is a list of accessors and nothing else — which keys a given
// profile actually claims is decided by running Apply, so a badge can never
// disagree with the runtime the way a second copy of the routing conditions
// eventually would.
var personaRoutes = []struct {
	key   string
	read  func(*config.Config) string
	write func(*config.Config, string)
}{
	{"agent_name", func(c *config.Config) string { return c.AgentName },
		func(c *config.Config, v string) { c.AgentName = v }},
	{"persona", func(c *config.Config) string { return c.Persona },
		func(c *config.Config, v string) { c.Persona = v }},
	{"active_persona", func(c *config.Config) string { return c.ActivePersona },
		func(c *config.Config, v string) { c.ActivePersona = v }},
	{"brain_provider", func(c *config.Config) string { return c.BrainProvider },
		func(c *config.Config, v string) { c.BrainProvider = v }},
	{"ollama_model", func(c *config.Config) string { return c.OllamaModel },
		func(c *config.Config, v string) { c.OllamaModel = v }},
	{"grok_model", func(c *config.Config) string { return c.GrokModel },
		func(c *config.Config, v string) { c.GrokModel = v }},
	{"claude_model", func(c *config.Config) string { return c.ClaudeModel },
		func(c *config.Config, v string) { c.ClaudeModel = v }},
	{"obey_provider", func(c *config.Config) string { return c.ObeyProvider },
		func(c *config.Config, v string) { c.ObeyProvider = v }},
	{"obey_model", func(c *config.Config) string { return c.ObeyModel }, func(c *config.Config, v string) { c.ObeyModel = v }},
	{"codex_model", func(c *config.Config) string { return c.CodexModel },
		func(c *config.Config, v string) { c.CodexModel = v }},
	{"muse_spark_model", func(c *config.Config) string { return c.MuseSparkModel },
		func(c *config.Config, v string) { c.MuseSparkModel = v }},
	{"cursor_model", func(c *config.Config) string { return c.CursorModel },
		func(c *config.Config, v string) { c.CursorModel = v }},
	{"pi_model", func(c *config.Config) string { return c.PiModel },
		func(c *config.Config, v string) { c.PiModel = v }},
	{"voice_worker_provider", func(c *config.Config) string { return c.VoiceWorkerProvider },
		func(c *config.Config, v string) { c.VoiceWorkerProvider = v }},
	{"voice_worker_model", func(c *config.Config) string { return c.VoiceWorkerModel },
		func(c *config.Config, v string) { c.VoiceWorkerModel = v }},
	{"voice_worker_ollama_host", func(c *config.Config) string { return c.VoiceWorkerOllamaHost },
		func(c *config.Config, v string) { c.VoiceWorkerOllamaHost = v }},
	{"voice_router_tools", func(c *config.Config) string { return c.VoiceRouterTools },
		func(c *config.Config, v string) { c.VoiceRouterTools = v }},
	{"ollama_num_ctx", func(c *config.Config) string { return readProbeInt(c.OllamaNumCtx) },
		func(c *config.Config, v string) { c.OllamaNumCtx = writeProbeInt(v) }},
	{"continuity_num_ctx_ceil", func(c *config.Config) string { return readProbeInt(c.ContinuityNumCtxCeil) },
		func(c *config.Config, v string) { c.ContinuityNumCtxCeil = writeProbeInt(v) }},
	{"compact_model", func(c *config.Config) string { return c.CompactModel },
		func(c *config.Config, v string) { c.CompactModel = v }},
	{"tts_provider", func(c *config.Config) string { return c.TTSProvider },
		func(c *config.Config, v string) { c.TTSProvider = v }},
	{"tts_voice", func(c *config.Config) string { return c.TTSVoice },
		func(c *config.Config, v string) { c.TTSVoice = v }},
	{"qwen_tts_voice", func(c *config.Config) string { return c.QwenTTSVoice },
		func(c *config.Config, v string) { c.QwenTTSVoice = v }},
	{"audio8_voice", func(c *config.Config) string { return c.Audio8Voice },
		func(c *config.Config, v string) { c.Audio8Voice = v }},
	{"drama3_voice", func(c *config.Config) string { return c.Drama3Voice },
		func(c *config.Config, v string) { c.Drama3Voice = v }},
	{"openai_speech_voice", func(c *config.Config) string { return c.OpenAISpeechVoice },
		func(c *config.Config, v string) { c.OpenAISpeechVoice = v }},
	{"qwen_tts_model_tier", func(c *config.Config) string { return c.QwenTTSModelTier },
		func(c *config.Config, v string) { c.QwenTTSModelTier = v }},
}

// workerBoundaryKey is on or off, which leaves no value to probe with, so it
// is not in personaRoutes.
const workerBoundaryKey = "voice_worker_boundary"

// overrideProbeInt stands for overrideProbe in an int key: no window is
// negative.
const overrideProbeInt = -1

func readProbeInt(n int) string {
	if n == overrideProbeInt {
		return overrideProbe
	}
	return strconv.Itoa(n)
}

func writeProbeInt(v string) int {
	if v == overrideProbe {
		return overrideProbeInt
	}
	n, _ := strconv.Atoi(v)
	return n
}

// routingKeys are the two keys Apply reads back while routing the others: the
// model key depends on the effective brain provider and the voice key on the
// effective TTS provider. They are probed in a second pass so the first pass
// keeps the real providers and therefore the real routing.
var routingKeys = map[string]bool{"brain_provider": true, "tts_provider": true}

// OverriddenKeys returns the config keys Apply would overwrite for p, given the
// effective providers in cfg. Apply and OverriddenKeys are derived from one
// routing table — a badge that disagrees with the runtime is worse than none.
//
// A key counts as overridden when the profile writes it, even when it writes
// the value the config already holds: the point of the badge is that the
// persona decides this key, not that today's two values differ.
//
// cfg must be the un-overlaid config (config.LoadRaw), which is what
// `config get` reports. cfg is never mutated.
func OverriddenKeys(cfg *config.Config, p *Profile) []string {
	if cfg == nil || p == nil {
		return nil
	}
	written := probeWrites(cfg, p, func(key string) bool { return !routingKeys[key] })
	for key := range probeWrites(cfg, p, func(key string) bool { return routingKeys[key] }) {
		written[key] = true
	}

	out := make([]string, 0, len(written))
	for _, route := range personaRoutes {
		if written[route.key] {
			out = append(out, route.key)
		}
	}
	if p.Brain.WorkerBoundary != nil {
		out = append(out, workerBoundaryKey)
	}
	if p.Brain.WorkerTiers.HasOverrides() && cfg.VoiceWorkers != nil && cfg.VoiceWorkers.Mode == config.WorkerModeTiered {
		out = append(out, "brain.worker_tiers")
	}
	return out
}

// probeProfileKeys stamps the probe value on every selected key, runs Apply,
// and reports which of them Apply replaced.
func probeWrites(cfg *config.Config, p *Profile, selected func(string) bool) map[string]bool {
	probe := *cfg
	for _, route := range personaRoutes {
		if selected(route.key) {
			route.write(&probe, overrideProbe)
		}
	}
	Apply(&probe, p)

	written := map[string]bool{}
	for _, route := range personaRoutes {
		if selected(route.key) && route.read(&probe) != overrideProbe {
			written[route.key] = true
		}
	}
	return written
}

// OverridableKeys returns every key a persona could override, in routing-table
// order. It is the universe the schema's persona_overridable flag describes.
func OverridableKeys() []string {
	out := make([]string, 0, len(personaRoutes)+1)
	for _, route := range personaRoutes {
		out = append(out, route.key)
	}
	return append(out, workerBoundaryKey)
}
