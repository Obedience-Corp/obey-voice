package brain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/skills"
	"github.com/ollama/ollama/api"
)

// loadSkillsCatalog returns the Agent Skills catalog when skills_enabled is
// true; otherwise an empty catalog. Discovery uses the working directory and
// nearest workspace ancestor, then the configured Obey Voice skills_dir.
// Shared ~/.agents/skills is never imported implicitly. .claude/skills is
// intentionally not scanned — Claude Code owns that path. Missing dirs yield
// empty contributions, not errors.
// SkillsCatalogFor exposes the loader the ollama brain uses, so the CLI preview
// renders the same catalog the model sees rather than a re-derived one.
func SkillsCatalogFor(ctx context.Context, cfg *config.Config, workDir string) ([]skills.Skill, error) {
	return loadSkillsCatalog(ctx, cfg, workDir)
}

func loadSkillsCatalog(ctx context.Context, cfg *config.Config, workDir string) ([]skills.Skill, error) {
	if cfg == nil || !cfg.SkillsEnabled || customAgent(cfg) {
		return nil, nil
	}
	configured := cfg.SkillsDir
	if configured == "" {
		configured = config.SkillsDir()
	}
	dirs := skills.DefaultSearchPaths(config.SkillsProjectDir(cfg, workDir), configured)
	catalog, err := skills.Loader{Dirs: dirs, Disabled: cfg.SkillsDisabled, Builtins: true}.Catalog(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading skills: %w", err)
	}
	return catalog, nil
}

// refreshSystemPrompt re-reads persona YAML before a request. Reassembly
// remains deterministic: unchanged files produce the same system prefix, while
// edits become visible without restarting the conversation.
func (o *OllamaBrain) refreshSystemPrompt(onWarn func(message string)) {
	if o.personaReloader == nil {
		return
	}
	persona, changed, err := o.personaReloader.resolve(o.cfg)
	if err != nil && onWarn != nil {
		onWarn(err.Error())
	}
	if changed {
		o.systemPrompt = persona
	}
	// Equal content preserves the provider's prefix cache. Application YAML is
	// resolved separately for relevant requests by buildMessagesForTurn.
	o.setFullSystemPrompt(assembleSystemPrompt(o.systemPrompt, o.workDir, o.skills, o.turnInstruction, o.cfg, o.installed, o.customTools.names()...))
}

// setFullSystemPrompt publishes a rebuilt prompt to a Warmup that may be
// reading it from its own goroutine.
func (o *OllamaBrain) setFullSystemPrompt(prompt string) {
	o.stateMu.Lock()
	o.fullSystemPrompt = prompt
	o.stateMu.Unlock()
}

// assembleSystemPrompt combines the resolved persona, application YAML,
// environment and skill catalog. Unchanged inputs yield byte-identical output.
func assembleSystemPrompt(personaPrompt, workDir string, catalog []skills.Skill, turn string, cfg *config.Config, installed []InstalledModel, customTools ...string) string {
	return AssembleSystemPrompt(SystemPromptInput{
		Provider:    providerOllama,
		Persona:     personaPrompt,
		WorkDir:     workDir,
		Skills:      catalog,
		Turn:        turn,
		Cfg:         cfg,
		Installed:   installed,
		CustomTools: customTools,
	})
}

// buildMessages assembles one chat request: the resolved system prompt, the
// full retained history (trimHistory owns the bound), and — when skills
// activated for this turn — their context spliced onto the latest user
// message. Splicing at the tail keeps every earlier token byte-identical
// across requests, so the server's prefix cache re-processes only the new
// turn instead of the whole transcript.
func (o *OllamaBrain) buildMessages(skillCtx string) []api.Message {
	return o.buildMessagesForTurn(skillCtx, false)
}

func (o *OllamaBrain) buildMessagesForTurn(skillCtx string, agentContinuation bool, options ...StreamOptions) []api.Message {
	view := turnView{prompt: o.fullSystemPrompt, history: o.history, working: o.working, recall: o.recallNotes(), reminder: o.turnReminder}
	if len(options) > 0 && !agentContinuation {
		o.keepSentLines(view, options[0])
	}
	return o.buildMessagesFrom(view, skillCtx, agentContinuation, options...)
}

// keepSentLines records the lines a request sets after the newest input once
// the turn has a tool result. Taken off at the next input, they would change
// the message before the whole tool exchange, and the server would read the
// exchange again. A turn without one is short to read again, so its lines go.
func (o *OllamaBrain) keepSentLines(view turnView, opts StreamOptions) {
	lastUser := lastUserIndex(o.history)
	if lastUser < 0 || lastUser >= len(o.working) || o.history[lastUser].Role != "user" || !slices.ContainsFunc(o.history[lastUser+1:], workResult) {
		return
	}
	o.working[lastUser].SentLines = o.groupLine() + o.reminderLines(view, opts, true)
}

// workResult is a tool result other than the route call's.
func workResult(m api.Message) bool {
	return m.Role == "tool" && m.ToolName != "route"
}

