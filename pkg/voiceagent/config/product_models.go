package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Every product built on Obey Voice keeps downloaded models in one folder, so
// installing a second product downloads nothing the first already has. That
// makes `models clean` a shared concern: one product cannot work out what
// another needs, because the other's defaults and personas are compiled into
// the other's binary. So each product writes down what it needs, in its own
// install folder, and clean keeps what any of them wrote.

// modelClaimsFile is the record, in a product's install folder.
const modelClaimsFile = "model-claims.json"

// ModelClaims is what one product needs from a models folder, as it last
// recorded it.
type ModelClaims struct {
	// Product and Slug name the product that wrote the record.
	Product string `json:"product"`
	Slug    string `json:"slug"`
	// Command is what a user types to run the product.
	Command string `json:"command"`
	// ModelsDir is the folder the paths were resolved against. A record for
	// another folder says nothing about this one.
	ModelsDir string `json:"models_dir"`
	// Paths are the files and folders the product must keep.
	Paths []string `json:"paths"`
	// Kept are the same assets as a person would list them, with the reason.
	Kept []ProtectedPath `json:"kept"`
	// WholeFolder is set when the product owns top-level entries it cannot
	// list (see ownership.suppressRoot): nothing at the top of the folder is
	// safe to remove.
	WholeFolder bool      `json:"whole_folder,omitempty"`
	RecordedAt  time.Time `json:"recorded_at"`
}

// modelsFolderFile names the folder a product downloads into, in its install
// folder. It is written before the first download, so a product is known to
// use a folder from the moment it can have put anything there, whether or not
// it ever gets as far as recording what it needs.
const modelsFolderFile = "models-folder.json"

type modelsFolderNote struct {
	ModelsDir string `json:"models_dir"`
}

// NoteModelsFolder writes down that the running product keeps models in dir.
func NoteModelsFolder(dir string) error {
	dir = filepath.Clean(dir)
	path := filepath.Join(ConfigDir(), modelsFolderFile)
	if noted, ok := notedModelsFolder(ConfigDir()); ok && noted == dir {
		return nil
	}
	data, err := json.Marshal(modelsFolderNote{ModelsDir: dir})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(ConfigDir(), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'))
}

func notedModelsFolder(install string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(install, modelsFolderFile))
	if err != nil {
		return "", false
	}
	var note modelsFolderNote
	if json.Unmarshal(data, &note) != nil || strings.TrimSpace(note.ModelsDir) == "" {
		return "", false
	}
	return note.ModelsDir, true
}

// Record writes this product's claims on its models folder to its install
// folder, for the other products that share the folder to read.
func (rs RequiredSet) Record() error {
	running := CurrentProduct()
	claims := ModelClaims{
		Product: running.Name, Slug: running.Slug, Command: running.Command, ModelsDir: rs.ModelsDir,
		Paths: make([]string, 0, len(rs.own.required)), Kept: rs.Protected,
		WholeFolder: rs.own.suppressRoot, RecordedAt: time.Now().UTC(),
	}
	for p := range rs.own.required {
		claims.Paths = append(claims.Paths, p)
	}
	sort.Strings(claims.Paths)
	data, err := json.MarshalIndent(claims, "", "  ")
	if err != nil {
		return err
	}
	dir := ConfigDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, modelClaimsFile), append(data, '\n')); err != nil {
		return err
	}
	return NoteModelsFolder(rs.ModelsDir)
}

// SiblingModels is what the other products installed for this user need from
// a models folder.
type SiblingModels struct {
	// Claims are the records of the products that use the folder.
	Claims []ModelClaims
	// Unrecorded names the products that use the folder and have written no
	// record, so what they need is unknown.
	Unrecorded []string
}

