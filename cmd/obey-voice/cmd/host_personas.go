//go:build !integration

package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/internal/persona/campdirs"
	"github.com/Obedience-Corp/obey-voice/internal/service"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// hostPersonas is this computer's personas, for its devices.
func hostPersonas(program string) *host.Personas {
	return &host.Personas{
		List: listHostPersonas, Show: showHostPersona,
		Create: createHostPersona, Change: changeHostPersona, Delete: deleteHostPersona,
		Models: hostModels, Voices: hostVoices, Folders: hostFolders,
		Sample: func(ctx context.Context, voice host.VoiceChoice, wav string) error {
			// A speech engine that crashes must not take the host along.
			cmd := exec.CommandContext(ctx, program, "voices", "preview", "--json",
				"--provider", voice.Provider, "--voice", voice.Voice, "--out", wav)
			service.Detach(cmd)
			cmd.WaitDelay = 2 * time.Second
			out, err := cmd.Output()
			if err == nil {
				return nil
			}
			var why struct{ Error, Code string }
			if json.Unmarshal(out, &why) != nil || why.Error == "" {
				return fmt.Errorf("the voice could not be played: %w", err)
			}
			return deviceRefusal(codedError(why.Code, "%s", why.Error))
		},
	}
}

func badChange(format string, args ...any) error {
	return &host.Refusal{Status: http.StatusBadRequest, Message: fmt.Sprintf(format, args...)}
}

// deviceRefusal words the refusals of the persona commands for a person who is
// not at a command line.
func deviceRefusal(err error) error {
	coded, ok := errors.AsType[*cliError](err)
	if !ok {
		return err
	}
	kept := func(why string) error {
		return &host.Refusal{Status: http.StatusConflict, Code: host.CodeKept, Message: why}
	}
	switch coded.Code {
	case codeNotFound, codeInvalidID:
		return &host.Refusal{Status: http.StatusNotFound, Code: host.CodeNoPersona, Message: "that persona is no longer on this computer"}
	case codeBuiltinProtected:
		return kept("a persona that came with " + config.CurrentProduct().Name + " cannot be deleted. It can be hidden")
	case codeLastPersona:
		return kept("this is the only persona. Make another before deleting it")
	case codeInvalidVoice:
		return badChange("this computer does not have that voice")
	case codeInvalidProvider:
		return badChange("this computer cannot use that speech engine")
	case codeAssetsMissing:
		return &host.Refusal{Status: http.StatusConflict, Code: host.CodeNoVoice, Message: "that speech engine is not installed on this computer",
			Command: config.CurrentProduct().Command + " models ensure --tts"}
	}
	return err
}

// personaChoices is what a persona runs on with the settings filled in, or
// what the settings alone give.
func personaChoices(settings *config.Config, p *persona.Profile) host.Choices {
	cfg := settings.Clone()
	out := host.Choices{}
	if p != nil {
		persona.Apply(cfg, p)
		out.Work, out.Folder = config.WorkOf(cfg), p.StartingDirectory
	}
	out.Brain = host.BrainChoice{Provider: cfg.BrainProvider, Model: listedModel(persona.ModelForProvider(cfg, cfg.BrainProvider))}
	if cfg.BrainProvider == "obey" {
		out.Brain.ObeyProvider = cfg.ObeyProvider
	}
	out.Voice = host.VoiceChoice{Provider: cfg.TTSProvider, Voice: config.TTSVoiceFor(cfg, cfg.TTSProvider)}
	out.Folder = cmp.Or(out.Folder, config.WorkDirFrom(settings))
	return out
}

// listedModel is a model as it is listed.
func listedModel(model string) string { return strings.TrimSuffix(model, ":latest") }

func personaOnHost(settings *config.Config, p *persona.Profile) host.Persona {
	return host.Persona{
		ID: p.ID, Name: p.DisplayName, Active: p.ID == persona.ResolveActiveID(settings), Builtin: p.Builtin, Hidden: p.Inactive,
		Native: p.Audio != nil && p.Audio.Mode == persona.AudioNative,
		Brain:  host.BrainChoice{Provider: p.Brain.Provider, ObeyProvider: p.Brain.ObeyProvider, Model: listedModel(p.Brain.Model)},
		Voice:  host.VoiceChoice{Provider: p.TTS.Provider, Voice: p.TTS.Voice},
		Work:   p.Brain.Work, Folder: p.StartingDirectory, Uses: personaChoices(settings, p),
	}
}

