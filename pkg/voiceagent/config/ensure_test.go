package config

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fileAssetManifest builds a one-file manifest pointing at url.
func fileAssetManifest(url string) AssetManifest {
	return AssetManifest{
		Schema: AssetSchema,
		Assets: []Asset{{
			ID: "stt.whispercpp.base.en", Provider: "whispercpp", Mode: "cli", Kind: AssetKindSTT,
			Name:  "whispercpp-base.en",
			Files: []AssetFile{{Path: "whispercpp/ggml-base.en.bin", URL: url}},
		}},
	}
}

func pinnedFileAssetManifest(url, sha string, size int64) AssetManifest {
	m := fileAssetManifest(url)
	m.Assets[0].Files[0].SHA256 = sha
	m.Assets[0].Files[0].Size = size
	return m
}

func TestEnsureManifestDownloadsMissingFile(t *testing.T) {
	const body = "fake-model-bytes"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	dir := t.TempDir()
	var progressed bool
	err := ensureManifest(t.Context(), fileAssetManifest(srv.URL), dir, func(name string, pct float64) {
		progressed = true
	})
	if err != nil {
		t.Fatalf("ensureManifest() error = %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "whispercpp", "ggml-base.en.bin"))
	if err != nil {
		t.Fatalf("downloaded file missing: %v", err)
	}
	if string(got) != body {
		t.Errorf("downloaded content = %q, want %q", got, body)
	}
	if !progressed {
		t.Error("progress callback was never invoked")
	}
}

func TestEnsureManifestSkipsPresentFile(t *testing.T) {
	// The server always fails; if ensureManifest tried to download it would
	// error. A pre-existing file must be detected and skipped.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "whispercpp", "ggml-base.en.bin")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("already-here"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ensureManifest(t.Context(), fileAssetManifest(srv.URL), dir, nil); err != nil {
		t.Fatalf("ensureManifest() error = %v, want nil (present file skipped)", err)
	}
}

func TestEnsureManifestRedownloadsCorruptPinnedFile(t *testing.T) {
	const good = "verified-model"
	sum := sha256.Sum256([]byte(good))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(good))
	}))
	defer srv.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "whispercpp", "ggml-base.en.bin")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("corrupt-model!"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := pinnedFileAssetManifest(srv.URL, fmt.Sprintf("%x", sum), int64(len(good)))
	if err := ensureManifest(t.Context(), m, dir, nil); err != nil {
		t.Fatalf("ensureManifest() error = %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != good {
		t.Fatalf("file content = %q, want redownloaded verified content", got)
	}
}

func TestEnsureManifestSkipsExtractedArchive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	dir := t.TempDir()
	// Pre-create the archive's check file so it is considered extracted.
	if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := AssetManifest{
		Schema: AssetSchema,
		Assets: []Asset{{
			ID: "tts.kokoro", Provider: "kokoro", Kind: AssetKindTTS, Name: "kokoro-tts",
			Archive:    &AssetArchive{URL: srv.URL},
			CheckFiles: []string{"model.onnx"},
		}},
	}
	if err := ensureManifest(t.Context(), m, dir, nil); err != nil {
		t.Fatalf("ensureManifest() error = %v, want nil (extracted archive skipped)", err)
	}
}

func TestEnsureManifestAdoptsPinnedArchiveWithoutMarker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := AssetManifest{
		Schema: AssetSchema,
		Assets: []Asset{{
			ID: "tts.kokoro", Provider: "kokoro", Kind: AssetKindTTS, Name: "kokoro-tts",
			Archive:    &AssetArchive{URL: srv.URL, SHA256: strings.Repeat("a", 64)},
			CheckFiles: []string{"model.onnx"},
		}},
	}
	if err := ensureManifest(t.Context(), m, dir, nil); err != nil {
		t.Fatalf("ensureManifest() error = %v, want nil (markerless extracted archive adopted)", err)
	}
	if !archiveInstallMarkerValid(dir, "tts.kokoro", srv.URL, strings.Repeat("a", 64), []string{"model.onnx"}) {
		t.Fatal("ensureManifest() did not write a valid install marker for the extracted archive")
	}
}

