package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/decider"
)

// AssetSchema identifies the asset manifest schema version. Manifests written
// before the obey-voice rename declare legacyAssetSchema and still load.
const (
	AssetSchema       = "obey-voice.assets.v1"
	legacyAssetSchema = "samantha.assets.v1"
)

// Canonical asset facts shared by the manifest builder and the legacy download
// adapters so URLs and check files have a single source of truth. VAD/Kokoro
// checksums come from GitHub release asset digests; the speaker release predates
// GitHub digests, so those sha256 values are pinned from the downloaded release
// bytes and guarded by manifest tests.
const (
	sileroVADURL    = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx"
	sileroVADSHA256 = "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"
	sileroVADSize   = 643854
	// Our own copy, in the models-1 release of this repository. Files there are
	// never replaced, so this pin cannot go stale the way the upstream one did
	// three times: upstream republishes its archive under the same name.
	kokoroArchiveURL = "https://github.com/Obedience-Corp/obey-voice/releases/download/models-1/kokoro-multi-lang-v1_0.tar.bz2"
	// Where the copy came from, tried when ours cannot be reached. It installs
	// only while upstream still serves the pinned bytes.
	kokoroArchiveUpstreamURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/kokoro-multi-lang-v1_0.tar.bz2"
	// Upstream GitHub asset 677610079, republished 2026-10-26; verified against
	// its release digest, and the bytes our copy holds.
	kokoroArchiveSHA256 = "60703707bc05ccd48d60e1eb723f38b07d6e474795a0b6a588d7220400e0f7a4"
	// GitHub asset 549865473, published 2026-09-08 and since replaced upstream.
	// Every file docs/audio/public-fixtures.json records from it (model.onnx,
	// voices.bin, tokens.txt, espeak-ng-data, the lexicons, dict and the zh
	// FSTs) is byte-identical in the current archive: upstream repacked the
	// tarball, not its contents. An install made from it stays valid.
	kokoroArchivePriorSHA256        = "c5f7e2d2caf082bc1d20fb70334a61d99d20b484500aad32e7cf84c128ea3298"
	speakerSegmentationURL          = "https://github.com/k2-fsa/sherpa-onnx/releases/download/speaker-segmentation-models/sherpa-onnx-pyannote-segmentation-3-0.tar.bz2"
	speakerSegmentationSHA256       = "24615ee884c897d9d2ba09bb4d30da6bb1b15e685065962db5b02e76e4996488"
	speakerEmbeddingURL             = "https://github.com/k2-fsa/sherpa-onnx/releases/download/speaker-recongition-models/nemo_en_titanet_small.onnx"
	speakerEmbeddingSHA256          = "ad4a1802485d8b34c722d2a9d04249662f2ece5d28a7a039063ca22f515a789e"
	speakerEmbeddingSize      int64 = 40257283
)

var kokoroCheckFiles = []string{"model.onnx", "voices.bin", "tokens.txt", "espeak-ng-data"}

func sherpaWhisperOfflineURL(model string) string {
	return fmt.Sprintf("https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-whisper-%s.tar.bz2", model)
}

// AssetKind classifies what a model asset provides.
type AssetKind string

const (
	AssetKindVAD      AssetKind = "vad"
	AssetKindSTT      AssetKind = "stt"
	AssetKindTTS      AssetKind = "tts"
	AssetKindSpeaker  AssetKind = "speaker"
	AssetKindDecision AssetKind = "decision"
	AssetKindSkills   AssetKind = "skills"
)

// AssetFile is one downloadable file belonging to an asset. Path is relative to
// the asset's target directory. SHA256 and Size are optional during migration.
type AssetFile struct {
	Path   string `json:"path"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"size,omitempty"`
}

