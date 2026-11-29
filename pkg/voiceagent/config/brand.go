package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/spf13/viper"
)

// AppSlug and AppName are Obey Voice's own: the product this repository ships
// and the one in force until a program says otherwise with SetProduct. Read
// CurrentProduct for the product actually running.
//
// AppSlug spells the name for paths:
//
//	~/.obey/agents/voice/<slug>/
//	~/.cache/<slug>/models/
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
	// ~/.obey/agents/voice/<Slug> and downloaded models in ~/.cache/<Slug>,
	// so two products on one machine share nothing. One path segment:
	// lower-case letters, digits and hyphens.
	Slug string
	// Command is what a user types to start it, and what help and error
	// messages tell them to type. Empty means Slug.
	Command string
	// Tagline is the line under the name in the launcher and at the top of
	// --help. Empty leaves it out.
	Tagline string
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
// Voice's settings, sessions, personas and models.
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
	applyProductLocked(p)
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
func applyProductLocked(p Product) {
	product.Store(&p)
	configDir = defaultConfigDirFor(p.Slug)
	configFile = filepath.Join(configDir, "config.yaml")
	v = viper.New()
	setDefaults(v)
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
	applyProductLocked(p)
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		product.Store(origProduct)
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

// DefaultModelsDir returns the default model download/cache directory.
func DefaultModelsDir() string {
	return filepath.Join(DefaultCacheDir(), "models")
}