func TestEnsureManifestDoesNotAdoptPinnedArchiveWithInvalidMarker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archiveInstallMarkerPath(dir, "tts.kokoro"), []byte(`{"id":"tts.kokoro","url":"wrong"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	m := AssetManifest{
		Schema: AssetSchema,
		Assets: []Asset{{
			ID: "tts.kokoro", Provider: "kokoro", Kind: AssetKindTTS, Name: "kokoro-tts",
			Archive:    &AssetArchive{URL: srv.URL, SHA256: strings.Repeat("a", 64)},
			CheckFiles: []string{"model.onnx"},
		}},
	}
	if err := ensureManifest(t.Context(), m, dir, nil); err == nil {
		t.Fatal("ensureManifest() error = nil, want pinned archive with invalid marker to redownload")
	}
}

func TestEnsureManifestFileDownloadErrorNamesAsset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	err := ensureManifest(t.Context(), fileAssetManifest(srv.URL), t.TempDir(), nil)
	if err == nil || !strings.Contains(err.Error(), "ggml-base.en.bin") {
		t.Fatalf("error = %v, want it to name the failing asset file", err)
	}
}

func TestEnsureManifestArchiveChecksumMismatchLeavesMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not-the-expected-archive"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	m := AssetManifest{
		Schema: AssetSchema,
		Assets: []Asset{{
			ID: "tts.kokoro", Provider: "kokoro", Kind: AssetKindTTS, Name: "kokoro-tts",
			Archive:    &AssetArchive{URL: srv.URL, SHA256: "deadbeef"},
			CheckFiles: []string{"model.onnx"},
		}},
	}

	err := ensureManifest(t.Context(), m, dir, nil)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("error = %v, want archive checksum mismatch", err)
	}
	if m.Status(dir)[0].Installed {
		t.Fatal("a failed checksum must leave the archive asset missing")
	}
}

// Upstream republishes an archive with the same files in a new tarball. An
// install made from the earlier tarball must not be downloaded again, and
// must still be refused if its files changed or its digest was never vetted.
func TestEnsureManifestKeepsAnInstallFromAPriorDigestOfTheSameContents(t *testing.T) {
	downloads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads++
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	current, prior, unknown := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	manifest := func(priors ...string) AssetManifest {
		return AssetManifest{Schema: AssetSchema, Assets: []Asset{{
			ID: "tts.kokoro", Provider: "kokoro", Kind: AssetKindTTS, Name: "kokoro-tts",
			Archive:    &AssetArchive{URL: srv.URL, SHA256: current, PriorSHA256: priors},
			CheckFiles: []string{"model.onnx"},
		}}}
	}
	installedFrom := func(t *testing.T, digest string) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("weights"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := writeArchiveInstallMarker(dir, "tts.kokoro", srv.URL, digest, []string{"model.onnx"}); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	dir := installedFrom(t, prior)
	if status := manifest(prior).Status(dir); !status[0].Installed {
		t.Fatalf("an install from a vetted prior digest reads as missing: %v", status[0].Missing)
	}
	if err := ensureManifest(t.Context(), manifest(prior), dir, nil); err != nil || downloads != 0 {
		t.Fatalf("ensureManifest = %v after %d downloads, want the existing install kept", err, downloads)
	}

	// The same install is not trusted by a manifest that never vetted that digest.
	if status := manifest().Status(dir); status[0].Installed {
		t.Fatal("an install from an unlisted digest reads as installed")
	}
	if err := ensureManifest(t.Context(), manifest(unknown), dir, nil); err == nil || downloads == 0 {
		t.Fatalf("ensureManifest = %v after %d downloads, want a download attempt for an unvetted digest", err, downloads)
	}

	// A vetted digest does not excuse files that changed since the install.
	dir = installedFrom(t, prior)
	if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status := manifest(prior).Status(dir); status[0].Installed {
		t.Fatal("changed files under a prior-digest marker read as installed")
	}
	// An empty entry in the list must never match a marker with no digest.
	dir = installedFrom(t, "")
	if archiveInstallMarkerValid(dir, "tts.kokoro", srv.URL, current, []string{"model.onnx"}, "") {
		t.Fatal("an empty prior digest matched a marker that records none")
	}
}

func TestKokoroArchivePinKeepsThePreviousPublication(t *testing.T) {
	archive := KokoroTTSAsset().Archive
	if archive.SHA256 != kokoroArchiveSHA256 || len(archive.SHA256) != 64 {
		t.Fatalf("pin = %q", archive.SHA256)
	}
	if len(archive.PriorSHA256) != 1 || archive.PriorSHA256[0] != kokoroArchivePriorSHA256 || archive.PriorSHA256[0] == archive.SHA256 {
		t.Fatalf("prior digests = %q", archive.PriorSHA256)
	}
}

// tinyArchive is a .tar.gz holding one file, and its SHA-256.
func tinyArchive(t *testing.T, name, body string) ([]byte, string) {
	t.Helper()
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	archive := tar.NewWriter(gz)
	if err := archive.WriteHeader(&tar.Header{Name: "pack/" + name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes(), fmt.Sprintf("%x", sha256.Sum256(compressed.Bytes()))
}

// An archive we host has the place it was copied from as a fallback. The
// fallback is used only when ours fails, and is held to the same checksum.
func TestEnsureManifestFallsBackToAnotherSourceOfTheSameBytes(t *testing.T) {
	good, sum := tinyArchive(t, "model.onnx", "weights")
	stale, _ := tinyArchive(t, "model.onnx", "republished")
	serve := func(body []byte, hits *int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			*hits++
			if body == nil {
				http.Error(w, "gone", http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
		}))
	}
	manifest := func(primary, fallback string) AssetManifest {
		return AssetManifest{Schema: AssetSchema, Assets: []Asset{{
			ID: "tts.kokoro", Provider: "kokoro", Kind: AssetKindTTS, Name: "kokoro-tts",
			Archive:    &AssetArchive{URL: primary + "/a.tar.gz", SHA256: sum, FallbackURLs: []string{fallback + "/a.tar.gz"}},
			CheckFiles: []string{"model.onnx"},
		}}}
	}

	t.Run("ours works: the fallback is never asked", func(t *testing.T) {
		var oursHits, upstreamHits int
		ours, upstream := serve(good, &oursHits), serve(good, &upstreamHits)
		defer ours.Close()
		defer upstream.Close()
		dir := t.TempDir()
		m := manifest(ours.URL, upstream.URL)
		if err := ensureManifest(t.Context(), m, dir, nil); err != nil {
			t.Fatal(err)
		}
		if oursHits != 1 || upstreamHits != 0 || !m.Status(dir)[0].Installed {
			t.Fatalf("ours=%d upstream=%d installed=%v", oursHits, upstreamHits, m.Status(dir)[0].Installed)
		}
	})

	t.Run("ours is down: the fallback installs, and the install is recognised", func(t *testing.T) {
		var oursHits, upstreamHits int
		ours, upstream := serve(nil, &oursHits), serve(good, &upstreamHits)
		defer ours.Close()
		defer upstream.Close()
		dir := t.TempDir()
		m := manifest(ours.URL, upstream.URL)
		if err := ensureManifest(t.Context(), m, dir, nil); err != nil {
			t.Fatal(err)
		}
		if oursHits == 0 || upstreamHits != 1 || !m.Status(dir)[0].Installed {
			t.Fatalf("ours=%d upstream=%d installed=%v", oursHits, upstreamHits, m.Status(dir)[0].Installed)
		}
		// Nothing is downloaded again on the next run.
		if err := ensureManifest(t.Context(), m, dir, nil); err != nil || upstreamHits != 1 {
			t.Fatalf("second run: err=%v upstream=%d", err, upstreamHits)
		}
	})

	t.Run("the fallback serves other bytes: refused, and both failures are reported", func(t *testing.T) {
		var oursHits, upstreamHits int
		ours, upstream := serve(nil, &oursHits), serve(stale, &upstreamHits)
		defer ours.Close()
		defer upstream.Close()
		dir := t.TempDir()
		m := manifest(ours.URL, upstream.URL)
		err := ensureManifest(t.Context(), m, dir, nil)
		if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("err = %v, want the 404 from ours and the mismatch from the fallback", err)
		}
		if m.Status(dir)[0].Installed {
			t.Fatal("bytes that failed the checksum were installed")
		}
	})
}

// Moving an archive to our own hosting must not make machines that installed
// it from upstream download it again; an install from anywhere else is not
// taken on trust.
func TestInstallFromAFormerURLStaysInstalled(t *testing.T) {
	const ours, upstream, elsewhere = "https://example.test/ours.tar.bz2", "https://example.test/upstream.tar.bz2", "https://example.test/elsewhere.tar.bz2"
	current, prior := strings.Repeat("a", 64), strings.Repeat("b", 64)
	source := archiveSource{ID: "tts.kokoro", URL: ours, FallbackURLs: []string{upstream}, SHA256: current, PriorSHA256: []string{prior}}
	installedFrom := func(url, digest string) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("weights"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := writeArchiveInstallMarker(dir, "tts.kokoro", url, digest, []string{"model.onnx"}); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	check := []string{"model.onnx"}
	for _, tc := range []struct {
		why         string
		url, digest string
		want        bool
	}{
		{"from ours", ours, current, true},
		{"from upstream, current bytes", upstream, current, true},
		{"from upstream, the earlier repack", upstream, prior, true},
		{"from somewhere unlisted", elsewhere, current, false},
		{"from upstream, an unvetted digest", upstream, strings.Repeat("c", 64), false},
	} {
		if got := source.installedIn(installedFrom(tc.url, tc.digest), check); got != tc.want {
			t.Errorf("%s: installed = %v, want %v", tc.why, got, tc.want)
		}
	}
	empty := archiveSource{ID: "tts.kokoro", URL: ours, FallbackURLs: []string{""}, SHA256: current}
	if empty.installedIn(installedFrom("", current), check) {
		t.Error("an empty fallback URL matched a marker that records none")
	}
}

func TestKokoroIsDownloadedFromOurOwnRelease(t *testing.T) {
	archive := KokoroTTSAsset().Archive
	if !strings.HasPrefix(archive.URL, "https://github.com/Obedience-Corp/obey-voice/releases/download/models-") {
		t.Fatalf("Kokoro is downloaded from %s; a URL upstream can overwrite goes stale", archive.URL)
	}
	if len(archive.FallbackURLs) != 1 || archive.FallbackURLs[0] != kokoroArchiveUpstreamURL || archive.FallbackURLs[0] == archive.URL {
		t.Fatalf("fallbacks = %q", archive.FallbackURLs)
	}
}
