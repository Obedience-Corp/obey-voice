package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ModelsAdoption is what AdoptProductModels did with a product's old folder.
type ModelsAdoption struct {
	// Moved are the top-level entries now in the shared folder.
	Moved []string
	// Duplicates counts old files removed because the shared folder holds the
	// very same file (a hard link), so nothing was lost and no space freed.
	Duplicates int
	// Left are the top-level entries still in the old folder: the shared
	// folder has its own, and the two are not the same files.
	Left []string
}

// AdoptProductModels brings the models a product downloaded into its own
// folder (from) into the folder every product shares (into), so a product
// that already has its models does not download them again.
//
// It moves whole top-level entries the shared folder lacks and never merges
// inside one: a model folder is written as a unit, and half of one product's
// copy laid over half of another's is neither. Where both folders have an
// entry, the old copy is removed only file by file where it is the same file
// as the shared one; anything else is left where it is and reported. It is
// safe to run every start: once the old folder is gone it does nothing.
func AdoptProductModels(from, into string) (ModelsAdoption, error) {
	var done ModelsAdoption
	if sameFolder(from, into) {
		return done, nil
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return done, nil
		}
		return done, fmt.Errorf("models in %s: %w", from, err)
	}
	if len(entries) > 0 {
		if err := os.MkdirAll(into, 0o755); err != nil {
			return done, err
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		src, dst := filepath.Join(from, name), filepath.Join(into, name)
		if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
			err := os.Rename(src, dst)
			if err == nil {
				done.Moved = append(done.Moved, name)
				continue
			}
			if !errors.Is(err, syscall.EXDEV) {
				return done, fmt.Errorf("move %s to %s: %w", src, dst, err)
			}
			// Another disk: moving would be a copy of every model. Leave it.
			done.Left = append(done.Left, name)
			continue
		} else if err != nil {
			return done, err
		}
		removed, err := removeSameFiles(src, dst)
		done.Duplicates += removed
		if err != nil {
			return done, err
		}
		if _, err := os.Lstat(src); err == nil {
			done.Left = append(done.Left, name)
		}
	}
	// Gone only when empty; os.Remove refuses a folder with anything in it.
	_ = os.Remove(from)
	return done, nil
}

// removeSameFiles removes each file under old that is the same file as its
// counterpart under shared, and each link that reads the same as the shared
// one, then the folders that emptied. It never follows a link and never
// compares by size or name alone.
func removeSameFiles(old, shared string) (int, error) {
	info, err := os.Lstat(old)
	if err != nil {
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// A model cache links its files to the blobs that hold them. A link
		// that says the same as the shared folder's link is the same entry.
		target, err := os.Readlink(old)
		other, otherErr := os.Readlink(shared)
		if err != nil || otherErr != nil || target != other {
			return 0, nil
		}
		return 1, os.Remove(old)
	}
	if !info.IsDir() {
		other, err := os.Lstat(shared)
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, other) {
			return 0, nil
		}
		return 1, os.Remove(old)
	}
	entries, err := os.ReadDir(old)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		n, err := removeSameFiles(filepath.Join(old, entry.Name()), filepath.Join(shared, entry.Name()))
		removed += n
		if err != nil {
			return removed, err
		}
	}
	_ = os.Remove(old)
	return removed, nil
}

// AdoptOwnModels moves the running product's own model folder into the shared
// one. It does nothing for Obey Voice, whose folder is the shared one, or for
// an install whose models_dir was set to a folder of the user's choosing.
func AdoptOwnModels(cfg *Config) (ModelsAdoption, error) {
	into := ModelsDirFrom(cfg)
	if IsObeyVoice() || !sameFolder(into, DefaultModelsDir()) {
		return ModelsAdoption{}, nil
	}
	return AdoptProductModels(ProductModelsDir(), into)
}