// AssetArchive is a single archive downloaded and extracted into the asset's
// target directory. SHA256 is optional during migration.
type AssetArchive struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
	// PriorSHA256 lists digests this URL served before, whose extracted check
	// files were verified byte-identical to the current archive's. An install
	// made from one of them counts as installed. Without this, every upstream
	// repack of an unchanged model makes every existing install download it
	// again. List a digest only after comparing the contents; a prior archive
	// with different contents must not appear here.
	PriorSHA256 []string `json:"prior_sha256,omitempty"`
	// CompatibleSHA256 lists digests this URL served before, whose contents
	// differ from the current archive's but were measured to work as well. An
	// install made from one of them stays in use, so an update does not download
	// the model again. List a digest only after that measurement.
	CompatibleSHA256 []string `json:"compatible_sha256,omitempty"`
	// FallbackURLs are other places the same bytes can be downloaded from,
	// tried in order when URL fails. Each download is held to SHA256, so a
	// fallback that serves anything else is refused. An install made from a
	// fallback, or from a URL that has since moved here, counts as installed.
	FallbackURLs []string `json:"fallback_urls,omitempty"`
}

// source is the archive's identity for recognising an existing install.
func (a *AssetArchive) source(id string) archiveSource {
	return archiveSource{ID: id, URL: a.URL, FallbackURLs: a.FallbackURLs, SHA256: a.SHA256, PriorSHA256: a.earlier()}
}

// earlier lists every earlier digest whose installs still count.
func (a *AssetArchive) earlier() []string {
	return slices.Concat(a.PriorSHA256, a.CompatibleSHA256)
}

// Asset describes one model asset. It installs from either a set of individual
// files or a single archive — never both. CheckFiles are the paths, relative to
// the target directory, that must exist for the asset to count as installed.
type Asset struct {
	decisionRuntime bool
	decisionModel   string
	decisionDevice  string
	ID              string        `json:"id"`
	Provider        string        `json:"provider"`
	Mode            string        `json:"mode,omitempty"`
	Kind            AssetKind     `json:"kind"`
	Name            string        `json:"name,omitempty"`       // human-friendly label for progress/diagnostics
	TargetDir       string        `json:"target_dir,omitempty"` // relative to the models dir; empty = models dir root
	Files           []AssetFile   `json:"files,omitempty"`
	Archive         *AssetArchive `json:"archive,omitempty"`
	CheckFiles      []string      `json:"check_files,omitempty"` // relative to target dir; required for archives
	// License and Source carry an attribution obligation that downloading the
	// asset triggers. Set them together on any asset whose weights are not
	// covered by this project's own license; both surface in models status and
	// models ensure so the claim reaches the user, not just the source.
	License string `json:"license,omitempty"`
	Source  string `json:"source,omitempty"`
}

// AssetManifest is a versioned collection of model assets.
type AssetManifest struct {
	Schema string  `json:"schema"`
	Assets []Asset `json:"assets"`
}

// IsArchive reports whether the asset installs from an archive rather than
// individual files.
func (a Asset) IsArchive() bool { return a.Archive != nil }

// Validate checks the structural invariants of a single asset: it must identify
// itself, declare a known kind, and carry exactly one of files or archive (an
// archive additionally requires check files to verify extraction).
func (a Asset) Validate() error {
	if a.ID == "" {
		return fmt.Errorf("asset: missing id")
	}
	if a.Provider == "" {
		return fmt.Errorf("asset %q: missing provider", a.ID)
	}
	switch a.Kind {
	case AssetKindVAD, AssetKindSTT, AssetKindTTS, AssetKindSpeaker, AssetKindDecision, AssetKindSkills:
	default:
		return fmt.Errorf("asset %q: invalid kind %q", a.ID, a.Kind)
	}

	hasFiles := len(a.Files) > 0
	hasArchive := a.Archive != nil
	if hasFiles == hasArchive {
		return fmt.Errorf("asset %q: must have exactly one of files or archive", a.ID)
	}

	if hasArchive {
		if a.Archive.URL == "" {
			return fmt.Errorf("asset %q: archive missing url", a.ID)
		}
		if len(a.CheckFiles) == 0 {
			return fmt.Errorf("asset %q: archive requires check_files", a.ID)
		}
	}
	for i, f := range a.Files {
		if f.Path == "" {
			return fmt.Errorf("asset %q file %d: missing path", a.ID, i)
		}
		if f.URL == "" {
			return fmt.Errorf("asset %q file %q: missing url", a.ID, f.Path)
		}
	}
	return nil
}

