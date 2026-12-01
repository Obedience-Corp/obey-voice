package config

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeModel(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("model "+filepath.Base(path)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setNeeding is a product's required set: the named top-level entries of dir.
func setNeeding(dir string, names ...string) RequiredSet {
	set := RequiredSet{ModelsDir: dir, realModelsDir: resolveSymlinks(dir), own: newOwnership()}
	for _, name := range names {
		p := filepath.Join(dir, name)
		set.add(assetClaim{own: []string{p}, show: []string{p}, reason: "needs " + name})
	}
	return set
}

func candidateNames(t *testing.T, set RequiredSet) []string {
	t.Helper()
	candidates, err := set.CleanCandidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range candidates {
		names = append(names, c.Rel)
	}
	return names
}

// installs is a home with product installs side by side, and one models
// folder they may share.
func installs(t *testing.T) (root, models string) {
	t.Helper()
	home := t.TempDir()
	return filepath.Join(home, "installs"), filepath.Join(home, "models")
}

// runAs makes the test run as the product whose install is root/<slug>.
func runAs(t *testing.T, root string, p Product) {
	t.Helper()
	SetProductForTest(t, p)
	SetConfigDirForTest(t, filepath.Join(root, p.Slug))
}

// Every product downloads into the one folder, and it is Obey Voice's.
func TestEveryProductSharesOneModelsFolder(t *testing.T) {
	obeyVoice := DefaultModelsDir()
	if want := filepath.Join(osHomeDir(), ".cache", "obey-voice", "models"); obeyVoice != want {
		t.Fatalf("Obey Voice's models folder = %s, want %s", obeyVoice, want)
	}
	SetProductForTest(t, Product{Name: "Nora", Slug: "nora"})
	if got := DefaultModelsDir(); got != obeyVoice {
		t.Errorf("Nora's models folder = %s, want the shared %s", got, obeyVoice)
	}
	if got := ModelsDir(); got != obeyVoice {
		t.Errorf("Nora's default models_dir = %s, want the shared %s", got, obeyVoice)
	}
	// The rest of its cache, and the folder it used to download into, are
	// its own; the old folder is never a real one under a test.
	if !strings.HasSuffix(DefaultCacheDir(), filepath.Join(".cache", "nora")) {
		t.Errorf("Nora's cache = %s", DefaultCacheDir())
	}
	old := ProductModelsDir()
	if !strings.HasSuffix(old, filepath.Join(".cache", "nora", "models")) || strings.HasPrefix(old, osHomeDir()+string(filepath.Separator)) {
		t.Errorf("Nora's old models folder under a test = %s, want one in the test's home", old)
	}
}

// What one product needs, the other's clean never offers; what neither needs
// is still offered.
func TestCleanKeepsWhatAnotherProductRecorded(t *testing.T) {
	root, models := installs(t)
	for _, name := range []string{"parakeet/model.onnx", "phonon/voice.bin", "qwen/model.bin", "kokoro/model.onnx"} {
		writeModel(t, filepath.Join(models, name))
	}

	runAs(t, root, Product{Name: "Nora", Slug: "nora"})
	if err := setNeeding(models, "parakeet", "phonon").Record(); err != nil {
		t.Fatal(err)
	}

	SetProductForTest(t, Product{Name: AppName, Slug: AppSlug})
	SetConfigDirForTest(t, filepath.Join(root, AppSlug))
	set := setNeeding(models, "parakeet", "qwen")
	if got := candidateNames(t, set); !slices.Equal(got, []string{"kokoro", "phonon"}) {
		t.Fatalf("without the other product, candidates = %q", got)
	}
	if err := set.KeepForSiblings(); err != nil {
		t.Fatal(err)
	}
	if got := candidateNames(t, set); !slices.Equal(got, []string{"kokoro"}) {
		t.Fatalf("candidates = %q, want only what neither product needs", got)
	}
	if len(set.LeftoversOnly) != 0 {
		t.Errorf("a recorded sibling limited the clean: %q", set.LeftoversOnly)
	}
	var reasons []string
	for _, kept := range set.Protected {
		reasons = append(reasons, filepath.Base(kept.Path)+": "+kept.Reason)
	}
	if !slices.Contains(reasons, "phonon: Nora: needs phonon") {
		t.Errorf("the kept list does not name the other product: %q", reasons)
	}
}

// A record for another folder says nothing about this one.
func TestARecordForAnotherFolderProtectsNothingHere(t *testing.T) {
	root, models := installs(t)
	elsewhere := filepath.Join(t.TempDir(), "models")
	writeModel(t, filepath.Join(models, "phonon/voice.bin"))
	writeModel(t, filepath.Join(elsewhere, "phonon/voice.bin"))

	runAs(t, root, Product{Name: "Nora", Slug: "nora"})
	if err := setNeeding(elsewhere, "phonon").Record(); err != nil {
		t.Fatal(err)
	}
	runAs(t, root, Product{Name: "Other", Slug: "other"})
	set := setNeeding(models)
	if err := set.KeepForSiblings(); err != nil {
		t.Fatal(err)
	}
	if got := candidateNames(t, set); !slices.Equal(got, []string{"phonon"}) || len(set.LeftoversOnly) != 0 {
		t.Fatalf("candidates = %q, leftovers only = %q", got, set.LeftoversOnly)
	}
}

// A product that shares the folder and has written no record could need
// anything in it. No model is offered then, only interrupted downloads.
func TestCleanOffersOnlyLeftoversBesideAnUnrecordedProduct(t *testing.T) {
	root, models := installs(t)
	writeModel(t, filepath.Join(models, "qwen/model.bin"))
	writeModel(t, filepath.Join(models, "model.onnx.123.part"))

	cases := []struct {
		name    string
		slug    string
		config  string
		sharing bool
	}{
		// Built before the shared folder, it downloads to its own.
		{name: "an older product with default settings", slug: "festival-voice"},
		{name: "an older product pointed at this folder", slug: "festival-voice", config: "models_dir: " + models + "\n", sharing: true},
		{name: "an older product pointed elsewhere", slug: "festival-voice", config: "models_dir: /somewhere/else\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			install := filepath.Join(root, tc.slug)
			if err := os.MkdirAll(install, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(install) })
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(install, "config.yaml"), []byte(tc.config), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			runAs(t, root, Product{Name: "Nora", Slug: "nora"})
			set := setNeeding(models)
			if err := set.KeepForSiblings(); err != nil {
				t.Fatal(err)
			}
			got := candidateNames(t, set)
			if tc.sharing {
				if !slices.Equal(got, []string{"model.onnx.123.part"}) || !slices.Equal(set.LeftoversOnly, []string{tc.slug}) {
					t.Fatalf("candidates = %q, leftovers only = %q", got, set.LeftoversOnly)
				}
				return
			}
			if !slices.Equal(got, []string{"model.onnx.123.part", "qwen"}) || len(set.LeftoversOnly) != 0 {
				t.Fatalf("candidates = %q, leftovers only = %q", got, set.LeftoversOnly)
			}
		})
	}
}