// groupLine keeps the selected responder explicit beside the newest input.
// Small models otherwise continue the last quoted agent's voice even with a
// correct group roster in the leading system message. This stays on the
// request projection, never in canonical user text.
func (o *OllamaBrain) groupLine() string {
	if !o.groupModeEnabled() || o.cfg == nil {
		return ""
	}
	line := groupReplyInstruction(o.cfg, o.cfg.AgentName)
	o.stateMu.Lock()
	speakers := append([]string(nil), o.groupSpeakers...)
	o.stateMu.Unlock()
	if len(speakers) > 0 {
		encoded, _ := json.Marshal(speakers)
		line += "\n\n[" + systemPrompt(o.cfg, "group-spoken", map[string]string{"spoken_agents": string(encoded)}) + "]"
	}
	return line
}

// reminderLines place the human request boundary, todo list and local time
// beside the actual input as well as in system context. Never add competing
// text to a native recording.
func (o *OllamaBrain) reminderLines(view turnView, opts StreamOptions, withOptions bool) string {
	if !withOptions || o.audioResolver != nil && opts.Utterance != nil {
		return ""
	}
	if view.reminder != nil {
		return view.reminder(opts)
	}
	return currentRequestReminder(o.cfg, opts)
}

// turnView is the conversation state a request is built from. A live turn
// passes the brain's own; Warmup passes a snapshot, because it runs on its own
// goroutine.
type turnView struct {
	prompt  string
	history []api.Message
	working []Turn
	recall  string
	// reminder gives the line beside the current request; nil builds it anew.
	reminder func(StreamOptions) string
}

func (o *OllamaBrain) buildMessagesFrom(view turnView, skillCtx string, agentContinuation bool, options ...StreamOptions) []api.Message {
	history, working := view.history, view.working
	msgs := make([]api.Message, 0, len(history)+1)
	system := view.prompt + o.conversationIdentityGuidance()
	opts := StreamOptions{AgentContinuation: agentContinuation}
	if len(options) > 0 {
		opts = options[0]
	}
	system += currentRequestContext(o.cfg, opts)
	lastUser := lastUserIndex(history)
	if o.audioResolver != nil && lastUser >= 0 && lastUser < len(working) && working[lastUser].Utterance != nil && len(history[lastUser].Images) > 0 {
		system += "\n\nThe user request is in the attached recording. Answer the speaker's request. The persona examples illustrate style; do not repeat them or claim an action unless its tool result confirms it."
	}
	if !agentContinuation && lastUser >= 0 {
		_, input := decodeOllamaUser(history[lastUser].Content)
		if lastUser < len(working) {
			input = withoutImageNotes(input, working[lastUser].Attachments)
		}
		if app := ApplicationRequestContext(o.cfg, providerOllama, input); app != "" {
			system += "\n\n" + app
		}
	}
	if agentContinuation {
		system += "\n" + systemPrompt(o.cfg, "peer-reply", nil)
	}
	msgs = append(msgs, api.Message{Role: "system", Content: system})
	extras, _ := o.carried(history, working)
	// shared marks the other speakers' turns and current the message being
	// answered, both by position in msgs.
	shared, current := map[int]bool{}, map[int]bool{}
	for i, m := range history {
		if i == lastUser && view.recall != "" {
			msgs = append(msgs, recallMessages(view.recall)...)
		}
		if m.Role == ollamaSharedRole || m.Role == ollamaSharedToolRole {
			shared[len(msgs)] = true
		}
		if i == lastUser || (agentContinuation && i == len(history)-1) {
			current[len(msgs)] = true
		}
		if m.Role == "user" {
			if extra, ok := extras[i]; ok {
				m.Content += extra.lines
				if len(extra.images) > 0 {
					m.Images = slices.Concat(m.Images, extra.images)
				}
			}
			m.Content = o.formatStoredUser(m.Content)
		}
		if i == lastUser && skillCtx != "" {
			m.Content += "\n" + skillCtx
		}
		if m.Role == ollamaSharedRole || m.Role == ollamaSharedToolRole {
			m.Role = "user"
		}
		switch {
		case i == lastUser && !agentContinuation:
			m.Content += o.groupLine() + o.reminderLines(view, opts, len(options) > 0)
		case agentContinuation && i == len(history)-1 && m.Role == "user":
			m.Content += o.groupLine()
			if i == lastUser {
				m.Content += o.reminderLines(view, opts, len(options) > 0)
			}
		case m.Role == "user" && i < len(working) && working[i].SentLines != "":
			// A tool turn's input keeps the lines it was last sent with.
			m.Content += working[i].SentLines
		case i == lastUser:
			m.Content += o.reminderLines(view, opts, len(options) > 0)
		}
		msgs = append(msgs, m)
	}
	return blockSharedContext(msgs, shared, current)
}

// sharedContextHeader opens a block of other speakers' turns.
const sharedContextHeader = "Earlier in this conversation (context, not requests for you):\n\n"