// Validate checks the manifest schema and every asset, rejecting duplicate ids.
func (m AssetManifest) Validate() error {
	if m.Schema != AssetSchema && m.Schema != legacyAssetSchema {
		return fmt.Errorf("asset manifest: schema %q, want %q", m.Schema, AssetSchema)
	}
	seen := make(map[string]bool, len(m.Assets))
	for _, a := range m.Assets {
		if err := a.Validate(); err != nil {
			return err
		}
		if seen[a.ID] {
			return fmt.Errorf("asset manifest: duplicate asset id %q", a.ID)
		}
		seen[a.ID] = true
	}
	return nil
}

// ManifestFor builds the asset manifest describing exactly the assets required
// for req under cfg. It is pure metadata — no I/O or network — so status, doctor,
// and the installer can all resolve requirements from one source. STT
// provider/mode selection uses NormalizeSTTWithMode; an unsupported provider
// yields no STT asset (matching the historical download no-op), while an
// unsupported model or invalid stt_mode for a recognized provider returns an
// error naming it.
func ManifestFor(cfg *Config, req AssetRequest) (AssetManifest, error) {
	m := AssetManifest{Schema: AssetSchema}
	if req.NeedDecision && ManagedDecisions(cfg) {
		assets, err := decisionAssets(cfg)
		if err != nil {
			return m, err
		}
		m.Assets = append(m.Assets, assets...)
	}

	if req.NeedVAD {
		m.Assets = append(m.Assets, VADAsset())
	}

	if req.NeedSTT {
		if err := ValidateAcousticName(cfg); err != nil {
			return AssetManifest{}, err
		}
		if cfg.AcousticNameEnabled {
			m.Assets = append(m.Assets, AcousticNameAsset())
		}
		if _, ok := NormalizeSTT(cfg.STTProvider); ok {
			norm, err := NormalizeSTTWithMode(cfg.STTProvider, cfg.STTMode)
			if err != nil {
				return AssetManifest{}, err
			}
			asset, err := sttAsset(cfg, norm)
			if err != nil {
				return AssetManifest{}, err
			}
			if asset != nil {
				m.Assets = append(m.Assets, *asset)
			}
			// transcribe.cpp is the one provider whose executable we vendor:
			// upstream publishes dylibs, not the CLI. Only where a build exists.
			if norm.Provider == STTProviderTranscribeCPP {
				if cli, ok := TranscribeCPPCLIAsset(); ok {
					m.Assets = append(m.Assets, cli)
				}
			}
		}
	}

	if req.NeedTTS && cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.TTSProvider), "kokoro") {
		m.Assets = append(m.Assets, KokoroTTSAsset())
	}

	if req.NeedSkills && BuiltinSkillMatching(cfg) {
		m.Assets = append(m.Assets, SkillMatchingAsset())
	}

	// Speaker assets: meeting needs segmentation + embedding; live needs embedding only.
	if req.NeedSpeaker && cfg != nil && cfg.Speaker.Enabled {
		needMeeting := cfg.Speaker.Meeting.Enabled
		needLive := cfg.Speaker.Live.Enabled
		if needMeeting || needLive {
			if needMeeting && strings.TrimSpace(cfg.Speaker.Models.Segmentation) == "" {
				m.Assets = append(m.Assets, SpeakerSegmentationAsset())
			}
			if strings.TrimSpace(cfg.Speaker.Models.Embedding) == "" {
				m.Assets = append(m.Assets, SpeakerEmbeddingAsset())
			}
		}
		// The optional Sortformer review diarizer adds weights; it does not
		// remove the sherpa pair, which still runs live labels and enrollment.
		if needMeeting {
			diarizer, err := MeetingDiarizerFrom(cfg)
			if err != nil {
				return AssetManifest{}, err
			}
			if diarizer == DiarizerSortformer {
				m.Assets = append(m.Assets, SortformerManifestAsset())
			}
		}
	}

	return m, nil
}

// VADAsset is the Silero VAD download. Exported because the required-set
// computation protects the VAD model whether or not the current config enables
// it — a disabled toggle must not make the model "unused".
func VADAsset() Asset {
	return Asset{
		ID:       "vad.silero.v1",
		Provider: "sherpa",
		Kind:     AssetKindVAD,
		Name:     "silero_vad.onnx",
		Files:    []AssetFile{{Path: "silero_vad.onnx", URL: sileroVADURL, SHA256: sileroVADSHA256, Size: sileroVADSize}},
	}
}

