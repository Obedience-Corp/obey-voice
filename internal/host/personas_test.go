//go:build !windows

package host

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// standInPersonas is a computer with one persona, whose name can be changed.
func standInPersonas() *Personas {
	gone := &Refusal{Status: http.StatusNotFound, Code: CodeNoPersona, Message: "gone"}
	kept := map[string]Persona{"nora": {ID: "nora", Name: "Nora", Active: true}}
	return &Personas{
		List: func() (PersonaList, error) { return PersonaList{Personas: []Persona{kept["nora"]}}, nil },
		Show: func(id string) (Persona, error) {
			p, ok := kept[id]
			if !ok {
				return p, gone
			}
			p.Instructions = &Instructions{Text: "Be kind."}
			return p, nil
		},
		Create: func(c PersonaChange) (string, error) {
			if c.Name == nil {
				return "", &Refusal{Status: http.StatusBadRequest, Message: "a persona needs a name"}
			}
			kept["new"] = Persona{ID: "new", Name: *c.Name}
			return "new", nil
		},
		Change: func(id string, c PersonaChange) error {
			p, ok := kept[id]
			if !ok {
				return gone
			}
			if c.Name != nil {
				p.Name = *c.Name
			}
			kept[id] = p
			return nil
		},
		Delete: func(id string) error { delete(kept, id); return nil },
		Models: func(context.Context) (ModelList, error) { return ModelList{}, errors.New("no models today") },
		Voices: func(context.Context) (VoiceList, error) {
			return VoiceList{Providers: []VoiceProvider{{Name: "kokoro"}}}, nil
		},
		Folders: func(context.Context) (FolderList, error) {
			return FolderList{Folders: []Folder{{Name: "a", Path: "/a"}}}, nil
		},
		Sample: func(_ context.Context, v VoiceChoice, wav string) error {
			if v.Voice == "none" {
				return &Refusal{Status: http.StatusBadRequest, Message: "no such voice"}
			}
			return os.WriteFile(wav, []byte("RIFF "+v.Voice), 0o600)
		},
	}
}

func TestPersonasAreReadAndChanged(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	ask := func(method, path string, body, answer any) error {
		return call(t.Context(), tablet.server, tablet.host, method, path, body, answer)
	}
	var all PersonaList
	if err := ask(http.MethodGet, "/v1/personas", nil, &all); err != nil || len(all.Personas) != 1 || !all.Personas[0].Active {
		t.Fatalf("%+v, %v", all, err)
	}
	var one Persona
	if err := ask(http.MethodPost, "/v1/personas", PersonaChange{Name: new("Pip")}, &one); err != nil || one.ID != "new" || one.Name != "Pip" || one.Instructions == nil {
		t.Fatalf("%+v, %v", one, err)
	}
	if err := ask(http.MethodPatch, "/v1/personas/new", PersonaChange{Name: new("Pop")}, &one); err != nil || one.Name != "Pop" {
		t.Fatalf("%+v, %v", one, err)
	}
	if err := ask(http.MethodDelete, "/v1/personas/new", nil, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, ask(http.MethodGet, "/v1/personas/new", nil, &one), http.StatusNotFound, CodeNoPersona)
	wantRefusal(t, ask(http.MethodPatch, "/v1/personas/new", PersonaChange{}, &one), http.StatusNotFound, CodeNoPersona)
	wantRefusal(t, ask(http.MethodPost, "/v1/personas", "Pip", &one), http.StatusBadRequest, "")
	wantRefusal(t, ask(http.MethodPost, "/v1/personas", PersonaChange{Name: new(strings.Repeat("x", personaBody))}, &one), http.StatusBadRequest, "")
	if refusal := wantRefusal(t, ask(http.MethodGet, "/v1/models", nil, &struct{}{}), http.StatusInternalServerError, ""); refusal.Message != "no models today" {
		t.Error(refusal.Message)
	}
}

func TestPersonasNeedAccess(t *testing.T) {
	r := start(t)
	tablet, _ := r.paired(t, "tablet")
	for _, request := range []string{"GET /v1/personas", "GET /v1/personas/nora", "POST /v1/personas", "PATCH /v1/personas/nora", "DELETE /v1/personas/nora",
		"GET /v1/models", "GET /v1/voices", "GET /v1/voices/sample?provider=kokoro&voice=a", "GET /v1/folders"} {
		method, path, _ := strings.Cut(request, " ")
		err := call(t.Context(), tablet.server, tablet.host, method, path, nil, &struct{}{})
		wantRefusal(t, err, http.StatusForbidden, CodeNotGranted)
	}
}

func TestAVoiceSampleIsSent(t *testing.T) {
	r := start(t)
	tablet, known := r.granted(t, "tablet")
	get := func(query string) (*http.Response, string) {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+known.Address+"/v1/voices/sample?"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+known.Token)
		response, err := tablet.server.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response, string(body)
	}
	if response, body := get("provider=kokoro&voice=af+heart"); body != "RIFF af heart" || response.Header.Get("Content-Type") != "audio/wav" {
		t.Errorf("%s %q", response.Status, body)
	}
	for _, query := range []string{"provider=kokoro&voice=none", "provider=kokoro", ""} {
		if response, _ := get(query); response.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: %s", query, response.Status)
		}
	}
}

func TestSamplesAreMadeOnceAndOneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var made, now atomic.Int32
		all := newSamples(&Personas{Sample: func(_ context.Context, _ VoiceChoice, wav string) error {
			if now.Add(1) > 1 {
				t.Error("two at a time")
			}
			defer now.Add(-1)
			time.Sleep(30 * time.Second)
			made.Add(1)
			return os.WriteFile(wav, []byte("RIFF"), 0o600)
		}})
		a, b := VoiceChoice{"kokoro", "a"}, VoiceChoice{"kokoro", "b"}
		if _, err := all.get(t.Context(), a); !errors.Is(err, errMaking) {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for _, v := range []VoiceChoice{a, a, b} {
			wg.Go(func() {
				for {
					wav, err := all.get(t.Context(), v)
					if errors.Is(err, errMaking) {
						continue
					}
					if err != nil || string(wav) != "RIFF" {
						t.Errorf("%q, %v", wav, err)
					}
					return
				}
			})
		}
		wg.Wait()
		if n := made.Load(); n != 2 {
			t.Errorf("made %d", n)
		}
		time.Sleep(sampleKept + time.Second)
		synctest.Wait()
		if len(all.all) != 0 {
			t.Errorf("%d are kept", len(all.all))
		}
	})
}

func TestASampleNobodyWaitsForIsStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopped := make(chan struct{})
		all := newSamples(&Personas{Sample: func(ctx context.Context, v VoiceChoice, wav string) error {
			if v.Voice == "quick" {
				return os.WriteFile(wav, nil, 0o600)
			}
			<-ctx.Done()
			close(stopped)
			return ctx.Err()
		}})
		ctx, leave := context.WithTimeout(t.Context(), time.Second)
		defer leave()
		if _, err := all.get(ctx, VoiceChoice{"drama-3", "slow"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		begun := time.Now()
		if _, err := all.get(t.Context(), VoiceChoice{"kokoro", "quick"}); err != nil {
			t.Fatal(err)
		}
		<-stopped
		if waited := time.Since(begun); waited != sampleLeft {
			t.Errorf("waited %s", waited)
		}
		time.Sleep(sampleKept + sampleLeft)
	})
}
