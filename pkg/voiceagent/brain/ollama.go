package brain

import (
	"context"
	"errors"
	"fmt"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/utterance"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/continuity"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/delegation"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/skills"
	"github.com/ollama/ollama/api"
	"github.com/ollama/ollama/types/model"
)

// OllamaBrain implements Provider using the Ollama API with tool calling.
type OllamaBrain struct {
	// jobScoped marks a worker made by Fresh for one job, which keeps the
	// model metadata it fetched: the model cannot change during the job.
	jobScoped             bool
	shownMu               sync.Mutex
	shown                 *api.ShowResponse
	healthMu              sync.Mutex
	healthState           string
	inputRetry            *ollamaInputRetry
	inputTranscripts      sync.Map
	audioResolver         utterance.Resolver
	nativeContextIdentity NativeContextIdentity
	audioProjection       map[string][]byte
	// Warmup checks admission concurrently with foreground history preparation.
	audioProjectionBlocked atomic.Bool
	requestObserver        atomic.Pointer[ModelRequestObserver]
	// turnStarted is set once a turn or any other request reaches this brain;
	// from then on a warmup request would only queue ahead of real work.
	turnStarted         atomic.Bool
	retiredDelegations  sync.WaitGroup
	backgroundDelivered string
	delegation          *delegation.Runtime
	delegationBorrowed  bool
	client              *api.Client
	continuityMu        sync.Mutex
	// continuitySink receives this instance's continuity events (integrity.go).
	continuitySink func(events.Event)
	infoMu         sync.Mutex
	// infoSink receives this instance's operator Info (think-off warnings).
	infoSink     func(events.Info)
	model        string
	workDir      string
	history      []api.Message
	canonical    []Turn
	working      []Turn
	cfg          *config.Config
	systemPrompt string
	// fullSystemPrompt is the assembled prompt (persona + environment + skills
	// catalog + turn instruction) sent byte-for-byte on every request, so
	// Ollama's KV prefix cache survives across turns. It is rebuilt only when
	// the persona document actually changes. Per-turn skill activations are
	// spliced onto the current user message instead.
	fullSystemPrompt string
	// stateMu guards the fields Warmup reads from its own goroutine while the
	// conversation loop writes them: fullSystemPrompt (rebuilt when the
	// persona document changes), delegation (reset when history is loaded)
	// and contextHighWater (reset with history, raised when the context
	// expands). Everything else Warmup touches is fixed at construction.
	stateMu sync.Mutex
	// turnInstruction is the per-reply voice instruction. R-P3 brought it to
	// ollama, which previously received none — so the same persona produced
	// longer, more markdown-shaped replies here than on Claude or Grok.
	turnInstruction string
	// personaReloader re-reads the persona document each turn so an edit lands
	// on the next reply. The assembled prompt is only rebuilt when the document
	// actually changed, which keeps the server's prefix cache intact on the
	// overwhelmingly common no-change path.
	personaReloader *promptReloader
	// customTools is the tools a product or a user added, read once at
	// construction; nil in a brain assembled field by field.
	customTools *CustomTools
	// installed is the server's model list as listed at construction.
	installed         []InstalledModel
	keepAlive         *api.Duration
	skills            []skills.Skill
	skillRouter       *semanticSkillRouter
	skillRouterWarned bool
	// skillCallSeq numbers synthesized activate_skill call ids for this brain.
	skillCallSeq int
	// modelLookup lets request options ask Ollama what kind of model this is.
	modelLookup bool
	// recentSkills are the skills the last few turns activated, handed to a
	// worker spawned from this conversation. Guarded by stateMu.
	recentSkills     []string
	recentSkillsAge  int
	budgetWarned     bool
	archive          continuity.Store
	contextHighWater int
	// recall is the recall block for the current user turn, set once per turn
	// so a tool loop's requests keep the same prefix. inputs counts user
	// messages and history loads, which start a new turn.
	recall struct {
		inputs uint64
		set    bool
		notes  string
	}
	// reminder holds the local time set beside the current request, chosen
	// once per user turn for the same reason: the clock moves during a tool
	// loop.
	reminder struct {
		inputs uint64
		set    bool
		text   string
	}
	inputs uint64
	// workerNotes are the archive notes as they stood when this worker last
	// summarized its context: the record of the results the summary replaced.
	// They stay the same until the next summary.
	workerNotes string
	// speakerNames resolves stable speaker ids when building chat messages.
	speakerNames      SpeakerNames
	groupSpeakers     []string           // public names in imported shared history; guarded by stateMu
	groupParticipants []GroupParticipant // guarded by stateMu
	groupHistory      bool               // foreign canonical speakers; guarded by stateMu
	// stopped is what the last streamed request left for RecordStoppedRequest.
	stopped ollamaStopped
	// imagesWithheld is set for a request whose model cannot view images.
	imagesWithheld bool
	// imagesUnchecked is set for a request that carries only pictures from
	// replies and could not learn whether its model views images.
	imagesUnchecked bool
	// imageWindow is how many of the latest user messages the request in
	// progress carries pictures for.
	imageWindow int
	// imagesUnviewable is the last answer a turn got to whether this model
	// views images: true when it cannot.
	imagesUnviewable bool
	// carriedData holds the bytes of the carried pictures in the image window.
	carriedData map[string][]byte
	// maxImageBytes lowers the image data a request carries below
	// maxRequestImageBytes when set.
	maxImageBytes int
	// vision caches whether this model views images, for the tools it is
	// offered. Guarded by visionMu.
	vision   *bool
	visionMu sync.Mutex
	// thinkRefused is set once this model has rejected think.
	thinkRefused atomic.Bool
}

