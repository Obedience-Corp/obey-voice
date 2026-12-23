package config

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
)

func hexSum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func fastRetries(t *testing.T) {
	old := resumeWait
	resumeWait = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { resumeWait = old })
}

// flaky serves body and drops each connection after a few bytes.
type flaky struct {
	body     []byte
	cut      int // bytes per connection, 0 for all
	noRange  bool
	stall    bool // hold the first connection open at cut instead of dropping it
	mu       sync.Mutex
	requests []string
}

func (f *flaky) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	first := len(f.requests) == 0
	f.requests = append(f.requests, r.Header.Get("Range"))
	f.mu.Unlock()
	if f.noRange {
		r.Header.Del("Range")
	}
	switch {
	case f.stall && first:
		w = &cutWriter{ResponseWriter: w, left: f.cut, until: r.Context().Done()}
	case f.cut > 0 && !f.stall:
		w = &cutWriter{ResponseWriter: w, left: f.cut}
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(f.body))
}

type cutWriter struct {
	http.ResponseWriter
	left  int
	until <-chan struct{}
}

func (c *cutWriter) Write(p []byte) (int, error) {
	n := min(len(p), c.left)
	_, _ = c.ResponseWriter.Write(p[:n])
	if c.left -= n; c.left == 0 {
		_ = http.NewResponseController(c.ResponseWriter).Flush()
		if c.until != nil {
			<-c.until
		}
		panic(http.ErrAbortHandler)
	}
	return n, nil
}

func TestADroppedDownloadContinues(t *testing.T) {
	fastRetries(t)
	body := bytes.Repeat([]byte("0123456789"), 1000)
	server := &flaky{body: body, cut: 3000}
	srv := httptest.NewServer(server)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "sub", "model")
	var last int64
	err := downloadResumable(t.Context(), path, srv.URL, "model", 10000, hexSum(body), func(have, total int64) {
		if have < last || total != 10000 {
			t.Errorf("progress went from %d to %d of %d", last, have, total)
		}
		last = have
	})
	if got, _ := os.ReadFile(path); err != nil || !bytes.Equal(got, body) || last != 10000 {
		t.Fatalf("got %d bytes, last progress %d, err %v", len(got), last, err)
	}
	if want := []string{"", "bytes=3000-", "bytes=6000-", "bytes=9000-"}; !slices.Equal(server.requests, want) {
		t.Errorf("requests = %q, want %q", server.requests, want)
	}
}

func TestACancelledDownloadContinuesNextTime(t *testing.T) {
	body := bytes.Repeat([]byte("abcde"), 100_000)
	// It must not all arrive before the cancel is noticed.
	server := &flaky{body: body, cut: 200_000, stall: true}
	srv := httptest.NewServer(server)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "model")
	ctx, cancel := context.WithCancel(t.Context())
	err := downloadResumable(ctx, path, srv.URL, "model", int64(len(body)), hexSum(body), func(have, _ int64) {
		if have > 100_000 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("an unfinished file has the final name")
	}
	if err := downloadResumable(t.Context(), path, srv.URL, "model", int64(len(body)), hexSum(body), nil); err != nil {
		t.Fatal(err)
	}
	if server.requests[1] == "" {
		t.Error("the second try started over")
	}
}

