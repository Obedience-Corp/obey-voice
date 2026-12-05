package config

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/spf13/viper"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
)

// AppSlug and AppName are Obey Voice's own: the product this repository ships
// and the one in force until a program says otherwise with SetProduct. Read
// CurrentProduct for the product actually running.
//
// AppSlug spells the name for paths:
//
//	~/.obey/agents/voice/<slug>/
//	~/.cache/<slug>/
//
// and names the one folder every product downloads models into,
// ~/.cache/obey-voice/models/.
//
// Note: models/fixtures use ~/.cache (not OS UserCacheDir) so Linux/macOS
// share the same documented layout and migrations stay a simple rename.
const AppSlug = "obey-voice"

// AppName is the name as people say and write it.
const AppName = "Obey Voice"

// Product is what a program built on Obey Voice calls itself. Obey Voice is
// one product; a focused assistant built on the same engine is another.
type Product struct {
	// Name is the name as people say and write it: "Obey Voice", "Nora".
	Name string
	// Slug spells the name for the file system. The install lives in
	// ~/.obey/agents/voice/<Slug> and its cache in ~/.cache/<Slug>, so two
	// products on one machine share no settings, sessions or personas. They
	// do share downloaded models (see DefaultModelsDir). One path segment:
	// lower-case letters, digits and hyphens.
	Slug string
	// Command is what a user types to start it, and what help and error
	// messages tell them to type. Empty means Slug.
	Command string
	// Tagline is the line under the name in the launcher and at the top of
	// --help. Empty leaves it out.
	Tagline string

	// Personas are the product's own cast: persona profiles as *.yaml files
	// at the root, written like Obey Voice's shipped ones. When set, they are
	// the only personas a new install has; none of Obey Voice's are offered.
	// Each needs its prompt document in Prompts.
	Personas fs.FS
	// DefaultPersona is the id of the persona a new install starts with.
	// Required with Personas, and must be one of them.
	DefaultPersona string
	// Prompts are the product's prompt documents: *.yaml files at the root,
	// named and written like pkg/voiceagent/prompts/defaults. See
	// prompts.SetProductDocuments for how they combine with the built-in ones.
	Prompts fs.FS
	// Commands are the command-line subcommands the product keeps, by name:
	// {"continue", "config", "doctor", "models"}. Empty keeps all of them.
	// A product that is one assistant has no use for a meeting recorder or an
	// audiobook maker in its --help, and a command it leaves out is not
	// merely hidden: it does not exist. help is always kept.
	Commands []string

	// ChatOnly opens the application straight into the conversation. There
	// is no launcher menu: no meeting recorder, library, audiobooks or
	// persona browser to choose from, and leaving the conversation leaves
	// the program. For a product that is one assistant and nothing else.
	ChatOnly bool
	// ChatCommands are the slash commands the conversation offers, written
	// with their slash ("/clear", "/mute"). Empty offers all of them. /help
	// and /quit are always offered.
	ChatCommands []string

	// StayAwake turns name summon from "say the name every time" into a wake
	// word. Once the assistant has been addressed by name it stays in the
	// conversation: what is said next needs no name, and each exchange keeps
	// it awake. After this long with nothing addressed to it and no reply in
	// progress, it goes back to answering only to its name. The name said by
	// itself wakes it without being sent to the model.
	//
	// Zero, the default, keeps name summon as documented: the name is needed
	// on every request. It applies to the terminal app, and only when
	// name_summon_enabled is on. While the assistant is awake it answers
	// whatever it hears, whoever says it.
	StayAwake time.Duration

	// Defaults are the product's own default settings, by config key. They
	// sit above Obey Voice's built-in defaults and below what the user sets
	// in the config file or environment, so a product arrives configured and
	// stays adjustable.
	Defaults map[string]any

	// Tools are the product's own tools, offered to the model beside the
	// built-in ones wherever those are offered. The local Ollama provider
	// offers them; the others run their own tools. A user adds more as files
	// in the install's tools folder; see ToolsDir.
	Tools []Tool

	// Palette is the product's colours in the terminal: the conversation, the
	// command-line output and the banner. Empty is Obey Voice's look.
	Palette Palette
}

var obeyVoice = Product{Name: AppName, Slug: AppSlug, Command: AppSlug, Tagline: "voice · speed · signal"}

// product is the one in force. It changes at most once, before any config is
// read; see SetProduct. It is read from everywhere, including under mu, so it
// is an atomic value and not one more thing mu guards.
var (
	product    = func() *atomic.Pointer[Product] { p := new(atomic.Pointer[Product]); p.Store(&obeyVoice); return p }()
	productSet bool
	configRead atomic.Bool
)

// CurrentProduct reports the product this process is running as.
func CurrentProduct() Product {
	return *product.Load()
}

// IsObeyVoice reports whether the process is running as Obey Voice itself.
func IsObeyVoice() bool {
	return CurrentProduct().Slug == AppSlug
}

// SetProduct makes this process run as p: its name in what the user sees, and
// its own install and cache directories. Call it once, first thing in main,
// before anything loads or reads config. It is refused after that, because
// directories that move once a file has been read from them would split one
// install across two places.
//
// A program that never calls it runs as Obey Voice, which is what every
// existing embedder of pkg/voiceagent gets. Call it to stop sharing Obey
// Voice's settings, sessions and personas. Downloaded models stay shared.
func SetProduct(p Product) error {
	p, err := p.normalized()
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	if productSet {
		return fmt.Errorf("config: the product is already set to %q", CurrentProduct().Name)
	}
	if configRead.Load() {
		return errors.New("config: SetProduct must be called before any config is read")
	}
	if err := applyProductLocked(p); err != nil {
		return err
	}
	productSet = true
	return nil
}