// SiblingModelClaims reads what the other installed products need from
// modelsDir. Installs sit side by side, one folder per product; a program
// whose install folder was put somewhere of its own has no siblings to find.
func SiblingModelClaims(modelsDir string) (SiblingModels, error) {
	var found SiblingModels
	own := ConfigDir()
	running := CurrentProduct()
	if filepath.Base(own) != running.Slug {
		return found, nil
	}
	root := filepath.Dir(own)
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return found, nil
		}
		return found, fmt.Errorf("other products' installs under %s: %w", root, err)
	}
	for _, entry := range entries {
		slug := entry.Name()
		if !entry.IsDir() || slug == running.Slug || !validSlug(slug) {
			continue
		}
		install := filepath.Join(root, slug)
		claims, recorded, err := readModelClaims(install, slug)
		if err != nil {
			return found, err
		}
		noted, hasNote := notedModelsFolder(install)
		switch {
		case recorded && sameFolder(claims.ModelsDir, modelsDir):
			found.Claims = append(found.Claims, claims)
		case hasNote:
			// It downloads here and its record, if any, is for another
			// folder: what it needs from this one is unknown.
			if sameFolder(noted, modelsDir) {
				found.Unrecorded = append(found.Unrecorded, slug)
			}
		case !recorded:
			// Neither file: built before products shared a folder. It keeps
			// its models where it always did.
			if sameFolder(unrecordedModelsDir(install, slug), modelsDir) {
				found.Unrecorded = append(found.Unrecorded, slug)
			}
		}
	}
	return found, nil
}

func readModelClaims(install, slug string) (ModelClaims, bool, error) {
	path := filepath.Join(install, modelClaimsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ModelClaims{}, false, nil
	}
	if err != nil {
		return ModelClaims{}, false, fmt.Errorf("%s's record of the models it needs: %w", slug, err)
	}
	var claims ModelClaims
	if err := json.Unmarshal(data, &claims); err != nil {
		return ModelClaims{}, false, fmt.Errorf("%s's record of the models it needs (%s) cannot be read: %w", slug, path, err)
	}
	if claims.Slug == "" {
		claims.Slug = slug
	}
	if claims.Product == "" {
		claims.Product = slug
	}
	if claims.Command == "" {
		claims.Command = slug
	}
	return claims, true, nil
}

// unrecordedModelsDir is where a product built before the shared folder keeps
// its models: what its config file says, or else ~/.cache/<slug>/models,
// which for Obey Voice is the folder every product now shares.
func unrecordedModelsDir(install, slug string) string {
	if data, err := os.ReadFile(filepath.Join(install, "config.yaml")); err == nil {
		var settings struct {
			ModelsDir string `yaml:"models_dir"`
		}
		if yaml.Unmarshal(data, &settings) == nil && strings.TrimSpace(settings.ModelsDir) != "" {
			return expandHome(strings.TrimSpace(settings.ModelsDir))
		}
	}
	return filepath.Join(osHomeDir(), ".cache", slug, "models")
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(filepath.ToSlash(path), "~/") {
		return filepath.Join(osHomeDir(), strings.TrimPrefix(path, "~"))
	}
	return path
}

func sameFolder(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || resolveSymlinks(a) == resolveSymlinks(b)
}

// KeepForSiblings adds what the other installed products need to the set, so
// clean can never offer it. Their assets join the kept list under the
// product's name.
//
// It fails closed, like the rest of the required set. A product that uses the
// folder and has written no record makes the set LeftoversOnly: interrupted
// downloads may go, and no model may.
func (rs *RequiredSet) KeepForSiblings() error {
	siblings, err := SiblingModelClaims(rs.ModelsDir)
	if err != nil {
		return err
	}
	for _, claims := range siblings.Claims {
		for _, raw := range claims.Paths {
			if p, ok := rs.underModelsDir(raw); ok {
				rs.own.add(p, rs.ModelsDir)
			}
		}
		rs.own.suppressRoot = rs.own.suppressRoot || claims.WholeFolder
		for _, kept := range claims.Kept {
			if p, ok := rs.underModelsDir(kept.Path); ok && pathExists(p) {
				rs.Protected = append(rs.Protected, ProtectedPath{Path: p, Reason: claims.Product + ": " + kept.Reason})
			}
		}
	}
	rs.sortProtected()
	rs.LeftoversOnly = siblings.Unrecorded
	return nil
}

// MoveNotes says, for each other product that keeps its models in from, what
// to run so it follows a move to dest. A move changes only the settings of
// the product that ran it; without this the others would find their folder
// gone and download everything again.
func (s SiblingModels) MoveNotes(dest string) []string {
	var notes []string
	note := func(name, command string) {
		notes = append(notes, fmt.Sprintf("%s keeps its models in the old folder too; run `%s config set models_dir %s` so it uses the new one", name, command, dest))
	}
	for _, claims := range s.Claims {
		note(claims.Product, claims.Command)
	}
	for _, slug := range s.Unrecorded {
		note(slug, slug)
	}
	return notes
}