func listHostPersonas() (host.PersonaList, error) {
	// Raw settings: a loaded config has the active persona's choices over them.
	settings, err := config.LoadRaw()
	if err != nil {
		return host.PersonaList{}, err
	}
	all, err := persona.List()
	if err != nil {
		return host.PersonaList{}, err
	}
	out := host.PersonaList{Personas: make([]host.Persona, 0, len(all)), Same: personaChoices(settings, nil)}
	for _, p := range all {
		out.Personas = append(out.Personas, personaOnHost(settings, p))
	}
	return out, nil
}

func showHostPersona(id string) (host.Persona, error) {
	p, err := loadPersonaForCLI(id)
	if err != nil {
		return host.Persona{}, deviceRefusal(err)
	}
	settings, err := config.LoadRaw()
	if err != nil {
		return host.Persona{}, err
	}
	doc, err := persona.DescribePrompt(p)
	if err != nil {
		return host.Persona{}, err
	}
	text, err := persona.LoadSystemPrompt(doc.Name)
	if err != nil {
		return host.Persona{}, err
	}
	out := personaOnHost(settings, p)
	out.Instructions = &host.Instructions{Text: text, Locked: doc.Structured}
	return out, nil
}

func createHostPersona(change host.PersonaChange) (string, error) {
	if change.Name == nil {
		return "", badChange("a persona needs a name")
	}
	cfg, err := loadPersonaManagementConfig()
	if err != nil {
		return "", err
	}
	if change.Instructions == nil || strings.TrimSpace(*change.Instructions) == "" {
		text, err := persona.StarterSystemPrompt()
		if err != nil {
			return "", err
		}
		change.Instructions = &text
	}
	// Checked against an empty persona, so that a bad choice leaves none behind.
	draft := &persona.Profile{Schema: persona.Schema, ID: "new", Prompts: persona.PromptRefs{Persona: "new"}}
	if err := applyPersonaChange(cfg, draft, change); err != nil {
		return "", err
	}
	p, err := persona.CreateWithOpts(cfg, persona.CreateOpts{DisplayName: draft.DisplayName, SystemPrompt: *change.Instructions})
	if err != nil {
		return "", err
	}
	// A new persona starts with a copy of the settings, and here what was not
	// chosen follows them.
	p.Brain, p.TTS, p.StartingDirectory, p.Inactive = draft.Brain, draft.TTS, draft.StartingDirectory, draft.Inactive
	return p.ID, persona.Write(p, false)
}

func changeHostPersona(id string, change host.PersonaChange) error {
	cfg, err := loadPersonaManagementConfig()
	if err != nil {
		return err
	}
	p, err := loadPersonaForCLI(id)
	if err != nil {
		return deviceRefusal(err)
	}
	if err := applyPersonaChange(cfg, p, change); err != nil {
		return err
	}
	if change.Instructions != nil {
		doc, err := persona.DescribePrompt(p)
		if err != nil {
			return err
		}
		if doc.Structured {
			return badChange("these instructions have several sections, and are changed on the computer")
		}
	}
	if err := persona.Write(p, false); err != nil {
		return err
	}
	if change.Instructions != nil {
		_, err = persona.UpdateSystemPrompt(p.ID, *change.Instructions)
	}
	return err
}