// NewOllama creates an Ollama brain provider.
func NewOllama(cfg *config.Config) (*OllamaBrain, error) {
	return newOllama(context.Background(), cfg)
}

// newOllama is the context-aware constructor used when a provider is created
// on a job goroutine. All catalog and optional skill work remains bounded by
// the caller's cancellation and deadline.
func newOllama(parent context.Context, cfg *config.Config) (*OllamaBrain, error) {
	return newOllamaHTTP(parent, cfg, http.DefaultClient, &http.Client{Timeout: 10 * time.Second})
}

// NewNativeOllama binds all chat/catalog requests to the explicitly selected
// native HTTP client. Standard constructors retain their current behavior.
func NewNativeOllama(ctx context.Context, cfg *config.Config, client *http.Client, resolver utterance.Resolver, identity ...NativeContextIdentity) (*OllamaBrain, error) {
	if len(identity) > 1 {
		return nil, errors.New("native Ollama accepts one context identity")
	}
	if cfg == nil || client == nil || resolver == nil {
		return nil, errors.New("native Ollama requires HTTP client and audio resolver")
	}
	if err := nativeAuthentication(cfg.OllamaHost); err != nil {
		return nil, err
	}
	brain, err := newOllamaHTTP(ctx, cfg, client, client)
	if err != nil {
		return nil, err
	}
	brain.SetAudioResolver(resolver)
	if len(identity) == 1 {
		brain.nativeContextIdentity = identity[0]
	}
	return brain, nil
}
func newOllamaHTTP(parent context.Context, cfg *config.Config, httpClient, probeClient *http.Client) (*OllamaBrain, error) {
	if parent == nil {
		return nil, errors.New("nil context")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if cfg.OllamaModel == "" {
		return nil, fmt.Errorf("ollama_model not configured — run: obey-voice config ollama_model <model>")
	}

	base, err := url.Parse(cfg.OllamaHost)
	if err != nil {
		return nil, fmt.Errorf("invalid ollama_host %q: %w", cfg.OllamaHost, err)
	}

	client := api.NewClient(base, httpClient)

	// Verify model exists. The probe uses its own timeout-bounded client so a
	// reachable-but-hung host can't block startup; chat requests keep the
	// untimed default client since generations can run long.
	recordingClient, tags := recordingTags(probeClient)
	probe := api.NewClient(base, recordingClient)
	probeCtx, cancel := context.WithTimeout(parent, 5*time.Second)
	models, err := probe.List(probeCtx)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("cannot connect to ollama at %s: %w", cfg.OllamaHost, err)
	}

	found := false
	for _, m := range models.Models {
		if m.Name == cfg.OllamaModel || strings.TrimSuffix(m.Name, ":latest") == cfg.OllamaModel {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("model %q not found in ollama — run: ollama pull %s", cfg.OllamaModel, cfg.OllamaModel)
	}
	if cfg.IsWorker && cfg.OllamaNumCtx <= 0 {
		resolved, err := resolveWorkerContext(parent, probe, cfg)
		if err != nil {
			return nil, err
		}
		cfg = resolved
	} else if listed, ok := tags.model(cfg.OllamaModel); ok && !cfg.IsWorker {
		cfg = conversationWindow(parent, probe, listed, cfg)
	}

	workDir := config.WorkDirFrom(cfg)

	systemPrompt, err := personaSystemPrompt(cfg)
	if err != nil {
		return nil, err
	}
	// R-P3: ollama previously received no turn instruction, so the same persona
	// produced longer, more markdown-shaped replies here than on Claude/Grok.
	turn, err := turnInstruction(cfg)
	if err != nil {
		return nil, err
	}

	catalog, err := loadSkillsCatalog(parent, cfg, workDir)
	if err != nil {
		return nil, err
	}
	// Read once, here, so the tool list is the same from the warm-up on.
	custom := CustomToolsFor()
	if !cfg.IsWorker {
		for _, problem := range custom.Problems() {
			fmt.Fprintf(os.Stderr, "obey-voice: custom tool not loaded: %s: %s\n", problem.Source, problem.Reason)
		}
		if warning := custom.TooMany(); warning != "" {
			fmt.Fprintf(os.Stderr, "obey-voice: %s\n", warning)
		}
	}
	keepAlive := keepAliveOrDefault(cfg.OllamaKeepAlive)
	installed := installedModels(models.Models)

	embedCtx, embedCancel := context.WithTimeout(parent, 10*time.Second)
	router, routerErr := newSharedSemanticSkillRouter(embedCtx, cfg.OllamaHost, client, cfg.OllamaEmbeddingModel, cfg.SkillsSimilarityThreshold, catalog, keepAlive)
	embedCancel()
	if err := parent.Err(); err != nil {
		return nil, fmt.Errorf("initialize ollama: %w", err)
	}
	if routerErr != nil {
		fmt.Fprintf(os.Stderr, "obey-voice: semantic skill routing unavailable (%v); continuing with the Agent Skills catalog\n", routerErr)
	}

	return &OllamaBrain{
		client:           client,
		modelLookup:      true,
		model:            cfg.OllamaModel,
		workDir:          workDir,
		cfg:              cfg,
		systemPrompt:     systemPrompt,
		fullSystemPrompt: assembleSystemPrompt(systemPrompt, workDir, catalog, turn, cfg, installed, custom.names()...),
		turnInstruction:  turn,
		personaReloader: newPromptReloader(prompts.KindPersona, cfg.Persona, systemPrompt, func(hash string) {
			fmt.Fprintf(os.Stderr, "obey-voice: persona prompt changed (hash %s)\n", hash)
		}),
		installed:         installed,
		keepAlive:         keepAlive,
		skills:            catalog,
		customTools:       custom,
		skillRouter:       router,
		skillRouterWarned: routerErr != nil,
	}, nil
}

// installedModels keeps what /api/tags already says. A server that reports no
// capabilities for a model leaves it listed rather than guessed away.
func installedModels(listed []api.ListModelResponse) []InstalledModel {
	out := make([]InstalledModel, 0, len(listed))
	for _, m := range listed {
		out = append(out, InstalledModel{
			Name:     m.Name,
			Modified: m.ModifiedAt,
			Chat:     len(m.Capabilities) == 0 || slices.Contains(m.Capabilities, model.CapabilityCompletion),
		})
	}
	return out
}

func init() {
	register(config.BrainProviderSpec{
		Name: "ollama", Description: "Local Ollama server",
	}, func(cfg *config.Config) (Provider, error) {
		return NewOllama(cfg)
	}, func(cfg *config.Config) (BatchProvider, error) {
		return newOllamaBatch(cfg)
	})
}

// SetInfoSink routes this brain's operator Info onto its owning pipeline's
// event bus. Instance-scoped: with several pipelines active, each brain's
// warnings stay on its own conversation's bus.
func (o *OllamaBrain) SetInfoSink(fn func(events.Info)) {
	o.infoMu.Lock()
	o.infoSink = fn
	o.infoMu.Unlock()
}

func (o *OllamaBrain) FreezePersonaPrompt() string {
	o.personaReloader = nil
	return shortPromptHash(o.systemPrompt)
}

func (o *OllamaBrain) emitInfo(info events.Info) {
	o.infoMu.Lock()
	sink := o.infoSink
	o.infoMu.Unlock()
	if sink != nil {
		sink(info)
	}
}
