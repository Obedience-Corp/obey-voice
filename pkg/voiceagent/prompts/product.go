package prompts

import (
	"bytes"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"sync"
)

// A product built on Obey Voice ships prompt documents of its own: at least
// its persona's. They join the embedded defaults as if they had been compiled
// in here, so everything that reads the defaults (Default, Shipped, Resolve,
// Seed, the catalog) sees one set.
//
// Two rules decide the set:
//
//   - A product file replaces the embedded file of the same name. A product
//     that ships persona.yaml has replaced the persona every install starts
//     with.
//   - A product that ships any persona document has brought its own cast, and
//     none of Obey Voice's persona documents remain. A focused product does
//     not offer Samantha and Jarvis beside its own assistant.
//
// The built-in documents a product keeps (system notes, group chat, routing)
// tell the model what application it is running in. Under a product they name
// the product: the model must not tell a Nora user they are in Obey Voice.
var (
	productMu   sync.RWMutex
	productName string
	productDocs fs.FS
	// defaultSet is the merged set, built on first use and dropped when the
	// product's documents change.
	defaultSet *defaultDocuments
)

type defaultFile struct {
	name string // file name, e.g. "persona.jarvis.yaml"
	data []byte
}

type defaultDocuments struct {
	files []defaultFile // in file-name order
	named map[shippedKey]int
}

// SetProductDocuments makes fsys the prompt documents of the product called
// name: *.yaml files at its root, named and written like the ones in
// defaults/. fsys may be nil for a product with none of its own. An empty
// name goes back to Obey Voice. Every document must load, so a product with a
// broken prompt fails at start-up and not in the middle of a conversation.
//
// config.SetProduct calls this; a program does not normally call it itself.
func SetProductDocuments(name string, fsys fs.FS) error {
	if name == builtInName {
		name = ""
	}
	set, err := mergeDefaults(name, fsys)
	if err != nil {
		return err
	}
	productMu.Lock()
	defer productMu.Unlock()
	productName, productDocs, defaultSet = name, fsys, set
	return nil
}

// builtInName is how the built-in documents name the application.
const builtInName = "Obey Voice"

// defaults returns the set of default documents in force.
func defaults() (*defaultDocuments, error) {
	productMu.RLock()
	set := defaultSet
	productMu.RUnlock()
	if set != nil {
		return set, nil
	}
	// Only reached before any product is set: Obey Voice's own documents.
	set, err := mergeDefaults("", nil)
	if err != nil {
		return nil, err
	}
	productMu.Lock()
	defer productMu.Unlock()
	if defaultSet == nil {
		defaultSet = set
	}
	return defaultSet, nil
}

func mergeDefaults(name string, product fs.FS) (*defaultDocuments, error) {
	embedded, err := readDefaultFiles(defaultsFS, "defaults")
	if err != nil {
		return nil, fmt.Errorf("reading embedded defaults: %w", err)
	}
	if name != "" {
		for i := range embedded {
			embedded[i].data = bytes.ReplaceAll(embedded[i].data, []byte(builtInName), []byte(name))
		}
	}
	var own []defaultFile
	if product != nil {
		if own, err = readDefaultFiles(product, "."); err != nil {
			return nil, fmt.Errorf("reading the product's prompt documents: %w", err)
		}
	}
	ownsPersonas := false
	kinds := map[string]Kind{}
	for _, f := range own {
		doc, err := Load(f.data)
		if err != nil {
			return nil, fmt.Errorf("product prompt document %s: %w", f.name, err)
		}
		kinds[f.name] = doc.Prompt.Kind
		ownsPersonas = ownsPersonas || doc.Prompt.Kind == KindPersona
	}

	merged := map[string][]byte{}
	for _, f := range embedded {
		if ownsPersonas {
			doc, err := Load(f.data)
			if err != nil {
				return nil, fmt.Errorf("embedded default %s: %w", f.name, err)
			}
			if doc.Prompt.Kind == KindPersona {
				continue
			}
		}
		merged[f.name] = f.data
	}
	for _, f := range own {
		merged[f.name] = f.data
	}
	set := &defaultDocuments{named: map[shippedKey]int{}}
	for name, data := range merged {
		set.files = append(set.files, defaultFile{name: name, data: data})
	}
	sort.Slice(set.files, func(i, j int) bool { return set.files[i].name < set.files[j].name })
	for i, f := range set.files {
		doc, err := Load(f.data)
		if err != nil {
			return nil, fmt.Errorf("default prompt document %s: %w", f.name, err)
		}
		key := shippedKey{doc.Prompt.Kind, doc.Prompt.Name}
		if prev, dup := set.named[key]; dup {
			return nil, fmt.Errorf("prompt documents %s and %s are both the %s named %q", set.files[prev].name, f.name, key.kind, key.name)
		}
		set.named[key] = i
	}
	if ownsPersonas {
		if _, ok := set.file(string(KindPersona) + ".yaml"); !ok {
			return nil, fmt.Errorf("a product that ships persona documents must ship persona.yaml, the persona an install starts with")
		}
	}
	return set, nil
}

func readDefaultFiles(fsys fs.FS, dir string) ([]defaultFile, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var files []defaultFile
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		name := e.Name()
		if dir != "." {
			name = dir + "/" + e.Name()
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		files = append(files, defaultFile{name: e.Name(), data: data})
	}
	return files, nil
}

func (d *defaultDocuments) file(name string) ([]byte, bool) {
	i := sort.Search(len(d.files), func(i int) bool { return d.files[i].name >= name })
	if i < len(d.files) && d.files[i].name == name {
		return d.files[i].data, true
	}
	return nil, false
}
