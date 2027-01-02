package brain

import (
	"cmp"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/skills"
)

// PromptElement names one component of what a provider's model actually sees.
type PromptElement string

const (
	// ElemPersona is the persona system prompt — who the agent is.
	ElemPersona PromptElement = "persona"
	// ElemEnvironment is grounding: user, working directory, host, OS, the
	// brain's model, installed models and today's date.
	ElemEnvironment PromptElement = "environment"
	// ElemBoundary is where a worker may go: its folder, or all but what is private.
	ElemBoundary PromptElement = "boundary"
	// ElemSkills is the progressive-disclosure skills menu.
	ElemSkills PromptElement = "skills"
	// ElemTools is the ollama tool-surface instruction (live route vs worker list).
	ElemTools PromptElement = "tools"
	// ElemTurn is the per-reply voice instruction ("2-3 sentences, no markdown").
	ElemTurn PromptElement = "turn"
	// ElemImages defines durable image replies across provider adapters.
	ElemImages PromptElement = "images"
	// ElemVocalCues names the sounds the persona's voice can perform. Other
	// voices drop or misread the brackets, so they never see it.
	ElemVocalCues PromptElement = "vocal_cues"
)

// Provider names used by the prompt policy.
const (
	providerOllama = "ollama"
	providerClaude = "claude"
	providerCursor = "cursor"
	providerGrok   = "grok"
	providerPi     = "pi"
)

// SystemPromptPolicy is the single source of truth for which elements a
// provider's prompt contains, and in what order.
//
// It exists because the providers had silently diverged: ollama received
// environment grounding but no turn instruction, while Claude and Grok received
// the turn instruction but no environment grounding. The same persona therefore
// behaved differently depending on which brain was selected, with nothing in the
// UI to explain why.
//
// The rule this encodes:
//
//	Elements that define the agent's personality and grounding are identical
//	across providers. Elements that adapt to a provider's native capabilities
//	are not, and each such exception must state its reason.
//
// There are two exceptions today — see SkillMenuApplies and ToolSurfaceApplies.
func SystemPromptPolicy(provider string, cfg *config.Config) []PromptElement {
	elems := []PromptElement{ElemPersona}
	if customAgent(cfg) {
		return append(elems, ElemTurn)
	}
	if environmentContextEnabled(cfg) {
		elems = append(elems, ElemEnvironment)
	}
	if workerBoundary(cfg) != "" || (cfg != nil && cfg.IsWorker) {
		elems = append(elems, ElemBoundary)
	}
	if ToolSurfaceApplies(provider, cfg) {
		elems = append(elems, ElemTools)
	}
	if SkillMenuApplies(provider) {
		elems = append(elems, ElemSkills)
	}
	elems = append(elems, ElemTurn, ElemImages)
	if performsVocalCues(cfg) {
		elems = append(elems, ElemVocalCues)
	}
	return elems
}

func performsVocalCues(cfg *config.Config) bool {
	return cfg != nil && !cfg.IsWorker && strings.EqualFold(strings.TrimSpace(cfg.TTSProvider), config.Drama3ProviderName)
}

// customAgent reports whether cfg is a speaking agent that runs on its own
// prompt and custom tools only.
func customAgent(cfg *config.Config) bool {
	return cfg != nil && cfg.CustomAgent && !cfg.IsWorker
}

// SkillMenuApplies reports whether a provider receives samantha's skills menu.
//
// **Deliberate asymmetry, not an oversight.** Claude, Cursor, and Grok run their
// own tool and skill routing; injecting samantha's progressive-disclosure
// catalog into their system prompt would duplicate a surface they already have,
// compete with their native tool selection, and spend system-prompt budget on
// instructions the model has a better mechanism for. Ollama has no such
// surface, so the menu is how skills reach it at all.
//
// If ollama's routing is ever replaced by native tool-calling, revisit this.
func SkillMenuApplies(provider string) bool {
	return normalizeProvider(provider) == providerOllama
}

// ToolSurfaceApplies reports whether a provider receives Obey Voice's tool list.
//
// **Deliberate asymmetry, not an oversight.** Claude, Cursor, and Grok run
// native tools; listing list_files/web_search in their system prompt made
// them invent harness calls they cannot make. Ollama's only tool surface is
// this block plus the JSON schemas, so it has to be accurate: route_only
// advertises route/spawn, legacy advertises the worker tools.
func ToolSurfaceApplies(provider string, cfg *config.Config) bool {
	if normalizeProvider(provider) != providerOllama {
		return false
	}
	return cfg == nil || cfg.VoiceToolsEnabled
}

// workerBoundary is the root a worker config is fenced to; empty for the
// live brain and for a worker with voice_worker_boundary off. Identical
// across providers on purpose: the fence is about where the worker runs, not
// which model it is.
func workerBoundary(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return strings.TrimSpace(cfg.WorkerBoundary)
}

// environmentContextEnabled reports whether machine grounding is included.
// Default is on; the config key exists for users who find the block noisy.
func environmentContextEnabled(cfg *config.Config) bool {
	if cfg == nil {
		return true
	}
	return cfg.EnvironmentContextEnabled
}

