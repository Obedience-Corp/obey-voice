package persona

import (
	"cmp"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"runtime"
	"slices"
	"sort"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Shipped personas live in shipped/*.yaml. Adding an internal persona is two
// files: this profile and pkg/voiceagent/prompts/defaults/persona.<id>.yaml.
// There is no Go special case per companion, and no "legacy default" besides
// DefaultID (obey), which is the fresh-install active persona.
//
//go:embed shipped/*.yaml
var shippedFS embed.FS

var (
	shippedOnce sync.Once
	shippedErr  error
	shippedAll  []*Profile
)

// shippedProfiles is the catalog a new install is seeded from, default first:
// the running product's own personas when it has them, otherwise Obey Voice's.
func shippedProfiles() []*Profile {
	if running := config.CurrentProduct(); running.Personas != nil {
		// A product's catalog is a handful of small files, and tests swap
		// products, so it is read each time and not cached.
		list, err := readCatalog(running.Personas, ".", running.DefaultPersona)
		if err != nil {
			panic(fmt.Errorf("persona: product %q: %w", running.Name, err))
		}
		return list
	}
	shippedOnce.Do(func() {
		shippedAll, shippedErr = readCatalog(shippedFS, "shipped", ObeyID)
	})
	if shippedErr != nil {
		panic(shippedErr)
	}
	out := make([]*Profile, len(shippedAll))
	for i, p := range shippedAll {
		cp := *p
		cp.Aliases = slices.Clone(p.Aliases)
		useVoiceFor(runtime.GOOS, &cp)
		out[i] = &cp
	}
	return out
}

// kokoroVoices are Kokoro voices for the personas that ship with Phonon,
// whose engines need Ollama on macOS or a source build on Linux. They are what
// those personas ship with on Windows.
var kokoroVoices = map[string]string{
	ObeyID:     "af_nicole",
	"samantha": "af_heart",
	"jarvis":   "bm_george",
	"veronica": "bf_emma",
	"dylan":    "am_puck",
}

// UseKokoroVoice gives persona id a Kokoro voice in place of the one it has.
func UseKokoroVoice(id string) (*Profile, error) {
	p, err := Load(id)
	if err != nil {
		return nil, err
	}
	return UpdateStack(id, p.Brain, TTS{Provider: "kokoro", Voice: cmp.Or(kokoroVoices[id], config.DefaultKokoroVoice)})
}

func useVoiceFor(goos string, p *Profile) {
	voice := kokoroVoices[p.ID]
	if goos == "windows" && voice != "" && p.TTS.Provider == config.OpenAISpeechProviderName {
		p.TTS.Provider, p.TTS.Voice = "kokoro", voice
	}
}

// CheckCatalog reports whether fsys is a usable persona catalog with
// defaultID in it. A product's catalog is checked with it at start-up, so a
// broken one stops the program with a message and not a panic on first load.
func CheckCatalog(fsys fs.FS, defaultID string) error {
	_, err := readCatalog(fsys, ".", defaultID)
	return err
}

// readCatalog reads every *.yaml profile in dir of fsys, default first and
// the rest by id.
func readCatalog(fsys fs.FS, dir, defaultID string) ([]*Profile, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("persona: read shipped catalog: %w", err)
	}
	var list []*Profile
	seen := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".yaml" {
			continue
		}
		name := entry.Name()
		data, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("persona: read shipped %s: %w", name, err)
		}
		p, err := decodeShipped(data)
		if err != nil {
			return nil, fmt.Errorf("persona: shipped %s: %w", name, err)
		}
		if prev, ok := seen[p.ID]; ok {
			return nil, fmt.Errorf("persona: duplicate shipped id %q (%s and %s)", p.ID, prev, name)
		}
		seen[p.ID] = name
		list = append(list, p)
	}
	if _, ok := seen[defaultID]; !ok {
		return nil, fmt.Errorf("persona: shipped catalog missing default id %q", defaultID)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].ID == defaultID {
			return true
		}
		if list[j].ID == defaultID {
			return false
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

func decodeShipped(data []byte) (*Profile, error) {
	var p Profile
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if !p.Builtin {
		return nil, fmt.Errorf("%s: shipped profiles must set builtin: true", p.ID)
	}
	if p.Prompts.Persona != p.ID {
		return nil, fmt.Errorf("%s: prompts.persona must be the profile id", p.ID)
	}
	return &p, nil
}

// ShippedIDs returns every catalog id, default first, then alphabetical.
func ShippedIDs() []string {
	list := shippedProfiles()
	ids := make([]string, len(list))
	for i, p := range list {
		ids[i] = p.ID
	}
	return ids
}
