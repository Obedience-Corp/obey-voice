package config

import (
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
)

// Drama3EngineVersion is the audio-cpp-native release this build installs.
const Drama3EngineVersion = "0.1.0"

const drama3EngineBase = "https://github.com/Obedience-Corp/audio-cpp-native/releases/download/v" + Drama3EngineVersion + "/"

// Drama3License is what someone has to know before they install the model.
const Drama3License = `Drama 3 is made by Fish Audio, under the Fish Audio Community License 1.0:
  - commercial use is free under $500,000 total yearly revenue
  - show "Built with Fish Audio" in what you make with it
  - never copy someone's voice without their consent
  https://huggingface.co/Jmica/Drama-3-GGUF/blob/main/LICENSE`

// Drama3DownloadSize is the size of the model for prompts and help.
const Drama3DownloadSize = "24.6 GB"

const (
	drama3EngineAsset = "Drama 3 engine"
	drama3ModelAsset  = "Drama 3 model"
	drama3EngineID    = "tts.drama-3.engine."
)

type pinnedFile struct {
	url    string
	size   int64
	sha256 string
}

// drama3Install is what InstallDrama3 needs from the outside; tests replace it.
type drama3Install struct {
	engines  map[string]pinnedFile // by package platform
	model    pinnedFile
	platform func(ctx context.Context, backend string) ([]string, error)
	probe    func(ctx context.Context, binary string) (audiocpp.Device, error)
	free     func(path string) (int64, error)
}

func drama3Engine(platform string, size int64, sha256Hex string) pinnedFile {
	return pinnedFile{url: drama3EngineBase + "audio-cpp-native-" + platform + ".tar.gz", size: size, sha256: sha256Hex}
}

var drama3Release = drama3Install{
	engines: map[string]pinnedFile{
		"darwin-arm64":       drama3Engine("darwin-arm64", 10453333, "dd94e0df5ae0661b1b7fab2766c7480a1c7536470f3c330fe8d8a3d0bacbccdb"),
		"linux-amd64-cpu":    drama3Engine("linux-amd64-cpu", 19304673, "0a06e8ec94cb97e3153cfc455ed4e960bea42e4bfa65fe430ce51c1e46fd2813"),
		"linux-amd64-cuda":   drama3Engine("linux-amd64-cuda", 780327952, "c13c6f03f2f4a7e4a5288514587531fd7c211e3364133fa2e07371137a0e30e9"),
		"linux-amd64-vulkan": drama3Engine("linux-amd64-vulkan", 33067136, "e8a50565f6d49a2af083a95ecc66f76136ba864efc4b0c2959a797305fa69b2f"),
	},
	model: pinnedFile{
		url:    "https://huggingface.co/Jmica/Drama-3-GGUF/resolve/060acc8e5d9e5d16baf647c775dfe1a1438f5f35/" + audiocpp.Drama3File,
		size:   audiocpp.Drama3Bytes,
		sha256: "4ffc1028e0133497a551c5661a6b709639c4ac0da38b8d421ee51f52ab4b0574",
	},
	platform: drama3Platforms,
	probe:    audiocpp.DetectDevice,
	free:     freeSpace,
}

// InstallDrama3 installs the engine package for this machine and the model, and
// returns what the engine will run on. backend picks a Linux package (cuda,
// vulkan or cpu) instead of the best one that works. An interrupted install
// continues where it stopped.
func InstallDrama3(ctx context.Context, cfg *Config, backend string, onProgress func(AssetProgress)) (audiocpp.Device, error) {
	dir := ModelsDirFrom(cfg)
	if err := NoteModelsFolder(dir); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not note the models folder in %s: %v\n", ConfigDir(), err)
	}
	return drama3Release.run(ctx, dir, backend, throttleDownloadTicks(onProgress))
}

