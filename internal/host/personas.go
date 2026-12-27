package host

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Personas is how the personas of this computer are read and changed. Each
// function can give a *Refusal, which is what the device is told.
type Personas struct {
	List func() (PersonaList, error)
	// Show is one with its Instructions.
	Show   func(id string) (Persona, error)
	Create func(PersonaChange) (id string, err error)
	Change func(id string, change PersonaChange) error
	Delete func(id string) error
	// Models, Voices and Folders are what can be chosen.
	Models  func(context.Context) (ModelList, error)
	Voices  func(context.Context) (VoiceList, error)
	Folders func(context.Context) (FolderList, error)
	// Sample writes a voice saying a line to a WAV file.
	Sample func(ctx context.Context, voice VoiceChoice, wav string) error
}

// Persona is one of this computer's. What it does not choose for itself is
// empty, and follows the settings of the computer.
type Persona struct {
	ID   string `json:"id"`
	Name string `json:"display_name"`
	// Active is the one that answers a new conversation. It cannot be hidden.
	Active bool `json:"active,omitzero"`
	// Builtin came with Obey Voice, and cannot be deleted.
	Builtin bool `json:"builtin,omitzero"`
	// Hidden is not offered where a persona is chosen.
	Hidden bool `json:"hidden,omitzero"`
	// Native speaks with the model itself, which is set up on the computer:
	// Brain and Voice do not apply.
	Native bool        `json:"native,omitzero"`
	Brain  BrainChoice `json:"brain"`
	Voice  VoiceChoice `json:"voice"`
	// Work is who does its background work: own, worker, inline, or "" for
	// what suits its brain.
	Work   string `json:"work"`
	Folder string `json:"folder"`
	// Uses is all of it with the computer's settings filled in.
	Uses Choices `json:"uses"`
	// Instructions are left out of a list.
	Instructions *Instructions `json:"instructions,omitempty"`
}

// BrainChoice is a model. ObeyProvider is the provider of Obey it belongs to,
// when Provider is obey.
type BrainChoice struct {
	Provider     string `json:"provider"`
	ObeyProvider string `json:"obey_provider,omitempty"`
	Model        string `json:"model"`
}

// VoiceChoice is a voice of a speech engine.
type VoiceChoice struct {
	Provider string `json:"provider"`
	Voice    string `json:"voice"`
}

// Choices is what a persona runs on.
type Choices struct {
	Brain  BrainChoice `json:"brain"`
	Voice  VoiceChoice `json:"voice"`
	Work   string      `json:"work,omitempty"`
	Folder string      `json:"folder"`
}

// Instructions are the text a persona is told.
type Instructions struct {
	Text string `json:"text"`
	// Locked has sections that a plain text would lose, so it is changed on
	// the computer only.
	Locked bool `json:"locked,omitzero"`
}

// PersonaList is all of them. Same is what following the computer gives.
type PersonaList struct {
	Personas []Persona `json:"personas"`
	Same     Choices   `json:"same"`
}

// PersonaChange is what to set. What is nil stays as it is, and an empty
// choice follows the computer.
type PersonaChange struct {
	Name         *string      `json:"display_name,omitempty"`
	Instructions *string      `json:"instructions,omitempty"`
	Brain        *BrainChoice `json:"brain,omitempty"`
	Voice        *VoiceChoice `json:"voice,omitempty"`
	Work         *string      `json:"work,omitempty"`
	Folder       *string      `json:"folder,omitempty"`
	Hidden       *bool        `json:"hidden,omitempty"`
}

// ModelList is the models that can be chosen, by what runs them.
type ModelList struct {
	Providers []ModelProvider `json:"providers"`
}

// ModelProvider runs models. Note says why some are missing.
type ModelProvider struct {
	Name   string  `json:"name"`
	Title  string  `json:"title"`
	Note   string  `json:"note,omitempty"`
	Models []Model `json:"models"`
}

// Model is one to choose. Bytes is 0 for one that is not on this computer.
type Model struct {
	Name         string `json:"name"`
	ObeyProvider string `json:"obey_provider,omitempty"`
	Bytes        int64  `json:"bytes,omitzero"`
	// Works: workers can use it.
	Works bool `json:"works,omitzero"`
}

// VoiceList is the voices that can be chosen, by speech engine.
type VoiceList struct {
	Providers []VoiceProvider `json:"providers"`
}