// SystemPromptInput carries the resolved text for each element.
type SystemPromptInput struct {
	Provider string
	Persona  string
	WorkDir  string
	Skills   []skills.Skill
	// Turn is the per-reply instruction. Whether it is appended to the system
	// prompt or to the user message is provider mechanics (see TurnGoesInSystemPrompt);
	// its *presence* is policy.
	Turn string
	Cfg  *config.Config
	// Installed is the brain's snapshot of its server's models, taken once
	// at construction. Re-listing per turn would let a pull or a reordered
	// response change the prompt prefix mid-conversation.
	Installed []InstalledModel
	// CustomTools names the tools a product or a user added, for the tool
	// paragraph of a provider that is offered them.
	CustomTools []string
	// Now dates the block; zero asks the clock.
	Now time.Time
}

// groundingFor decides which date, brain and installed-model lines the
// environment block carries.
func groundingFor(in SystemPromptInput, env Env) grounding {
	var g grounding
	if !env.OmitDate {
		now := in.Now
		if now.IsZero() {
			now = time.Now()
		}
		if env.Location != nil {
			now = now.In(env.Location)
		}
		g.date = now.Format(prompts.DateLayout)
	}
	if !env.OmitBrain {
		g.brain = brainLine(in.Provider, in.Cfg)
	}
	g.paths = pathMentionsLine(in.Cfg, in.WorkDir)
	switch {
	case normalizeProvider(in.Provider) != providerOllama:
		// Hosted providers' models are not installed anywhere to list.
	case in.Cfg != nil && in.Cfg.IsWorker:
		// A worker carries out one task; the live conversation is where model
		// choice is discussed, and a worker's context is the smaller one.
	case in.Cfg != nil && in.Cfg.RuntimeEnvSupplied:
		for _, name := range env.Models {
			g.models = append(g.models, InstalledModel{Name: name, Chat: true})
		}
	default:
		g.models = in.Installed
	}
	return g
}

// AssembleSystemPrompt builds a provider's system prompt from the shared policy,
// so every provider gets the same elements in the same order.
func AssembleSystemPrompt(in SystemPromptInput) string {
	var b strings.Builder
	for _, elem := range SystemPromptPolicy(in.Provider, in.Cfg) {
		switch elem {
		case ElemPersona:
			b.WriteString(in.Persona)
		case ElemEnvironment:
			b.WriteString("\n")
			env := Env{}
			if in.Cfg != nil {
				env = Env{
					User:      cmp.Or(strings.TrimSpace(in.Cfg.UserDisplayName), in.Cfg.RuntimeEnvUser),
					Hostname:  in.Cfg.RuntimeEnvHostname,
					OS:        in.Cfg.RuntimeEnvOS,
					Models:    in.Cfg.RuntimeEnvModels,
					Location:  in.Cfg.RuntimeEnvLocation,
					OmitDate:  in.Cfg.RuntimeEnvOmitDate,
					OmitBrain: in.Cfg.RuntimeEnvOmitBrain,
				}
			}
			b.WriteString(environmentContext(in.WorkDir, env, groundingFor(in, env)))
		case ElemBoundary:
			b.WriteString("\n")
			b.WriteString(BoundaryContext(workerBoundary(in.Cfg), in.WorkDir))
		case ElemTools:
			if surface := ToolSurfaceContext(in.Cfg, in.CustomTools...); surface != "" {
				b.WriteString(surface)
			}
		case ElemSkills:
			if sc := SkillContext(in.Skills); sc != "" {
				b.WriteString(sc)
			}
		case ElemImages:
			b.WriteString("\n\n" + systemPrompt(in.Cfg, "chat_images", nil))
		case ElemVocalCues:
			b.WriteString("\n\n" + systemPrompt(in.Cfg, "vocal_cues", nil))
		case ElemTurn:
			// Claude, Cursor, and Grok append the turn instruction to the user
			// message instead, so that the meta-turn override (OmitTurnInstruction)
			// can drop it per turn without rebuilding the system prompt.
			if TurnGoesInSystemPrompt(in.Provider) && strings.TrimSpace(in.Turn) != "" {
				b.WriteString("\n\n")
				b.WriteString(in.Turn)
			}
		}
	}
	return b.String()
}

// TurnGoesInSystemPrompt reports where the turn instruction is placed.
//
// Ollama rebuilds its system prompt per turn anyway, so the instruction rides
// there. Claude, Cursor, and Grok send a persistent system prompt and a fresh
// user message each turn, so appending it to the message is what lets a meta
// turn (/compact's summarize) drop it without disturbing the cached system
// prompt. Either way the model sees it — that is what the policy guarantees.
func TurnGoesInSystemPrompt(provider string) bool {
	return normalizeProvider(provider) == providerOllama
}

func applicationSkillEnabled(cfg *config.Config) bool {
	if cfg == nil {
		return true
	}
	if !cfg.SkillsEnabled {
		return false
	}
	for _, name := range cfg.SkillsDisabled {
		if strings.EqualFold(strings.TrimSpace(name), "obey-voice") {
			return false
		}
	}
	return true
}