func (d drama3Install) run(ctx context.Context, modelsDir, backend string, onProgress func(AssetProgress)) (audiocpp.Device, error) {
	none := audiocpp.Device{}
	platforms, err := d.platform(ctx, backend)
	if err != nil {
		return none, err
	}
	modelPath := filepath.Join(modelsDir, audiocpp.Drama3Subdir, audiocpp.Drama3File)
	if err := os.MkdirAll(filepath.Dir(modelPath), 0o755); err != nil {
		return none, fmt.Errorf("install Drama 3: %w", err)
	}
	unlock, err := acquireLockGuard(filepath.Join(filepath.Dir(modelPath), ".install.lock"))
	if errors.Is(err, errLockGuardBusy) {
		return none, errors.New("drama-3 is already being installed by another Obey Voice")
	}
	if err != nil {
		return none, fmt.Errorf("install Drama 3: %w", err)
	}
	defer unlock()

	if err := d.checkSpace(modelsDir, modelPath); err != nil {
		return none, err
	}
	emit := func(asset, phase string, bytes, total int64) {
		if onProgress != nil {
			onProgress(newAssetProgress(asset, phase, bytes, total))
		}
	}
	// The engine first: a machine it cannot run on should not spend hours on
	// the model.
	device, err := d.installEngine(ctx, filepath.Join(modelsDir, audiocpp.EngineSubdir), platforms, backend != "", emit)
	if err != nil {
		return none, err
	}
	return device, d.installModel(ctx, modelPath, emit)
}

func (d drama3Install) checkSpace(modelsDir, modelPath string) error {
	const engineRoom = 3_000_000_000 // the CUDA package and its archive
	need := d.model.size + engineRoom
	for _, path := range []string{modelPath, modelPath + ".part"} {
		if info, err := os.Stat(path); err == nil {
			need -= min(info.Size(), d.model.size)
			break
		}
	}
	free, err := d.free(modelsDir)
	if err != nil {
		return nil // an unusual filesystem: let the download find out
	}
	if free < need {
		return fmt.Errorf("drama-3 needs %.1f GB of free disk space in %s and %.1f GB is free", float64(need)/1e9, modelsDir, float64(free)/1e9)
	}
	return nil
}

var drama3EngineFiles = []string{"bin/audiocpp_server", "bin/audiocpp_cli", "install.json"}

func (d drama3Install) installEngine(ctx context.Context, root string, platforms []string, chosen bool, emit func(asset, phase string, bytes, total int64)) (audiocpp.Device, error) {
	binary := filepath.Join(root, "bin", "audiocpp_server")
	markers, _ := filepath.Glob(archiveInstallMarkerPath(root, drama3EngineID+"any")[:len(archiveInstallMarkerPath(root, drama3EngineID))-len(".json")] + "*.json")
	current := len(markers) == 0 && !chosen // someone's own engine: keep it if it works
	for _, platform := range platforms {
		file := d.engines[platform]
		current = current || archiveSource{ID: drama3EngineID + platform, URL: file.url, SHA256: file.sha256}.installedIn(root, drama3EngineFiles)
	}
	if current && executableFile(binary) {
		if device, err := d.probe(ctx, binary); err == nil {
			emit(drama3EngineAsset, assetPhaseSkipped, 0, 0)
			return device, nil
		}
	}

	emit(drama3EngineAsset, assetPhaseStart, 0, 0)
	var failures []error
	for _, platform := range platforms {
		device, err := d.fetchEngine(ctx, root, binary, platform, emit)
		if err == nil {
			emit(drama3EngineAsset, assetPhaseDone, 0, 0)
			return device, nil
		}
		if ctx.Err() != nil {
			return audiocpp.Device{}, ctx.Err()
		}
		failures = append(failures, err)
	}
	return audiocpp.Device{}, errors.Join(failures...)
}