// applyPersonaChange checks a change and puts it into p, which it does not
// save. The instructions are only checked.
func applyPersonaChange(cfg *config.Config, p *persona.Profile, change host.PersonaChange) error {
	if change.Name != nil {
		if p.DisplayName = host.PlainName(*change.Name); p.DisplayName == "" {
			return badChange("a persona needs a name")
		}
	}
	if text := change.Instructions; text != nil {
		switch {
		case strings.TrimSpace(*text) == "":
			return badChange("a persona needs instructions")
		case len(*text) > maxPromptBytes:
			return badChange("the instructions are too long: %d KB, and %d KB is the most", len(*text)>>10, maxPromptBytes>>10)
		case !utf8.ValidString(*text):
			return badChange("the instructions are not text")
		}
	}
	if b := change.Brain; b != nil {
		if b.Provider == "" {
			*b = host.BrainChoice{}
		} else if !slices.ContainsFunc(brain.Providers(), func(s brain.ProviderSpec) bool { return s.Name == b.Provider }) {
			return badChange("this computer cannot run models with %q", b.Provider)
		}
		p.Brain.Provider, p.Brain.ObeyProvider, p.Brain.Model = b.Provider, b.ObeyProvider, strings.TrimSpace(b.Model)
	}
	if v := change.Voice; v != nil {
		if v.Provider == "" {
			*v = host.VoiceChoice{}
		}
		if err := validateTTSProvider(v.Provider); err != nil {
			return deviceRefusal(err)
		}
		if v.Voice != "" {
			if err := validateVoiceForProvider(v.Provider, v.Voice); err != nil {
				return deviceRefusal(err)
			}
		}
		if v.Provider != p.TTS.Provider {
			p.TTS.Tier = ""
		}
		p.TTS.Provider, p.TTS.Voice = v.Provider, v.Voice
	}
	if change.Work != nil {
		if err := config.ValidateWork(*change.Work); err != nil {
			return badChange("%v", err)
		}
		p.Brain.Work = strings.ToLower(strings.TrimSpace(*change.Work))
	}
	if change.Folder != nil {
		folder := strings.TrimSpace(*change.Folder)
		if folder != "" {
			if err := hostWorkDir(folder); err != nil {
				return badChange("%v", err)
			}
		}
		folder, err := config.ValidateStartingDirectory(folder)
		if err != nil {
			return badChange("%v", err)
		}
		p.StartingDirectory = folder
	}
	if change.Hidden != nil {
		if *change.Hidden && p.ID == persona.ActiveID(cfg) {
			return &host.Refusal{Status: http.StatusConflict, Code: host.CodeKept, Message: p.DisplayName + " answers new conversations, and cannot be hidden"}
		}
		p.Inactive = *change.Hidden
	}
	if err := p.Validate(); err != nil {
		return badChange("%v", err)
	}
	return nil
}

func deleteHostPersona(id string) error {
	cfg, err := loadPersonaManagementConfig()
	if err != nil {
		return err
	}
	if _, err := loadPersonaForCLI(id); err != nil {
		return deviceRefusal(err)
	}
	if _, err := persona.Delete(cfg, id); err != nil {
		return deviceRefusal(classifyDeleteError(id, err))
	}
	return nil
}

var brainTitles = map[string]string{
	"claude": "Claude", "codex": "Codex", "cursor": "Cursor", "grok": "Grok",
	"muse-spark": "Muse Spark", "obey": "Obey", "ollama": "Ollama", "pi": "Pi",
}

func hostModels(ctx context.Context) (host.ModelList, error) {
	settings, err := config.LoadRaw()
	if err != nil {
		return host.ModelList{}, err
	}
	var catalogs []discovery.ProviderInfo
	var chat []discovery.ChatModel
	var chatErr, pairsErr error
	var pairs discovery.ObeyPairs
	var wg sync.WaitGroup
	wg.Go(func() { catalogs = discovery.DiscoverProviderCatalogs(ctx, settings.Clone()) })
	wg.Go(func() { chat, chatErr = discovery.ChatModels(ctx, settings.OllamaHost) })
	wg.Go(func() { pairs, pairsErr = discovery.ObeyModelPairs(ctx, settings) })
	wg.Wait()

	out := host.ModelList{Providers: []host.ModelProvider{}}
	for _, info := range catalogs {
		if !info.Available {
			continue
		}
		p := host.ModelProvider{Name: info.Name, Title: cmp.Or(brainTitles[info.Name], info.Name), Models: []host.Model{}}
		switch {
		case info.Name == "ollama" && chatErr == nil:
			for _, m := range chat {
				size := m.Size
				if m.Hosted {
					size = 0
				}
				p.Models = append(p.Models, host.Model{Name: m.Name, Bytes: size, Works: slices.ContainsFunc(info.WorkerModels, func(w string) bool { return listedModel(w) == listedModel(m.Name) })})
			}
		case info.Name == "obey" && pairsErr == nil:
			for _, pair := range pairs.Pairs {
				via, model := discovery.SplitObeyPair(pair, pairs.Providers)
				p.Models = append(p.Models, host.Model{Name: model, ObeyProvider: via, Works: via == settings.ObeyProvider})
			}
		default:
			for _, m := range info.Models {
				p.Models = append(p.Models, host.Model{Name: m, Works: config.WorkerProviderAllowed(info.Name)})
			}
		}
		if info.ModelsPending {
			p.Note = "Its other models are chosen on the computer"
		}
		out.Providers = append(out.Providers, p)
	}
	return out, nil
}