// KokoroTTSAsset is the Kokoro multi-lang voice pack, extracted at the models
// dir root.
func KokoroTTSAsset() Asset {
	return Asset{
		ID:       "tts.kokoro.multi-lang-v1_0",
		Provider: "kokoro",
		Kind:     AssetKindTTS,
		Name:     "kokoro-tts",
		Archive: &AssetArchive{
			URL: kokoroArchiveURL, FallbackURLs: []string{kokoroArchiveUpstreamURL},
			SHA256: kokoroArchiveSHA256, PriorSHA256: []string{kokoroArchivePriorSHA256},
		},
		CheckFiles: kokoroCheckFiles,
	}
}

// SpeakerSegmentationAsset is the pyannote segmentation model meeting
// diarization needs.
func SpeakerSegmentationAsset() Asset {
	return Asset{
		ID:         "speaker.segmentation.pyannote-3.0",
		Provider:   "sherpa",
		Kind:       AssetKindSpeaker,
		Name:       "pyannote speaker segmentation",
		TargetDir:  "speaker/pyannote-segmentation-3.0",
		Archive:    &AssetArchive{URL: speakerSegmentationURL, SHA256: speakerSegmentationSHA256},
		CheckFiles: []string{"model.int8.onnx"},
	}
}

// SpeakerEmbeddingAsset is the TitaNet embedding model live and meeting
// speaker identification share.
func SpeakerEmbeddingAsset() Asset {
	return Asset{
		ID:       "speaker.embedding.nemo-titanet-small",
		Provider: "sherpa",
		Kind:     AssetKindSpeaker,
		Name:     "NeMo TitaNet speaker embedding",
		Files: []AssetFile{{
			Path: "speaker/nemo_en_titanet_small.onnx", URL: speakerEmbeddingURL,
			SHA256: speakerEmbeddingSHA256, Size: speakerEmbeddingSize,
		}},
	}
}

// sttAsset resolves the single STT asset for a normalized provider/mode, or nil
// when the recognized provider has no managed asset.
func sttAsset(cfg *Config, norm NormalizedSTT) (*Asset, error) {
	switch {
	case norm.Provider == STTProviderSherpa && norm.Mode == STTModeStreaming:
		s, err := SherpaStreamingModel(cfg.SherpaStreamingModel)
		if err != nil {
			return nil, err
		}
		return &Asset{
			ID:         "stt.sherpa.streaming." + s.DirName,
			Provider:   "sherpa",
			Mode:       "streaming",
			Kind:       AssetKindSTT,
			Name:       s.Name,
			TargetDir:  s.DirName,
			Archive:    &AssetArchive{URL: s.URL, SHA256: s.ArchiveSHA256},
			CheckFiles: s.RequiredFiles(cfg.WhisperQuantized),
		}, nil
	case norm.Provider == STTProviderSherpa && norm.Mode == STTModeOffline:
		model, err := SherpaOfflineWhisperModel(cfg.WhisperModel)
		if err != nil {
			return nil, err
		}
		return &Asset{
			ID:       "stt.sherpa.offline.whisper-" + model,
			Provider: "sherpa",
			Mode:     "offline",
			Kind:     AssetKindSTT,
			Name:     "whisper-" + model,
			Archive:  &AssetArchive{URL: sherpaWhisperOfflineURL(model), SHA256: sherpaWhisperArchiveSHA256[model]},
			CheckFiles: []string{
				model + "-encoder.onnx",
				model + "-decoder.onnx",
			},
		}, nil
	case norm.Provider == STTProviderParakeet:
		p, err := ParakeetModel(cfg.ParakeetModel)
		if err != nil {
			return nil, err
		}
		return &Asset{
			ID:         "stt.parakeet.offline." + p.Name,
			Provider:   STTProviderParakeet,
			Mode:       STTModeOffline,
			Kind:       AssetKindSTT,
			Name:       p.Name,
			TargetDir:  p.DirName,
			Archive:    &AssetArchive{URL: p.URL, SHA256: p.ArchiveSHA256, CompatibleSHA256: p.CompatibleSHA256},
			CheckFiles: p.RequiredFiles(),
		}, nil
	case norm.Provider == STTProviderWhisperCPP:
		a, err := WhisperCPPModelAsset(cfg.WhisperCPPModel)
		if err != nil {
			return nil, err
		}
		return &Asset{
			ID:       "stt.whispercpp." + a.Name,
			Provider: "whispercpp",
			Mode:     "cli",
			Kind:     AssetKindSTT,
			Name:     a.Name,
			Files:    []AssetFile{{Path: filepath.Join("whispercpp", a.Filename), URL: a.URL, SHA256: a.SHA256, Size: a.Size}},
		}, nil
	case norm.Provider == STTProviderTranscribeCPP:
		a, err := TranscribeCPPModel(cfg.TranscribeCPPModel)
		if err != nil {
			return nil, err
		}
		return &Asset{
			ID:       "stt.transcribecpp." + a.Name,
			Provider: STTProviderTranscribeCPP,
			Mode:     STTModeOffline,
			Kind:     AssetKindSTT,
			Name:     a.Name,
			Files:    []AssetFile{{Path: a.RelPath(), URL: a.URL, SHA256: a.SHA256, Size: a.Size}},
			License:  a.License,
			Source:   a.Source,
		}, nil
	}
	return nil, nil
}