func (p Product) normalized() (Product, error) {
	p.Name, p.Slug, p.Command, p.Tagline = strings.TrimSpace(p.Name), strings.TrimSpace(p.Slug), strings.TrimSpace(p.Command), strings.TrimSpace(p.Tagline)
	if p.Name == "" {
		return p, errors.New("config: a product needs a name")
	}
	if !validSlug(p.Slug) {
		return p, fmt.Errorf("config: product slug %q must be lower-case letters, digits and hyphens, starting with a letter", p.Slug)
	}
	if p.Command == "" {
		p.Command = p.Slug
	}
	if strings.ContainsAny(p.Command, " \t\r\n/\\") {
		return p, fmt.Errorf("config: product command %q must be one word", p.Command)
	}
	if p.StayAwake < 0 {
		return p, errors.New("config: a product's StayAwake cannot be negative")
	}
	palette, err := p.Palette.normalized()
	if err != nil {
		return p, err
	}
	p.Palette = palette
	p.DefaultPersona = strings.TrimSpace(p.DefaultPersona)
	if (p.Personas != nil) != (p.DefaultPersona != "") {
		return p, errors.New("config: a product sets Personas and DefaultPersona together")
	}
	if p.Personas != nil && p.Prompts == nil {
		return p, errors.New("config: a product with its own Personas needs their prompt documents in Prompts")
	}
	if err := checkTools(p.Tools); err != nil {
		return p, fmt.Errorf("config: product %w", err)
	}
	known := SchemaKeys()
	for key := range p.Defaults {
		if !slices.Contains(known, key) {
			return p, fmt.Errorf("config: product default %q is not a config key", key)
		}
		if key == "active_persona" {
			return p, errors.New("config: set the starting persona with DefaultPersona, not a default for active_persona")
		}
	}
	return p, nil
}

func validSlug(slug string) bool {
	if slug == "" || len(slug) > 64 || slug[0] < 'a' || slug[0] > 'z' {
		return false
	}
	for _, r := range slug {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// applyProductLocked re-points everything derived from the product at start-up:
// the install root, the config file, and the defaults that hold paths.
func applyProductLocked(p Product) error {
	if err := prompts.SetProductDocuments(p.Name, p.Prompts); err != nil {
		return fmt.Errorf("config: product %q: %w", p.Name, err)
	}
	product.Store(&p)
	configDir = defaultConfigDirFor(p.Slug)
	configFile = filepath.Join(configDir, "config.yaml")
	v = viper.New()
	setDefaults(v)
	return nil
}

// applyProductDefaults lays the running product's defaults over the built-in
// ones. setDefaults ends with it, so every place that builds a default set
// (a load, Defaults, the test helpers) gets the same one.
func applyProductDefaults(vp *viper.Viper) {
	running := CurrentProduct()
	if running.DefaultPersona != "" {
		vp.SetDefault("active_persona", running.DefaultPersona)
		// Before a persona profile is applied (LoadRaw, a headless run) the
		// built-in values would still name Obey and its prompt document,
		// which a product with its own cast does not have. The agent is
		// named for the product unless Defaults says otherwise.
		vp.SetDefault("persona", running.DefaultPersona)
		vp.SetDefault("agent_name", running.Name)
	}
	for key, value := range running.Defaults {
		vp.SetDefault(key, value)
	}
}

// SetProductForTest runs the rest of t as product p, in the test's own install
// root, and puts everything back afterwards.
func SetProductForTest(t interface {
	Helper()
	Cleanup(func())
	Fatalf(string, ...any)
}, p Product) {
	t.Helper()
	p, err := p.normalized()
	if err != nil {
		t.Fatalf("SetProductForTest: %v", err)
	}
	mu.Lock()
	origProduct, origSet, origDir, origFile, origViper := product.Load(), productSet, configDir, configFile, v
	err = applyProductLocked(p)
	mu.Unlock()
	if err != nil {
		t.Fatalf("SetProductForTest: %v", err)
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		product.Store(origProduct)
		_ = prompts.SetProductDocuments(origProduct.Name, origProduct.Prompts)
		productSet, configDir, configFile, v = origSet, origDir, origFile, origViper
	})
}

func defaultConfigDirFor(slug string) string {
	return filepath.Join(homeDir(), ".obey", "agents", "voice", slug)
}

// DefaultConfigDir returns the default on-disk config root for this install.
func DefaultConfigDir() string {
	return defaultConfigDirFor(CurrentProduct().Slug)
}

// DefaultCacheDir returns the default cache root (~/.cache/<slug>). Unlike
// the install root it is not redirected in tests, which read downloaded models.
func DefaultCacheDir() string {
	return filepath.Join(osHomeDir(), ".cache", CurrentProduct().Slug)
}

// DefaultModelsDir returns the default model download/cache directory. It is
// the same folder for every product, ~/.cache/obey-voice/models, so a second
// product on a machine downloads nothing the first already has.
func DefaultModelsDir() string {
	return filepath.Join(osHomeDir(), ".cache", AppSlug, "models")
}

// ProductModelsDir is where a product kept its own copy of the models before
// products shared one folder: ~/.cache/<slug>/models. Under a test it is in
// the test's home, so no test can move a real install's models.
func ProductModelsDir() string {
	return filepath.Join(homeDir(), ".cache", CurrentProduct().Slug, "models")
}