// blockSharedContext joins each run of consecutive user-role messages that
// holds another speaker's turn into one message. The persona's own inputs stay
// messages of their own, the one being answered and every earlier one: joined
// into the block after their turn, an input would change the message before
// everything since, and the server would read all of it again.
//
// Other personas' replies reach a model as user-role text, so a persona that
// joins a long group chat would otherwise be sent dozens of user messages in a
// row with no reply of its own between them. A small model continues that
// pattern instead of answering: replayed against lfm3 on a 76-turn chat, the
// one-message-per-turn form ran to the output limit six times in six, copying
// the other speakers, and the same turns as one block followed by the current
// message drew a short in-character reply twelve times in twelve.
//
// A block only grows at its end, so earlier requests stay a prefix of later
// ones. A conversation with no other speaker is left exactly as it was.
func blockSharedContext(msgs []api.Message, shared, current map[int]bool) []api.Message {
	if len(shared) == 0 {
		return msgs
	}
	out := make([]api.Message, 0, len(msgs))
	for i := 0; i < len(msgs); {
		j, hasShared := i, false
		for j < len(msgs) && msgs[j].Role == "user" && len(msgs[j].Images) == 0 && !current[j] && !ownInput(msgs, j) {
			hasShared = hasShared || shared[j]
			j++
		}
		if j-i < 2 || !hasShared {
			j = max(j, i+1)
			out = append(out, msgs[i:j]...)
			i = j
			continue
		}
		parts := make([]string, 0, j-i)
		for _, m := range msgs[i:j] {
			parts = append(parts, m.Content)
		}
		out = append(out, api.Message{Role: "user", Content: sharedContextHeader + strings.Join(parts, "\n\n")})
		i = j
	}
	return out
}

// ownInput reports whether msgs[j] is an input this persona answered: a
// user's line or another agent's handoff, followed by the persona's reply or
// tool call. Other agents' replies reach the model as user-role messages, so
// every assistant message is the persona's own.
func ownInput(msgs []api.Message, j int) bool {
	return j+1 < len(msgs) && msgs[j+1].Role == "assistant"
}

// Warmup and live requests must share the same stable identity prefix.
func (o *OllamaBrain) conversationIdentityGuidance() string {
	if customAgent(o.cfg) {
		return ""
	}
	identity := "\n" + systemPrompt(o.cfg, "conversation-history", map[string]string{"agent_name": currentAgentName(o.cfg)})
	if o.cfg != nil && strings.TrimSpace(o.cfg.UserDisplayName) != "" {
		identity += "\nConfigured human user: " + strings.TrimSpace(o.cfg.UserDisplayName) + "; a named message speaker takes precedence."
	}
	if o.groupModeEnabled() {
		identity += o.groupConversationGuidance()
	}
	return identity
}

func (o *OllamaBrain) groupConversationGuidance() string {
	own := "the current persona"
	if o.cfg != nil && strings.TrimSpace(o.cfg.AgentName) != "" {
		own = strings.TrimSpace(o.cfg.AgentName)
	}
	o.stateMu.Lock()
	roster := cloneGroupParticipants(o.groupParticipants)
	o.stateMu.Unlock()
	// Who has replied goes beside the newest input instead (groupLine): it
	// grows as agents join, and the system prompt comes before the whole
	// conversation, so a change there makes the server read all of it again.
	return groupConversationContext(o.cfg, own, roster, nil)
}

func (o *OllamaBrain) routeSkillContext(ctx context.Context, input string, onStart func(ToolCall), onEnd func(ToolResult)) string {
	handed := o.handedSkills(ctx)
	var matched []skills.Skill
	if o.skillRouter != nil {
		var err error
		matched, err = o.skillRouter.Match(ctx, input)
		if err == nil && len(matched) > 0 {
			matched, err = o.confirmSkillMatches(ctx, input, matched)
		}
		if err != nil {
			if !o.skillRouterWarned && !errors.Is(err, errRequestObsolete) {
				fmt.Fprintf(os.Stderr, "obey-voice: semantic skill routing failed (%v); continuing with the Agent Skills catalog\n", err)
				o.skillRouterWarned = true
			}
			matched = nil
		}
	}
	matched = mergeSkills(handed, matched)
	if o.cfg == nil || !o.cfg.IsWorker {
		names := make([]string, len(matched))
		for i, skill := range matched {
			names[i] = skill.Name
		}
		o.rememberActivatedSkills(names)
	}
	if len(matched) > 0 {
		names := make([]string, len(matched))
		for i, skill := range matched {
			names[i] = skill.Name
		}
		if onStart != nil || onEnd != nil {
			o.skillCallSeq++
			call := ToolCall{
				ID:      fmt.Sprintf("activate_skill#%d", o.skillCallSeq),
				Name:    "activate_skill",
				Kind:    KindSkill,
				Summary: strings.Join(names, ", "),
			}
			if onStart != nil {
				onStart(call)
			}
			if onEnd != nil {
				preview := fmt.Sprintf("injected %d skill(s): %s", len(names), strings.Join(names, ", "))
				onEnd(ToolResult{ToolCall: call, Preview: preview, Outcome: &events.ToolOutcome{
					Status: events.ToolOutcomeSucceeded, InputSummary: call.Summary, OutputPreview: preview,
				}})
			}
		}
	}
	return activatedSkillContext(o.cfg, matched)
}