// VoiceProvider is a speech engine. Missing is one that is not installed.
type VoiceProvider struct {
	Name    string  `json:"name"`
	Title   string  `json:"title"`
	Missing bool    `json:"missing,omitzero"`
	Note    string  `json:"note,omitempty"`
	Voices  []Voice `json:"voices"`
}

// Voice is one to choose. What its engine does not say is empty.
type Voice struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Locale      string `json:"locale,omitempty"`
	Gender      string `json:"gender,omitempty"`
	Age         string `json:"age,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Description string `json:"description,omitempty"`
}

// FolderList is the folders worth offering. Any other can be typed.
type FolderList struct {
	Folders []Folder `json:"folders"`
	Note    string   `json:"note,omitempty"`
}

// Folder is a place to work in.
type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

const (
	// CodeNoPersona: there is no persona of that ID.
	CodeNoPersona = "no_persona"
	// CodeKept: that persona cannot be deleted, or not hidden.
	CodeKept = "kept"
	// CodeNoVoice: that voice cannot be played.
	CodeNoVoice = "no_voice"
)

// personaBody is room for 64 KiB of instructions, however they are escaped.
const personaBody = 512 << 10

func (s *Server) personas(mux *http.ServeMux) {
	do := s.opts.Personas
	if do == nil {
		return
	}
	// One at a time: a change is several files, read and then written.
	var one sync.Mutex
	answer := func(w http.ResponseWriter, body any, err error) {
		if refusal, ok := errors.AsType[*Refusal](err); ok {
			refuse(w, refusal)
		} else if err != nil {
			refuse(w, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()})
		} else {
			reply(w, http.StatusOK, body)
		}
	}
	show := func(w http.ResponseWriter, id string, err error) {
		var p Persona
		if err == nil {
			p, err = do.Show(id)
		}
		answer(w, p, err)
	}
	change := func(next func(http.ResponseWriter, *http.Request, PersonaChange)) http.HandlerFunc {
		return s.allowed(func(w http.ResponseWriter, r *http.Request, _ Device) {
			var body PersonaChange
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, personaBody)).Decode(&body); err != nil {
				refuse(w, &Refusal{Status: http.StatusBadRequest, Message: "malformed request"})
				return
			}
			one.Lock()
			defer one.Unlock()
			next(w, r, body)
		})
	}
	mux.HandleFunc("GET /v1/personas", s.allowed(func(w http.ResponseWriter, _ *http.Request, _ Device) {
		one.Lock()
		defer one.Unlock()
		all, err := do.List()
		answer(w, all, err)
	}))
	mux.HandleFunc("GET /v1/personas/{id}", s.allowed(func(w http.ResponseWriter, r *http.Request, _ Device) {
		one.Lock()
		defer one.Unlock()
		show(w, r.PathValue("id"), nil)
	}))
	mux.HandleFunc("POST /v1/personas", change(func(w http.ResponseWriter, _ *http.Request, body PersonaChange) {
		id, err := do.Create(body)
		show(w, id, err)
	}))
	mux.HandleFunc("PATCH /v1/personas/{id}", change(func(w http.ResponseWriter, r *http.Request, body PersonaChange) {
		id := r.PathValue("id")
		show(w, id, do.Change(id, body))
	}))
	mux.HandleFunc("DELETE /v1/personas/{id}", s.allowed(func(w http.ResponseWriter, r *http.Request, _ Device) {
		one.Lock()
		defer one.Unlock()
		answer(w, struct{}{}, do.Delete(r.PathValue("id")))
	}))
	mux.HandleFunc("GET /v1/models", s.allowed(func(w http.ResponseWriter, r *http.Request, _ Device) {
		all, err := do.Models(r.Context())
		answer(w, all, err)
	}))
	mux.HandleFunc("GET /v1/voices", s.allowed(func(w http.ResponseWriter, r *http.Request, _ Device) {
		if err := s.blocked(); err != nil {
			answer(w, nil, err)
			return
		}
		all, err := do.Voices(r.Context())
		answer(w, all, err)
	}))
	mux.HandleFunc("GET /v1/folders", s.allowed(func(w http.ResponseWriter, r *http.Request, _ Device) {
		all, err := do.Folders(r.Context())
		answer(w, all, err)
	}))
	mux.HandleFunc("GET /v1/voices/sample", s.allowed(s.sample))
}

// sample answers with a WAV file, or 202 while it is still being made: a large
// engine takes minutes to start, and the device asks again.
func (s *Server) sample(w http.ResponseWriter, r *http.Request, _ Device) {
	want := VoiceChoice{Provider: r.URL.Query().Get("provider"), Voice: r.URL.Query().Get("voice")}
	if want.Provider == "" || want.Voice == "" {
		refuse(w, &Refusal{Status: http.StatusBadRequest, Message: "malformed request"})
		return
	}
	err := s.blocked()
	var wav []byte
	if err == nil {
		wav, err = s.samples.get(r.Context(), want)
	}
	switch refusal, refused := errors.AsType[*Refusal](err); {
	case errors.Is(err, errMaking):
		reply(w, http.StatusAccepted, struct{}{})
	case refused:
		refuse(w, refusal)
	case err != nil:
		refuse(w, &Refusal{Status: http.StatusInternalServerError, Code: CodeNoVoice, Message: err.Error()})
	default:
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
		_, _ = w.Write(wav)
	}
}

const (
	// sampleWait is how long one request waits, which is less than a device
	// waits for an answer.
	sampleWait = 20 * time.Second
	// sampleLeft is how long one that nobody waits for goes on. A device that
	// asks again is back sooner.
	sampleLeft = 5 * time.Second
	// sampleKept is how long one can be played again. A voice can be recorded
	// anew under the same name.
	sampleKept = 10 * time.Minute
)

var errMaking = errors.New("the sample is still being made")

// samples makes voice samples, one at a time: each starts a speech engine.
type samples struct {
	say  func(ctx context.Context, voice VoiceChoice, wav string) error
	wait time.Duration
	left time.Duration

	turn chan struct{}
	mu   sync.Mutex
	all  map[VoiceChoice]*sample
}

type sample struct {
	made    chan struct{}
	wav     []byte // these two are set before made closes
	err     error
	waiting int
	stop    context.CancelFunc
}

func newSamples(do *Personas) *samples {
	if do == nil {
		return nil
	}
	return &samples{say: do.Sample, wait: sampleWait, left: sampleLeft,
		turn: make(chan struct{}, 1), all: make(map[VoiceChoice]*sample)}
}

func (all *samples) get(ctx context.Context, voice VoiceChoice) ([]byte, error) {
	all.mu.Lock()
	it := all.all[voice]
	if it == nil {
		making, stop := context.WithCancel(context.Background())
		it = &sample{made: make(chan struct{}), stop: stop}
		all.all[voice] = it
		go all.run(making, voice, it)
	}
	it.waiting++
	all.mu.Unlock()
	defer func() {
		all.mu.Lock()
		it.waiting--
		all.mu.Unlock()
		time.AfterFunc(all.left, func() { all.drop(voice, it) })
	}()
	select {
	case <-it.made:
		return it.wav, it.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(all.wait):
		return nil, errMaking
	}
}

func (all *samples) run(ctx context.Context, voice VoiceChoice, it *sample) {
	defer it.stop()
	select {
	case all.turn <- struct{}{}:
		it.wav, it.err = all.render(ctx, voice)
		<-all.turn
	case <-ctx.Done():
		it.err = ctx.Err()
	}
	close(it.made)
	kept := sampleKept
	if it.err != nil {
		kept = 0
	}
	time.AfterFunc(kept, func() { all.forget(voice, it) })
}

func (all *samples) render(ctx context.Context, voice VoiceChoice) ([]byte, error) {
	dir, err := os.MkdirTemp("", "voice-sample-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	wav := filepath.Join(dir, "sample.wav")
	if err := all.say(ctx, voice, wav); err != nil {
		return nil, err
	}
	return os.ReadFile(wav)
}

// drop stops one that is not made yet and that nobody waits for.
func (all *samples) drop(voice VoiceChoice, it *sample) {
	select {
	case <-it.made:
		return
	default:
	}
	all.mu.Lock()
	defer all.mu.Unlock()
	if it.waiting == 0 {
		if all.all[voice] == it {
			delete(all.all, voice)
		}
		it.stop()
	}
}

func (all *samples) forget(voice VoiceChoice, it *sample) {
	all.mu.Lock()
	defer all.mu.Unlock()
	if all.all[voice] == it {
		delete(all.all, voice)
	}
}

// end stops what is being made.
func (all *samples) end() {
	if all == nil {
		return
	}
	all.mu.Lock()
	defer all.mu.Unlock()
	for _, it := range all.all {
		it.stop()
	}
}