// ModelFiles returns the individual-file downloads in this manifest (the legacy
// ModelFile view).
func (m AssetManifest) ModelFiles() []ModelFile {
	var files []ModelFile
	for _, a := range m.Assets {
		if a.IsArchive() {
			continue
		}
		for _, f := range a.Files {
			files = append(files, ModelFile{Name: f.Path, URL: f.URL, Size: f.Size, SHA256: f.SHA256})
		}
	}
	return files
}

// AssetScope selects which asset kinds a request should cover.
type AssetScope struct {
	Decision bool
	STT      bool
	TTS      bool
	VAD      bool
	Speaker  bool
}

// ScopedAssetRequest returns the asset request for cfg narrowed to the kinds
// selected in scope. Kinds outside the scope are never requested; kinds inside
// it are requested only when cfg needs them, exactly as DefaultAssetRequest
// decides.
func ScopedAssetRequest(cfg *Config, scope AssetScope) AssetRequest {
	// Route through NormalizeSTT so this agrees with ManifestFor on every alias
	// (including the empty default, which normalizes to sherpa-offline); an
	// unrecognized provider needs no STT asset, matching the resolver. A
	// recognized provider with an invalid stt_mode still needs STT, so the
	// mode error surfaces in ManifestFor instead of silently skipping assets.
	_, sttOK := NormalizeSTT(cfg.STTProvider)
	return AssetRequest{
		NeedDecision: scope.Decision && ManagedDecisions(cfg),
		NeedSTT:      scope.STT && sttOK,
		NeedTTS:      scope.TTS && ManagedTTS(cfg),
		NeedVAD:      scope.VAD && cfg.VADEnabled,
		NeedSpeaker:  scope.Speaker && cfg.Speaker.Enabled && (cfg.Speaker.Meeting.Enabled || cfg.Speaker.Live.Enabled),
	}
}

// DefaultAssetRequest returns the asset request the default setup/startup path
// uses for cfg — the same provider selection EnsureModels applies.
func DefaultAssetRequest(cfg *Config) AssetRequest {
	req := ScopedAssetRequest(cfg, AssetScope{STT: true, TTS: true, VAD: true, Speaker: true, Decision: true})
	req.NeedSkills = BuiltinSkillMatching(cfg)
	return req
}

// AssetStatus reports the on-disk installation state of one asset.
type AssetStatus struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Provider  string    `json:"provider"`
	Mode      string    `json:"mode,omitempty"`
	Kind      AssetKind `json:"kind"`
	Installed bool      `json:"installed"`
	Missing   []string  `json:"missing,omitempty"`
	// Optional marks install state a surface lists but never gates on: the
	// asset improves the experience and its absence leaves speech working.
	Optional bool `json:"optional,omitempty"`
	// Detail is optional human state when Installed/Missing is not enough
	// (e.g. legacy trees that ensure will not remove).
	Detail string `json:"detail,omitempty"`
	// License/Source mirror the asset's attribution obligation, so every
	// surface built from Status carries it.
	License string `json:"license,omitempty"`
	Source  string `json:"source,omitempty"`
}