func TestAServerThatCannotResumeStartsOver(t *testing.T) {
	body := bytes.Repeat([]byte("xyz"), 1000)
	srv := httptest.NewServer(&flaky{body: body, noRange: true})
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "model")
	if err := os.WriteFile(path+".part", body[:1000], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := downloadResumable(t.Context(), path, srv.URL, "model", 3000, hexSum(body), nil); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadFailuresSayWhatToDo(t *testing.T) {
	fastRetries(t)
	body := []byte("the right bytes")
	t.Run("corrupt part", func(t *testing.T) {
		srv := httptest.NewServer(&flaky{body: body})
		defer srv.Close()
		path := filepath.Join(t.TempDir(), "model")
		_ = os.WriteFile(path+".part", []byte("wrong"), 0o600)
		err := downloadResumable(t.Context(), path, srv.URL, "model", int64(len(body)), hexSum(body), nil)
		if err == nil || !strings.Contains(err.Error(), "checksum") {
			t.Fatalf("err = %v", err)
		}
		if err := downloadResumable(t.Context(), path, srv.URL, "model", int64(len(body)), hexSum(body), nil); err != nil {
			t.Fatalf("running it again did not recover: %v", err)
		}
	})
	for code, tries := range map[int]int{http.StatusNotFound: 1, http.StatusBadGateway: resumeAttempts} {
		seen := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { seen++; w.WriteHeader(code) }))
		err := downloadResumable(t.Context(), filepath.Join(t.TempDir(), "model"), srv.URL, "model", 5, "", nil)
		srv.Close()
		if err == nil || seen != tries {
			t.Errorf("HTTP %d: %d tries, want %d; err %v", code, seen, tries, err)
		}
	}
}

func enginePackage(t *testing.T, backend string) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{"bin/audiocpp_server": backend, "bin/audiocpp_cli": "cli", "install.json": "{}"} {
		if err := tw.WriteHeader(&tar.Header{Name: "pkg-" + backend + "/" + name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return out.Bytes()
}

// testInstall serves two engines and a model. broken names engines that find
// no device.
func testInstall(t *testing.T, broken ...string) (drama3Install, *[]string) {
	t.Helper()
	fetched := &[]string{}
	files := map[string][]byte{"/a.tar.gz": enginePackage(t, "a"), "/b.tar.gz": enginePackage(t, "b"), "/model": []byte("GGUF model")}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*fetched = append(*fetched, r.URL.Path)
		_, _ = w.Write(files[r.URL.Path])
	}))
	t.Cleanup(srv.Close)
	pin := func(path string) pinnedFile {
		return pinnedFile{url: srv.URL + path, size: int64(len(files[path])), sha256: hexSum(files[path])}
	}
	return drama3Install{
		engines: map[string]pinnedFile{"a": pin("/a.tar.gz"), "b": pin("/b.tar.gz")},
		model:   pin("/model"),
		platform: func(_ context.Context, backend string) ([]string, error) {
			if backend != "" {
				return []string{backend}, nil
			}
			return []string{"a", "b"}, nil
		},
		probe: func(_ context.Context, binary string) (audiocpp.Device, error) {
			raw, err := os.ReadFile(binary)
			if err != nil || slices.Contains(broken, string(raw)) {
				return audiocpp.Device{}, errors.Join(errors.New("no device for "+string(raw)), err)
			}
			return audiocpp.Device{Backend: string(raw)}, nil
		},
		free: func(string) (int64, error) { return 1e12, nil },
	}, fetched
}