// Obey Voice has always downloaded into the folder that is now shared, so an
// Obey Voice install with no record is a sibling whose needs are unknown.
func TestAnUnrecordedObeyVoiceInstallSharesTheDefaultFolder(t *testing.T) {
	root, _ := installs(t)
	if err := os.MkdirAll(filepath.Join(root, AppSlug), 0o755); err != nil {
		t.Fatal(err)
	}
	runAs(t, root, Product{Name: "Nora", Slug: "nora"})
	found, err := SiblingModelClaims(DefaultModelsDir())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(found.Unrecorded, []string{AppSlug}) {
		t.Fatalf("unrecorded = %q, want Obey Voice", found.Unrecorded)
	}
	notes := found.MoveNotes("/big/disk/models")
	if len(notes) != 1 || !strings.Contains(notes[0], "`obey-voice config set models_dir /big/disk/models`") {
		t.Fatalf("move notes = %q", notes)
	}
}

// A record that cannot be read stops the clean; it is never read as "needs
// nothing".
func TestAnUnreadableRecordFailsTheClean(t *testing.T) {
	root, models := installs(t)
	install := filepath.Join(root, "nora")
	if err := os.MkdirAll(install, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(install, modelClaimsFile), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	runAs(t, root, Product{Name: "Other", Slug: "other"})
	set := setNeeding(models)
	if err := set.KeepForSiblings(); err == nil || !strings.Contains(err.Error(), "nora") {
		t.Fatalf("err = %v", err)
	}
}

func TestAdoptProductModels(t *testing.T) {
	home := t.TempDir()
	old, shared := filepath.Join(home, "nora", "models"), filepath.Join(home, "obey-voice", "models")

	// Only the product has it: it moves.
	writeModel(t, filepath.Join(old, "speaker/titanet.onnx"))
	// Both have it and they are the same files (hard links): the old goes.
	writeModel(t, filepath.Join(shared, "parakeet/encoder.onnx"))
	if err := os.MkdirAll(filepath.Join(old, "parakeet"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(shared, "parakeet/encoder.onnx"), filepath.Join(old, "parakeet/encoder.onnx")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	// A cache's link to its blob, the same in both: the old link goes. One
	// that points somewhere else stays.
	for _, dir := range []string{shared, old} {
		if err := os.Symlink("../encoder.onnx", filepath.Join(dir, "parakeet", "snapshot")); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
	}
	// Both have it and they are separate copies: the old stays, untouched,
	// and nothing is merged into the shared one.
	writeModel(t, filepath.Join(shared, "phonon/model.bin"))
	writeModel(t, filepath.Join(old, "phonon/model.bin"))
	writeModel(t, filepath.Join(old, "phonon/extra.bin"))
	if err := os.Symlink("model.bin", filepath.Join(shared, "phonon", "current")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("extra.bin", filepath.Join(old, "phonon", "current")); err != nil {
		t.Fatal(err)
	}

	done, err := AdoptProductModels(old, shared)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(done.Moved, []string{"speaker"}) || done.Duplicates != 2 || !slices.Equal(done.Left, []string{"phonon"}) {
		t.Fatalf("adoption = %+v", done)
	}
	for _, want := range []string{"speaker/titanet.onnx", "parakeet/encoder.onnx", "phonon/model.bin"} {
		if _, err := os.Stat(filepath.Join(shared, want)); err != nil {
			t.Errorf("shared folder lacks %s: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(shared, "phonon/extra.bin")); err == nil {
		t.Error("a file was merged into a model folder the shared folder already had")
	}
	for _, gone := range []string{"speaker", "parakeet"} {
		if _, err := os.Stat(filepath.Join(old, gone)); err == nil {
			t.Errorf("old %s is still there", gone)
		}
	}
	for _, kept := range []string{"phonon/model.bin", "phonon/extra.bin", "phonon/current"} {
		if _, err := os.Lstat(filepath.Join(old, kept)); err != nil {
			t.Errorf("a separate copy was removed: %s", kept)
		}
	}

	// Again changes nothing; and once the old folder empties, it goes.
	again, err := AdoptProductModels(old, shared)
	if err != nil || len(again.Moved) != 0 || again.Duplicates != 0 {
		t.Fatalf("second run = %+v, %v", again, err)
	}
	if err := os.RemoveAll(filepath.Join(old, "phonon")); err != nil {
		t.Fatal(err)
	}
	if _, err := AdoptProductModels(old, shared); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the emptied old folder was left behind")
	}
	if done, err := AdoptProductModels(old, shared); err != nil || len(done.Moved)+len(done.Left)+done.Duplicates != 0 {
		t.Fatalf("with no old folder: %+v, %v", done, err)
	}
}

// Obey Voice's folder is the shared one, and a folder the user chose is
// theirs: neither is adopted from or into.
func TestAdoptOwnModelsOnlyForAProductOnTheSharedFolder(t *testing.T) {
	SetProductForTest(t, Product{Name: "Nora", Slug: "nora"})
	old := ProductModelsDir()
	writeModel(t, filepath.Join(old, "speaker/titanet.onnx"))
	t.Cleanup(func() { os.RemoveAll(filepath.Dir(old)) })

	chosen := filepath.Join(t.TempDir(), "models")
	if done, err := AdoptOwnModels(&Config{ModelsDir: chosen}); err != nil || len(done.Moved) != 0 {
		t.Fatalf("a chosen folder was adopted into: %+v, %v", done, err)
	}
	if _, err := os.Stat(filepath.Join(old, "speaker/titanet.onnx")); err != nil {
		t.Fatalf("the old folder was touched: %v", err)
	}
}

// A product says which folder it downloads into before its first download.
// From then on it shares the folder, record or no record: one that never got
// as far as recording what it needs must not be read as needing nothing.
func TestAProductThatNotedTheFolderSharesItBeforeItRecords(t *testing.T) {
	root, models := installs(t)
	writeModel(t, filepath.Join(models, "keyword/model.onnx"))
	elsewhere := filepath.Join(t.TempDir(), "models")

	asObeyVoice := func(t *testing.T) RequiredSet {
		SetProductForTest(t, Product{Name: AppName, Slug: AppSlug})
		SetConfigDirForTest(t, filepath.Join(root, AppSlug))
		set := setNeeding(models)
		if err := set.KeepForSiblings(); err != nil {
			t.Fatal(err)
		}
		return set
	}

	t.Run("noted, never recorded", func(t *testing.T) {
		runAs(t, root, Product{Name: "Nora", Slug: "nora"})
		if err := NoteModelsFolder(models); err != nil {
			t.Fatal(err)
		}
		set := asObeyVoice(t)
		if got := candidateNames(t, set); len(got) != 0 || !slices.Equal(set.LeftoversOnly, []string{"nora"}) {
			t.Fatalf("candidates = %q, leftovers only = %q", got, set.LeftoversOnly)
		}
	})
	t.Run("recorded for another folder, then moved here", func(t *testing.T) {
		runAs(t, root, Product{Name: "Nora", Slug: "nora"})
		if err := setNeeding(elsewhere, "keyword").Record(); err != nil {
			t.Fatal(err)
		}
		if err := NoteModelsFolder(models); err != nil {
			t.Fatal(err)
		}
		set := asObeyVoice(t)
		if got := candidateNames(t, set); len(got) != 0 || !slices.Equal(set.LeftoversOnly, []string{"nora"}) {
			t.Fatalf("candidates = %q, leftovers only = %q", got, set.LeftoversOnly)
		}
	})
	t.Run("recorded here", func(t *testing.T) {
		runAs(t, root, Product{Name: "Nora", Slug: "nora"})
		if err := setNeeding(models).Record(); err != nil {
			t.Fatal(err)
		}
		set := asObeyVoice(t)
		if got := candidateNames(t, set); !slices.Equal(got, []string{"keyword"}) || len(set.LeftoversOnly) != 0 {
			t.Fatalf("candidates = %q, leftovers only = %q", got, set.LeftoversOnly)
		}
	})
	t.Run("noted for another folder", func(t *testing.T) {
		runAs(t, root, Product{Name: "Nora", Slug: "nora"})
		if err := os.Remove(filepath.Join(root, "nora", modelClaimsFile)); err != nil {
			t.Fatal(err)
		}
		if err := NoteModelsFolder(elsewhere); err != nil {
			t.Fatal(err)
		}
		set := asObeyVoice(t)
		if got := candidateNames(t, set); !slices.Equal(got, []string{"keyword"}) || len(set.LeftoversOnly) != 0 {
			t.Fatalf("candidates = %q, leftovers only = %q", got, set.LeftoversOnly)
		}
	})
}