// speechTitle is a speech engine's name without what else the terminal says
// of it.
func speechTitle(cfg *config.Config, provider string) string {
	switch provider {
	case "kokoro":
		return "Kokoro"
	case "qwen3-tts":
		return "Qwen"
	case config.Audio8ProviderName:
		return "Audio8"
	case config.Drama3ProviderName:
		return "Drama 3"
	case config.OpenAISpeechProviderName:
		if strings.Contains(strings.ToLower(config.OpenAISpeechModel(cfg)), "phonon") {
			return "Phonon"
		}
		return "Speech server"
	}
	return provider
}

func hostVoices(ctx context.Context) (host.VoiceList, error) {
	settings, err := config.LoadRaw()
	if err != nil {
		return host.VoiceList{}, err
	}
	specs := tts.Providers()
	out := host.VoiceList{Providers: make([]host.VoiceProvider, len(specs))}
	var wg sync.WaitGroup
	for i, spec := range specs {
		cfg := settings.Clone()
		cfg.TTSProvider = spec.Name
		wg.Go(func() { out.Providers[i] = voicesOf(ctx, cfg) })
	}
	wg.Wait()
	return out, nil
}

// voicesOf lists the voices of the engine that cfg selects, without starting
// one that reads a model.
func voicesOf(ctx context.Context, cfg *config.Config) host.VoiceProvider {
	out := host.VoiceProvider{Name: cfg.TTSProvider, Title: speechTitle(cfg, cfg.TTSProvider), Voices: []host.Voice{}}
	if len(voiceStack.missingAssets(ctx, cfg)) > 0 {
		out.Missing, out.Note = true, "Not installed on this computer"
		return out
	}
	var voices []tts.Voice
	var err error
	if cfg.TTSProvider == config.OpenAISpeechProviderName {
		var provider tts.Provider
		var cleanup func()
		if provider, cleanup, err = voiceStack.newProvider(cfg); err == nil {
			voices, out.Note = provider.ListVoices("", ""), tts.CatalogNoticeOf(provider)
			if cleanup != nil {
				cleanup()
			}
		}
	} else {
		voices, err = tts.StaticVoicesFor(cfg, cfg.TTSProvider, "", "")
	}
	if err != nil {
		out.Note = "Its voices could not be read: " + err.Error()
	}
	for _, v := range voices {
		out.Voices = append(out.Voices, voiceOnHost(cfg.TTSProvider, v))
	}
	return out
}

// voiceOnHost is a voice with a name fit for a list, which not every engine
// has in the same place.
func voiceOnHost(provider string, v tts.Voice) host.Voice {
	out := host.Voice{
		Name: v.Name, Title: cmp.Or(v.FriendlyName, v.Name), Locale: v.Locale, Gender: strings.ToLower(v.Gender),
		Age: v.Age, Kind: v.Kind, Description: v.Description,
	}
	switch _, name, _ := strings.Cut(v.Name, "_"); {
	case provider == "kokoro" && name != "":
		out.Title = strings.ToUpper(name[:1]) + name[1:]
	case provider == "qwen3-tts":
		// Its friendly name says what it sounds like, and its gender what it is.
		out.Title, out.Description, out.Gender = v.Name, cmp.Or(v.Description, v.FriendlyName), ""
	case v.Name == "default":
		out.Title = "Default"
	}
	return out
}

func hostFolders(ctx context.Context) (host.FolderList, error) {
	found := campdirs.DiscoverDefault(ctx)
	out := host.FolderList{Folders: []host.Folder{}, Note: found.Notice}
	for _, c := range found.Campaigns {
		out.Folders = append(out.Folders, host.Folder{Name: cmp.Or(c.Name, c.Path), Path: c.Path})
	}
	return out, nil
}
