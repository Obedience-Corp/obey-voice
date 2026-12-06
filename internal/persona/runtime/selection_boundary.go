package personaruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

// sharedHistoryProviders lists the brain providers whose shared-history
// projection and reply attribution are covered by selection tests.
var sharedHistoryProviders = []string{"ollama", "codex", "muse-spark", "obey"}

// sessionCatchUpProviders lists the brain providers whose parked sessions and
// transcript catch-up are covered by selection tests.
var sessionCatchUpProviders = []string{"claude", "grok", "cursor", "pi"}

func (s *Selector) selectAtBoundaryWithCommitCheck(ctx context.Context, id, reason string, preCommit func(context.Context) error) (events.PersonaSelection, error) {
	if s.closed {
		return events.PersonaSelection{}, errors.New("persona selection is closed")
	}
	if err := ctx.Err(); err != nil {
		return events.PersonaSelection{}, err
	}
	// The outgoing provider records a stopped request only once it has ended;
	// one that has not ended within the stop timeout is abandoned.
	if err := s.opts.Pipeline.AwaitSharedHistory(ctx); err != nil {
		return events.PersonaSelection{}, err
	}
	s.generation++
	generation := s.generation
	p := s.opts.Pipeline
	oldBrain, scope := p.Brain, p.ConversationScope()
	outgoingNative := s.nativeCandidate
	if p.ConversationRetired() {
		return events.PersonaSelection{}, errors.New("persona selection belongs to a closed conversation")
	}
	s.retireParked(func(parked parkedBrain) bool { return parked.epoch != scope.ConversationEpoch })
	var binding *persona.SessionBinding
	var cfg *config.Config
	var hash string
	var next, previous events.PersonaSelection
	var nextBrain, worker brain.Provider
	var voice *voiceagent.TTSSet
	var prepared *pipeline.PreparedBrainReplacement
	var inputPrepared *pipeline.PreparedInputReplacement
	var native *voiceagent.NativeCandidate
	var inputCleanup func()
	token := rand.Text()
	var turns []brain.Turn
	var stagedContexts brain.PersonaContexts
	var targetCursor *brain.PersonaContext // the selected persona's cursor when its provider keeps a session or a hosted share
	lostPlace := false                     // the selected persona's session lost its place in the conversation
	var err, workerErr, durabilityErr error
	unchanged, installed, rebind, keepLive := false, false, false, false
	// rebuild gives the persona a fresh provider while its live one still runs
	// a request moved to a background job, which no other request may share.
	// The voice it speaks with stays when its binding did not change.
	rebuild, keepVoice := p.LiveBrainBusy(), false
	// reused marks a parked provider, which stays parked if selection fails;
	// park keeps the outgoing provider for its persona's return.
	reused, park := false, false
	defer func() {
		if prepared != nil {
			_ = prepared.Discard()
		}
		if inputPrepared != nil {
			inputPrepared.Discard()
		}
		if !installed {
			if native != nil {
				_ = native.Close()
			} else if !keepLive && !reused {
				closeBrain(nextBrain)
			}
			if inputCleanup != nil {
				inputCleanup()
			}
			closeBrain(worker)
			voice.Close()
		}
	}()
	err = RunSelectionFlow(ctx, SelectionActions{
		Resolve: func(ctx context.Context) error {
			if p.Agency != nil {
				if workers := p.Agency.WorkerSettings(); workers != nil {
					s.opts.Base = s.opts.Base.Clone()
					s.opts.Base.VoiceWorkers = workers
				}
			}
			previous = s.Snapshot()
			currentScope := s.opts.Pipeline.ConversationScope()
			if dropped, stale := s.notices.sync(currentScope.ConversationEpoch), s.notices.takeStale(); dropped || stale {
				s.persistNotices()
			}
			if s.opts.Native != nil && (!currentScope.Valid() || currentScope.SessionID != s.opts.SessionID) {
				return errors.New("native selection requires a live matching conversation scope")
			}
			if s.opts.UseDefaults && reason == "response_boundary" && id == s.opts.Initial.PersonaID {
				binding, err = persona.ResolveDefaultsBinding(s.opts.Base)
				if err != nil {
					err = fmt.Errorf("resolve persona %q: %w", id, &persona.ProfileLoadError{ID: id, Err: err})
				}
			} else {
				var issues []persona.CatalogIssue
				if s.opts.Native != nil {
					binding, issues, err = s.opts.Catalog.ResolveCandidateBindingWithIssues(s.opts.Base, id)
				} else {
					binding, issues, err = s.opts.Catalog.ResolveBindingWithIssues(s.opts.Base, id)
				}
				s.warnCatalogIssues(issues)
			}
			if err != nil {
				// A malformed edit to the currently live profile must not brick
				// nameless turns. A missing profile is different: restored or
				// deleted identities stay fail-closed until explicitly selected.
				if reason == "response_boundary" && id == previous.PersonaID && canKeepLastGood(s, previous, currentScope, err) {
					s.warnCatalogIssues([]persona.CatalogIssue{{ID: id, Err: err}})
					binding = s.binding
					cfg = binding.Config()
					hash = previous.PromptHash
					next = previous
					unchanged, keepVoice = !rebuild, rebuild
					return nil
				}
				return err
			}
			cfg = binding.Config()
			hash, err = brain.PersonaPromptHash(cfg)
			if err != nil {
				// Persona prompt edits use the same last-good rule as the
				// profile reloader. This branch is before preparation and
				// therefore cannot hide a persistence or publication failure.
				if reason == "response_boundary" && id == previous.PersonaID && canKeepLastGoodBoundary(s, previous, currentScope) {
					s.warnCatalogIssues([]persona.CatalogIssue{{ID: id, Err: err}})
					binding = s.binding
					cfg = binding.Config()
					hash = previous.PromptHash
					next = previous
					unchanged, keepVoice = !rebuild, rebuild
					return nil
				}
				return err
			}
			next = s.snapshotFor(binding, hash, generation, reason)
			if !s.requiresSelection && next.SessionID == previous.SessionID && next.BindingHash == previous.BindingHash && next.ConversationEpoch == previous.ConversationEpoch {
				unchanged, keepVoice = !rebuild, rebuild
				if unchanged {
					return nil
				}
			}
			// A provider with neither shared history projection nor session
			// catch-up may only be rebound to the persona it already serves.
			rebind = !brain.KeepsSharedHistory(oldBrain) && s.binding != nil && binding.PersonaID == s.binding.PersonaID && binding.BrainProvider == s.binding.BrainProvider
			if !rebind && !slices.Contains(sharedHistoryProviders, cfg.BrainProvider) && !slices.Contains(sessionCatchUpProviders, cfg.BrainProvider) {
				return fmt.Errorf("persona %q: provider %q has no verified shared history projection", id, cfg.BrainProvider)
			}
			// Such a provider keeps its session through a voice or audio change,
			// as it did before persona selection existed for it.
			keepLive = rebind && !rebuild && !s.requiresSelection && previous.ConversationEpoch == scope.ConversationEpoch &&
				binding.AudioConfig().Mode != persona.AudioNative && sameResponder(s.binding, binding, previous.PromptHash, hash)

			return nil
		},
		Prepare: func(ctx context.Context) error {
			if unchanged {
				return nil
			}
			lostPlace = false
			if keepLive {
				nextBrain, turns, stagedContexts = oldBrain, s.sharedTurns(), s.contexts.Clone()
				if brain.KeepsPersonaSession(nextBrain) {
					cursor, lost := s.sessionCursor(binding.PersonaID, binding.BrainProvider, turns, false, "", false)
					targetCursor, lostPlace = &cursor, lost
				}
				if s.opts.Voices != nil && (s.opts.Native == nil || !s.opts.Native.Silent) {
					if err := s.opts.VoiceAssets(ctx, cfg); err != nil {
						return fmt.Errorf("prepare persona voice: %w", err)
					}
					voice, err = prepareResource(ctx, func() (*voiceagent.TTSSet, error) { return s.opts.NewVoice(ctx, cfg) }, func(v *voiceagent.TTSSet) { v.Close() })
					if err != nil {
						return fmt.Errorf("prepare persona voice: %w", err)
					}
					if voice == nil || voice.Primary == nil || !voice.Primary.Available() {
						return errors.New("persona voice is unavailable")
					}
				}
				prepared, err = p.PrepareConversationBrain(nextBrain, nil, cfg, nil)
				return err
			}
			if s.opts.Native != nil {
				if err = p.QuiesceNative(ctx); err != nil {
					return err
				}
				inputPrepared, err = p.PrepareInputReplacement(ctx, p.InputSnapshot(s.opts.Native.TextOnly))
				if err != nil {
					return err
				}
			}
			if binding.AudioConfig().Mode == persona.AudioNative {
				if s.opts.Native == nil {
					return persona.ErrNativeAudioUnavailable
				}
				native, err = prepareResource(ctx, func() (*voiceagent.NativeCandidate, error) {
					return s.opts.Native.Prepare(ctx, cfg, binding.AudioConfig(), next, s.captionPublisher(token, next))
				}, func(c *voiceagent.NativeCandidate) {
					if c != outgoingNative {
						_ = c.Close()
					}
				})
				if err != nil {
					return err
				}
				if native != nil && native == outgoingNative {
					native = nil
					return errors.New("native preparation returned the live binding instead of a fresh candidate")
				}
				if native == nil || native.Brain == nil || native.Voice == nil || native.Policy == nil {
					return errors.New("native candidate is incomplete")
				}
				if err := native.BindScope(scope); err != nil {
					return err
				}
				if native.PreparedConfig() != nil {
					mode := binding.AudioConfig()
					if err := native.ValidateBinding(cfg, mode.Controls, mode.Transcript, mode.RetainAudio); err != nil {
						return err
					}
				}
				if s.opts.Native.Authorize == nil {
					return ErrNativeUnqualified
				}
				if err = s.opts.Native.Authorize(ctx, binding, native); err != nil {
					return err
				}
				nextBrain = native.Brain
				if !s.opts.Native.Silent {
					voice = native.Voice
				}
			} else {
				if parked := s.parkedFor(binding.PersonaID, next.BindingHash, scope.ConversationEpoch); parked != nil {
					// A session no longer aligned with the transcript cannot be caught up.
					shared := s.sharedTurns()
					if _, ok := s.transcript.session(binding.PersonaID, shared); ok {
						nextBrain, reused = parked, true
					} else {
						s.retireParked(func(p parkedBrain) bool { return p.provider == parked })
						lostPlace = len(shared) > 0
					}
				}
				if nextBrain == nil {
					nextBrain, err = prepareResource(ctx, func() (brain.Provider, error) { return s.opts.NewBrain(ctx, cfg) }, closeBrain)
				}
			}
			if err != nil {
				return fmt.Errorf("prepare persona brain: %w", err)
			}
			// A provider keeping its own session is caught up from the host
			// transcript, which records each reply under its admitted identity.
			keepsSession := brain.KeepsPersonaSession(nextBrain)
			projection, projects := nextBrain.(brain.HistoryProjectionProvider)
			if !projects && !rebind && !keepsSession {
				return errors.New("persona brain does not support shared history projection")
			}
			if _, freezes := nextBrain.(brain.PersonaPromptFreezer); !freezes && !rebind && !keepsSession {
				return errors.New("persona brain cannot pin response identity")
			}
			pinned, pinErr := pinPersonaPrompt(nextBrain, cfg)
			if pinErr != nil {
				return fmt.Errorf("pin persona prompt: %w", pinErr)
			}
			if pinned != hash {
				return errors.New("persona prompt changed while preparing; retry selection")
			}
			turns = s.sharedTurns()
			stagedContexts = s.contexts.Clone()
			if previous.ConversationEpoch != scope.ConversationEpoch {
				stagedContexts = make(brain.PersonaContexts)
			}
			if !s.requiresSelection {
				if brain.HostedSharedHistory(oldBrain) {
					s.refreshShare(previous.PersonaID, oldBrain)
				} else {
					s.captureLiveContext(stagedContexts, previous.PersonaID, oldBrain)
				}
			}
			// A provider keeping the shared history on a hosted backend keeps
			// every turn but is given only its persona's share to send.
			hostedShare := brain.HostedSharedHistory(nextBrain)
			if keepsSession || hostedShare {
				cursor, lost := s.sessionCursor(binding.PersonaID, binding.BrainProvider, turns, reason == "agent-handoff", invitingReply(ctx), hostedShare)
				targetCursor, lostPlace = &cursor, lostPlace || lost
				delete(stagedContexts, binding.PersonaID)
			}
			var targetView brain.ContinuitySnapshot
			if hostedShare {
				targetView = shareView(*targetCursor, turns)
			} else {
				targetView = stagedContexts[binding.PersonaID].Reconcile(turns)
			}
			if native != nil {
				if err := brain.ValidateNativeProjection(targetView.Working); err != nil {
					return err
				}
			} else if s.opts.Native != nil {
				if err := brain.ValidateTextProjection(targetView.Working); err != nil {
					return fmt.Errorf("native history needs a ready transcript or explicit summary before Standard mode: %w", err)
				}
			}
			if target, ok := nextBrain.(brain.ContinuityTransferProvider); ok {
				if err := target.ImportContinuity(targetView); err != nil {
					return fmt.Errorf("restore persona continuity: %w", err)
				}
				if hostedShare {
					held := heldShare(*targetCursor, nextBrain)
					targetCursor = &held
				}
			} else if projects {
				if err := projection.ImportHistory(turns); err != nil {
					return fmt.Errorf("project conversation: %w", err)
				}
			} else if !keepsSession {
				nextBrain.LoadHistory(sessionView(turns, cfg))
			} else if !reused {
				// A parked provider keeps its session; loading history would end it.
				nextBrain.LoadHistory(sessionHistory(turns, *targetCursor, cfg))
			}
			if !hostedShare {
				captureContext(stagedContexts, binding.PersonaID, nextBrain)
			}

			if s.opts.Voices != nil && native == nil && !keepVoice && (s.opts.Native == nil || !s.opts.Native.Silent) {
				voice, err = prepareResource(ctx, func() (*voiceagent.TTSSet, error) { return s.opts.NewVoice(ctx, cfg) }, func(v *voiceagent.TTSSet) { v.Close() })
				if err != nil {
					return fmt.Errorf("prepare persona voice: %w", err)
				}
				if voice == nil || voice.Primary == nil || !voice.Primary.Available() {
					return errors.New("persona voice is unavailable")
				}
				if voice.FallbackWarning != nil || voice.VoiceNotice != nil {
					return fmt.Errorf("persona voice cannot be bound as configured: %w", errors.Join(voice.FallbackWarning, voice.VoiceNotice))
				}
			}
			if native != nil && s.opts.Voices == nil {
				return errors.New("native selection requires managed voice replacement")
			}
			if inputPrepared != nil {
				var nextInput pipeline.InputBinding
				nextInput, inputCleanup, err = s.opts.Native.PrepareInput(ctx, cfg, native)
				if err != nil {
					return err
				}
				if err = inputPrepared.Stage(nextInput); err != nil {
					return err
				}
			}
			if p.Agency != nil {
				if workers := p.Agency.WorkerSettings(); workers != nil {
					cfg.VoiceWorkers = workers
				}
				// A persona that works inline hands no work to a worker.
				if (cfg.VoiceWorkers == nil || cfg.VoiceWorkers.Mode != config.WorkerModeTiered) && !config.WorksInline(cfg) {
					worker, workerErr = prepareResource(ctx, func() (brain.Provider, error) { return s.opts.NewWorker(ctx, cfg) }, closeBrain)
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			prepared, err = p.PrepareConversationBrain(nextBrain, worker, cfg, workerErr)
			if err != nil {
				return err
			}
			park = outgoingNative == nil && brain.ParksSession(oldBrain) && !s.requiresSelection &&
				previous.PersonaID != "" && previous.PersonaID != binding.PersonaID && previous.ConversationEpoch == scope.ConversationEpoch
			if park {
				prepared.RetainPrevious()
			}

			return nil
		},
		Commit: func(ctx context.Context) error {
			if preCommit != nil {
				if err := preCommit(ctx); err != nil {
					return err
				}
			}
			if unchanged {
				if reason != "response_boundary" {
					s.opts.UseDefaults = false
				}
				return nil
			}
			if native != nil {
				if err := native.ValidateScope(p.ConversationScope()); err != nil {
					return err
				}
				if err := native.ValidatePrepared(ctx); err != nil {
					return err
				}
			}
			if inputPrepared != nil {
				if err := inputPrepared.Validate(); err != nil {
					return err
				}
			}
			s.publicationMu.Lock()
			publicationLocked := true
			defer func() {
				if publicationLocked {
					s.publicationMu.Unlock()
				}
			}()
			next.Revision = previous.Revision + 1
			persist := func() error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if generation != s.generation || oldBrain != p.Brain || scope != p.ConversationScope() || p.ConversationRetired() {
					return errors.New("persona selection belongs to a retired conversation boundary")
				}
				err := s.persistContexts(turns, next, s.withSessions(stagedContexts, binding.PersonaID, targetCursor))
				if session.WriteCommitted(err) {
					// The file already contains this selection. Install the same
					// binding and report uncertainty without pretending rollback.
					durabilityErr = err
					return nil
				}
				return err
			}
			commit := func() error { return prepared.Commit(persist) }
			if voice != nil {
				err = s.opts.Voices.ReplaceTransaction(p, voice, commit)
			} else {
				err = commit()
			}
			if err != nil {
				return fmt.Errorf("commit persona selection: %w", err)
			}
			if inputPrepared != nil {
				inputPrepared.Publish()
			}
			var oldNative *voiceagent.NativeCandidate
			var oldInputCleanup func()
			if !keepLive {
				oldNative, oldInputCleanup = s.nativeCandidate, s.inputCleanup
				s.nativeCandidate, s.inputCleanup = native, inputCleanup
			}
			if native != nil {
				native.TransferBrainOwnership()
			}
			s.bindingToken = token
			installed = true
			if reused {
				s.unpark(nextBrain)
			}
			if park {
				s.park(parkedBrain{personaID: previous.PersonaID, bindingHash: previous.BindingHash, epoch: scope.ConversationEpoch, provider: oldBrain})
			}
			s.opts.Base.ConversationDirectories = cfg.ConversationDirectories.Clone()
			if reason != "response_boundary" {
				s.opts.UseDefaults = false
			}
			s.mu.Lock()
			s.binding, s.selected = binding, next
			s.mu.Unlock()
			s.requiresSelection = false
			s.contexts = stagedContexts
			if brain.KeepsSharedHistory(nextBrain) {
				// The projected provider now records the conversation itself.
				s.transcript.reset(nil)
			} else if targetCursor != nil {
				// The host records the conversation again, starting from the
				// turns the outgoing provider held.
				s.transcript.reset(turns)
			}
			s.transcript.setLive(binding.PersonaID, targetCursor)
			s.publicationMu.Unlock()
			publicationLocked = false
			if oldNative != nil {
				_ = oldNative.Close()
			}
			if oldInputCleanup != nil {
				oldInputCleanup()
			}
			if lostPlace {
				s.lostPlace(binding.PersonaID)
			}
			if p.Events != nil {
				p.Events.Emit(next)
				if keepLive && voice != nil && voice.VoiceNotice != nil {
					p.Events.Emit(events.Error{Stage: "tts-voice", Message: voice.VoiceNotice.Error()})
				}
				if keepLive && voice != nil && voice.FallbackWarning != nil {
					p.Events.Emit(events.Error{Stage: events.StageTTSFallback, Message: voice.FallbackWarning.Error()})
				}
			}
			s.warnPersistence(durabilityErr)

			return nil
		},
	})
	if err != nil {
		return events.PersonaSelection{}, err
	}
	if unchanged {
		return previous, nil
	}
	return next, nil
}

// sameResponder reports whether a rebinding leaves unchanged everything the
// live provider was built from: provider, model, prompts, persona name and
// working directory.
func sameResponder(live, next *persona.SessionBinding, liveHash, nextHash string) bool {
	a, b := live.Config(), next.Config()
	return liveHash == nextHash && live.BrainProvider == next.BrainProvider && live.BrainModel == next.BrainModel &&
		a.ObeyProvider == b.ObeyProvider &&
		a.AgentName == b.AgentName && a.Persona == b.Persona && a.TurnPrompt == b.TurnPrompt && config.WorkDirFrom(a) == config.WorkDirFrom(b)
}