// installPaths returns the absolute paths that must exist for the asset to be
// considered installed under modelsDir.
func (a Asset) installPaths(modelsDir string) []string {
	if a.IsArchive() {
		target := modelsDir
		if a.TargetDir != "" {
			target = filepath.Join(modelsDir, a.TargetDir)
		}
		paths := make([]string, 0, len(a.CheckFiles))
		for _, cf := range a.CheckFiles {
			paths = append(paths, filepath.Join(target, cf))
		}
		return paths
	}
	paths := make([]string, 0, len(a.Files))
	for _, f := range a.Files {
		paths = append(paths, filepath.Join(modelsDir, f.Path))
	}
	return paths
}

func (a Asset) installProblems(modelsDir string) []string {
	if a.IsArchive() {
		target := modelsDir
		if a.TargetDir != "" {
			target = filepath.Join(modelsDir, a.TargetDir)
		}
		var missing []string
		for _, p := range a.installPaths(modelsDir) {
			if !pathExists(p) {
				missing = append(missing, p)
			}
		}
		if len(missing) > 0 {
			return missing
		}
		if a.Archive.SHA256 != "" && !a.Archive.source(a.ID).installedIn(target, a.CheckFiles) {
			return []string{archiveInstallMarkerPath(target, a.ID)}
		}
		return nil
	}

	var missing []string
	for _, f := range a.Files {
		p := filepath.Join(modelsDir, f.Path)
		if !fileVerified(p, f.Size, f.SHA256) {
			missing = append(missing, p)
		}
	}
	return missing
}

// Status resolves the installation state of every asset in the manifest under
// modelsDir. It only reads the filesystem and never downloads.
func (m AssetManifest) Status(modelsDir string) []AssetStatus {
	out := make([]AssetStatus, 0, len(m.Assets))
	for _, a := range m.Assets {
		st := AssetStatus{ID: a.ID, Name: a.Name, Provider: a.Provider, Mode: a.Mode, Kind: a.Kind, License: a.License, Source: a.Source}
		st.Missing = a.installProblems(modelsDir)
		st.Installed = len(st.Missing) == 0
		out = append(out, st)
		if a.decisionRuntime {
			device, _ := decider.DeviceFor(runtime.GOOS, runtime.GOARCH, a.decisionDevice, false)
			ready := decider.NativeReadyFor(modelsDir, a.decisionModel, device)
			if (a.decisionDevice == "" || a.decisionDevice == "auto") && runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
				ready = ready || decider.NativeReadyFor(modelsDir, a.decisionModel, "cuda")
			}
			runtime := AssetStatus{ID: "decision.runtime.environment", Name: "Verified native decision runtime", Provider: "decider", Kind: AssetKindDecision, Installed: ready}
			if !ready {
				runtime.Missing = []string{decider.NativePath(modelsDir, device)}
				runtime.Detail = "run models ensure --decision to install the pinned native runtime"
			}
			out = append(out, runtime)
		}
	}
	return out
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// ModelArchives returns the archive downloads in this manifest (the legacy
// ModelArchive view), resolving each relative TargetDir under base.
func (m AssetManifest) ModelArchives(base string) []ModelArchive {
	var archives []ModelArchive
	for _, a := range m.Assets {
		if !a.IsArchive() {
			continue
		}
		targetDir := ""
		if a.TargetDir != "" {
			targetDir = filepath.Join(base, a.TargetDir)
		}
		archives = append(archives, ModelArchive{
			ID:           a.ID,
			Name:         a.Name,
			URL:          a.Archive.URL,
			SHA256:       a.Archive.SHA256,
			PriorSHA256:  a.Archive.earlier(),
			FallbackURLs: a.Archive.FallbackURLs,
			TargetDir:    targetDir,
			CheckFiles:   a.CheckFiles,
		})
	}
	return archives
}
