package prompts

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed defaults/*.yaml
var defaultsFS embed.FS

// startersFS holds minimal per-kind templates that seed new user-authored
// prompts (e.g. the create-persona form). Kept out of defaults/ so Seed and
// Catalog never treat them as runtime prompt documents.
//
//go:embed starters/*.yaml
var startersFS embed.FS

// Default returns the default document for a kind: defaults/<kind>.yaml, or
// the running product's file of that name.
func Default(kind Kind) (*Document, error) {
	set, err := defaults()
	if err != nil {
		return nil, err
	}
	data, ok := set.file(string(kind) + ".yaml")
	if !ok {
		return nil, fmt.Errorf("no embedded default prompt for kind %q", kind)
	}
	doc, err := Load(data)
	if err != nil {
		return nil, fmt.Errorf("embedded default %q: %w", kind, err)
	}
	return doc, nil
}

// Shipped returns every default document, in file-name order. One per kind is
// that kind's Default (defaults/<kind>.yaml); the rest are named documents the
// product ships beside it (samantha, veronica, jarvis, …). Companion personas are
// selectable; obey remains the kind default. A product's own documents are
// part of the set, as SetProductDocuments describes.
func Shipped() ([]*Document, error) {
	set, err := defaults()
	if err != nil {
		return nil, err
	}
	docs := make([]*Document, 0, len(set.files))
	for _, f := range set.files {
		doc, err := Load(f.data)
		if err != nil {
			return nil, fmt.Errorf("embedded default %s: %w", f.name, err)
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

type shippedKey struct {
	kind Kind
	name string
}

// shippedNamed returns a fresh copy of the default document for an exact
// kind/name pair, parsing only that document.
func shippedNamed(kind Kind, name string) (*Document, bool) {
	set, err := defaults()
	if err != nil {
		return nil, false
	}
	i, ok := set.named[shippedKey{kind, name}]
	if !ok {
		return nil, false
	}
	doc, err := Load(set.files[i].data)
	if err != nil {
		return nil, false
	}
	return doc, true
}

// Starter returns the embedded starter document for a kind — a minimal
// template meant to seed new user-authored prompts — at starters/<kind>.yaml.
func Starter(kind Kind) (*Document, error) {
	data, err := startersFS.ReadFile("starters/" + string(kind) + ".yaml")
	if err != nil {
		return nil, fmt.Errorf("no embedded starter prompt for kind %q", kind)
	}
	doc, err := Load(data)
	if err != nil {
		return nil, fmt.Errorf("embedded starter %q: %w", kind, err)
	}
	return doc, nil
}

// Resolver locates prompt documents with fixed precedence: an explicit
// path, then the user prompts directory (layout <dir>/<kind>/<name>.yaml
// or .md), then the embedded default for that kind — only when the requested
// name is empty or matches the embedded document's name.
//
// A missing user document named "uncle-fu" must NOT silently return the
// embedded "obey" persona. That footgun made the Personas editor and
// brain load the wrong identity whenever a profile's prompt ref was stale.
type Resolver struct {
	Path    string // explicit document path; wins when set
	UserDir string // user prompts directory; empty skips the layer
}

// Resolve loads the document for kind and name at the highest-precedence
// location that has one.
func (r Resolver) Resolve(kind Kind, name string) (*Document, error) {
	name = strings.TrimSpace(name)
	if r.Path != "" {
		return LoadFile(r.Path, kind)
	}
	if r.UserDir != "" && name != "" {
		for _, ext := range []string{".yaml", ".yml", ".md"} {
			path := filepath.Join(r.UserDir, string(kind), name+ext)
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return nil, fmt.Errorf("checking prompt file: %w", err)
			}
			return LoadFile(path, kind)
		}
	}
	return resolveEmbedded(kind, name)
}

// resolveEmbedded returns an embedded document only when the caller asked for
// it: the kind's default for an empty name, otherwise the shipped document
// carrying that exact name. A name no embedded document answers to is an
// error, never a silent substitution.
func resolveEmbedded(kind Kind, name string) (*Document, error) {
	doc, err := Default(kind)
	if err != nil {
		if name == "" {
			return nil, err
		}
		return nil, fmt.Errorf("no %s prompt named %q", kind, name)
	}
	if name == "" || name == doc.Prompt.Name {
		return doc, nil
	}
	if shipped, ok := shippedNamed(kind, name); ok {
		return shipped, nil
	}
	return nil, fmt.Errorf("no %s prompt named %q", kind, name)
}