func TestInstallDrama3(t *testing.T) {
	d, fetched := testInstall(t)
	dir := t.TempDir()
	install := func(backend, want string) {
		t.Helper()
		*fetched = nil
		device, err := d.run(t.Context(), dir, backend, nil)
		if err != nil || device.Backend != want {
			t.Fatalf("installed %q, %v; want %q", device.Backend, err, want)
		}
	}
	install("", "a")
	if Drama3Missing(dir) != "" || !slices.Equal(*fetched, []string{"/a.tar.gz", "/model"}) {
		t.Fatalf("missing %q after fetching %v", Drama3Missing(dir), *fetched)
	}
	if info, err := os.Stat(filepath.Join(dir, "audio-cpp", "bin", "audiocpp_server")); err != nil || info.Mode()&0o111 == 0 {
		t.Fatalf("the engine is not executable: %v", err)
	}
	install("", "a")
	if len(*fetched) != 0 {
		t.Errorf("a finished install fetched %v", *fetched)
	}
	install("b", "b")
	install("", "b") // a choice that works is kept
	if len(*fetched) != 0 {
		t.Errorf("the chosen engine was replaced: %v", *fetched)
	}
	d.engines["b"] = pinnedFile{url: d.engines["a"].url, size: d.engines["a"].size, sha256: d.engines["a"].sha256}
	install("b", "a") // a new release replaces the old one
	if left, _ := filepath.Glob(filepath.Join(dir, "audio-cpp", ".*")); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

func TestAnEngineThatFindsNoDeviceFallsBack(t *testing.T) {
	d, _ := testInstall(t, "a")
	device, err := d.run(t.Context(), t.TempDir(), "", nil)
	if err != nil || device.Backend != "b" {
		t.Fatalf("got %q, %v", device.Backend, err)
	}
	d, fetched := testInstall(t, "a", "b")
	if _, err := d.run(t.Context(), t.TempDir(), "", nil); err == nil || slices.Contains(*fetched, "/model") {
		t.Fatalf("err %v; fetched %v, want no model for a machine that cannot run it", err, *fetched)
	}
	if _, err := d.run(t.Context(), t.TempDir(), "a", nil); err == nil {
		t.Fatal("an engine asked for by name was swapped for another")
	}
}

func TestSomeonesOwnEngineIsKept(t *testing.T) {
	d, fetched := testInstall(t)
	dir := t.TempDir()
	own := filepath.Join(dir, "audio-cpp", "bin", "audiocpp_server")
	_ = os.MkdirAll(filepath.Dir(own), 0o755)
	_ = os.WriteFile(own, []byte("mine"), 0o755)
	if device, err := d.run(t.Context(), dir, "", nil); err != nil || device.Backend != "mine" || !slices.Equal(*fetched, []string{"/model"}) {
		t.Fatalf("got %q, %v after fetching %v", device.Backend, err, *fetched)
	}
}

func TestInstallDrama3RefusesEarly(t *testing.T) {
	d, fetched := testInstall(t)
	d.free = func(string) (int64, error) { return 1000, nil }
	if _, err := d.run(t.Context(), t.TempDir(), "", nil); err == nil || !strings.Contains(err.Error(), "disk space") {
		t.Errorf("full disk: %v", err)
	}
	d, _ = testInstall(t)
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "drama-3"), 0o755)
	unlock, err := acquireLockGuard(filepath.Join(dir, "drama-3", ".install.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := d.run(t.Context(), dir, "", nil); err == nil || !strings.Contains(err.Error(), "already being installed") {
		t.Errorf("second installer: %v", err)
	}
	if len(*fetched) != 0 {
		t.Errorf("fetched %v anyway", *fetched)
	}
}

func TestDrama3Platforms(t *testing.T) {
	for _, tt := range []struct {
		goos, goarch, backend string
		nvidia, other         bool
		want                  string
	}{
		{"darwin", "arm64", "", false, false, "darwin-arm64"},
		{"linux", "amd64", "", true, true, "linux-amd64-cuda linux-amd64-vulkan linux-amd64-cpu"},
		{"linux", "amd64", "", false, true, "linux-amd64-vulkan linux-amd64-cpu"},
		{"linux", "amd64", "", false, false, "linux-amd64-cpu"},
		{"linux", "amd64", "Vulkan", true, true, "linux-amd64-vulkan"},
		{"linux", "amd64", "rocm", false, true, ""},
		{"linux", "arm64", "", false, false, ""},
		{"darwin", "amd64", "", false, false, ""},
		{"windows", "amd64", "", true, true, ""},
	} {
		got, err := drama3PlatformsFor(tt.goos, tt.goarch, tt.backend, tt.nvidia, tt.other)
		if strings.Join(got, " ") != tt.want || (err == nil) != (tt.want != "") {
			t.Errorf("%s/%s %q = %v, %v; want %q", tt.goos, tt.goarch, tt.backend, got, err, tt.want)
		}
	}
}

func TestAssetProgressSizeText(t *testing.T) {
	for want, p := range map[string]AssetProgress{
		"5.2 of 10.5 MB":  {Bytes: 5_200_000, Total: 10_453_333},
		"24.3 of 24.6 GB": {Bytes: 24_288_821_760, Total: 24_603_394_560},
	} {
		if got := p.SizeText(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