// fetchEngine installs one package and asks it for a device it can use.
func (d drama3Install) fetchEngine(ctx context.Context, root, binary, platform string, emit func(asset, phase string, bytes, total int64)) (audiocpp.Device, error) {
	none := audiocpp.Device{}
	file := d.engines[platform]
	archive := filepath.Join(root, ".download", filepath.Base(file.url))
	if err := downloadResumable(ctx, archive, file.url, drama3EngineAsset, file.size, file.sha256, func(bytes, total int64) {
		emit(drama3EngineAsset, assetPhaseDownload, bytes, total)
	}); err != nil {
		return none, err
	}
	defer func() { _ = os.RemoveAll(filepath.Dir(archive)) }()

	emit(drama3EngineAsset, assetPhaseExtract, file.size, file.size)
	f, err := os.Open(archive)
	if err != nil {
		return none, fmt.Errorf("install %s: %w", drama3EngineAsset, err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return none, fmt.Errorf("install %s: %w", drama3EngineAsset, err)
	}
	names, err := extractTarStream(gz, root, drama3EngineAsset, drama3EngineFiles)
	if err != nil {
		return none, err
	}
	for other := range d.engines {
		if err := os.Remove(archiveInstallMarkerPath(root, drama3EngineID+other)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return none, fmt.Errorf("install %s: %w", drama3EngineAsset, err)
		}
	}
	if err := writeArchiveInstallMarkerFiles(root, drama3EngineID+platform, file.url, file.sha256, drama3EngineFiles, names); err != nil {
		return none, fmt.Errorf("install %s: %w", drama3EngineAsset, err)
	}
	return d.probe(ctx, binary)
}

func (d drama3Install) installModel(ctx context.Context, path string, emit func(asset, phase string, bytes, total int64)) error {
	if info, err := os.Stat(path); err == nil && info.Size() == d.model.size {
		emit(drama3ModelAsset, assetPhaseVerify, d.model.size, d.model.size)
		if fileVerified(path, d.model.size, d.model.sha256) {
			emit(drama3ModelAsset, assetPhaseSkipped, 0, 0)
			return nil
		}
	}
	emit(drama3ModelAsset, assetPhaseStart, 0, 0)
	if info, err := os.Stat(path + ".part"); err == nil && info.Size() > 0 {
		emit(drama3ModelAsset, assetPhaseVerify, info.Size(), d.model.size) // reading back a large part takes a while
	}
	if err := downloadResumable(ctx, path, d.model.url, drama3ModelAsset, d.model.size, d.model.sha256, func(bytes, total int64) {
		emit(drama3ModelAsset, assetPhaseDownload, bytes, total)
	}); err != nil {
		return err
	}
	emit(drama3ModelAsset, assetPhaseDone, d.model.size, d.model.size)
	return nil
}

// Drama3Backends are the Linux packages someone can ask for.
var Drama3Backends = []string{"cuda", "vulkan", "cpu"}

// drama3Platforms lists the packages worth trying here, best first.
func drama3Platforms(ctx context.Context, backend string) ([]string, error) {
	nvidia := runtime.GOOS == "linux" && exec.CommandContext(ctx, "nvidia-smi", "-L").Run() == nil
	cards, _ := filepath.Glob("/dev/dri/renderD*")
	return drama3PlatformsFor(runtime.GOOS, runtime.GOARCH, backend, nvidia, len(cards) > 0)
}

func drama3PlatformsFor(goos, goarch, backend string, nvidia, otherGPU bool) ([]string, error) {
	backend = strings.ToLower(strings.TrimSpace(backend))
	switch here := goos + "-" + goarch; here {
	case "darwin-arm64":
		if backend != "" && backend != "metal" {
			return nil, fmt.Errorf("engine %q is for Linux; Macs use Metal", backend)
		}
		return []string{here}, nil
	case "linux-amd64":
		if backend != "" {
			if !slices.Contains(Drama3Backends, backend) {
				return nil, fmt.Errorf("unknown Drama 3 engine %q: use %s", backend, strings.Join(Drama3Backends, ", "))
			}
			return []string{here + "-" + backend}, nil
		}
		var platforms []string
		if nvidia {
			platforms = append(platforms, here+"-cuda")
		}
		if otherGPU || nvidia {
			platforms = append(platforms, here+"-vulkan")
		}
		return append(platforms, here+"-cpu"), nil
	default:
		return nil, fmt.Errorf("drama-3 needs an Apple Silicon Mac or 64-bit Intel/AMD Linux; this is %s", cmp.Or(here, "unknown"))
	}
}

// SizeText shows how much has arrived, in MB for files under a gigabyte.
func (p AssetProgress) SizeText() string {
	unit, name := 1e9, "GB"
	if p.Total < 1e9 {
		unit, name = 1e6, "MB"
	}
	return fmt.Sprintf("%.1f of %.1f %s", float64(p.Bytes)/unit, float64(p.Total)/unit, name)
}
