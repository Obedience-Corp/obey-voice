package config

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultParakeetModel is the parakeet_model used when the key is unset:
// English, punctuated and cased, the most accurate of the three.
const DefaultParakeetModel = "tdt-0.6b-v2"

// ParakeetAsset describes a bundled NVIDIA Parakeet TDT model released through
// sherpa-onnx as an offline NeMo transducer (encoder/decoder/joiner + tokens).
// All bundled variants are int8 archives.
type ParakeetAsset struct {
	Name          string // parakeet_model value, e.g. tdt-0.6b-v2
	Languages     string // what the model transcribes, for pickers and docs
	URL           string
	ArchiveSHA256 string // checksum of the compressed release archive
	// CompatibleSHA256 are earlier archives whose installs stay in use; see
	// AssetArchive.CompatibleSHA256.
	CompatibleSHA256 []string
	DirName          string // directory the archive extracts to under the models dir
}

const parakeetReleaseBase = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/"

var parakeetModels = map[string]ParakeetAsset{
	// Upstream asr-models asset 939743591, republished 2026-12-25 with the
	// encoder's weights in a file of their own. Decoder, joiner and tokens are
	// those of 2026-11-07. The encoder was exported again: its weights differ by
	// rounding, which changes a word here and there. On 29 minutes of LibriSpeech
	// dev-clean, 3.37% of words were wrong before and 3.28% after.
	"tdt-0.6b-v2": {
		Name:             "tdt-0.6b-v2",
		Languages:        "English",
		URL:              parakeetReleaseBase + "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8.tar.bz2",
		ArchiveSHA256:    "32138e576b4f074155bb3c51f3a7c242c741948b5fce2c6e670cfbf43ccd4775",
		CompatibleSHA256: []string{"6fc4426b54aa549a0019b8a75b8dea59164e71790a37ac56a045ad57f915f714"},
		DirName:          "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8",
	},
	// Upstream asr-models asset 939750547, republished 2026-12-25.
	"tdt-0.6b-v3": {
		Name:          "tdt-0.6b-v3",
		Languages:     "25 European languages incl. English",
		URL:           parakeetReleaseBase + "sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8.tar.bz2",
		ArchiveSHA256: "45894326b0394a80b928be7f80dad937e94275acd0ebbd8de356c95f4d539f9d",
		DirName:       "sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8",
	},
	"tdt-110m": {
		Name:          "tdt-110m",
		Languages:     "English (small, fast)",
		URL:           parakeetReleaseBase + "sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8.tar.bz2",
		ArchiveSHA256: "f628312e9fdf8686374cb01a69425c41732529d540860311f16f37cbc32cfe9b",
		DirName:       "sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8",
	},
}

// ParakeetModelNames lists the accepted parakeet_model values, sorted.
func ParakeetModelNames() []string {
	names := make([]string, 0, len(parakeetModels))
	for name := range parakeetModels {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ParakeetModel resolves a parakeet_model value; empty selects the default.
func ParakeetModel(name string) (ParakeetAsset, error) {
	key := strings.TrimSpace(strings.ToLower(name))
	if key == "" {
		key = DefaultParakeetModel
	}
	asset, ok := parakeetModels[key]
	if !ok {
		return ParakeetAsset{}, fmt.Errorf("unsupported parakeet_model %q; choose one of %s", name, strings.Join(ParakeetModelNames(), ", "))
	}
	return asset, nil
}

// ModelDir joins the asset directory to the base models dir.
func (a ParakeetAsset) ModelDir(base string) string { return filepath.Join(base, a.DirName) }

// Encoder, Decoder, Joiner and Tokens name the files sherpa-onnx loads.
func (a ParakeetAsset) Encoder() string { return "encoder.int8.onnx" }
func (a ParakeetAsset) Decoder() string { return "decoder.int8.onnx" }
func (a ParakeetAsset) Joiner() string  { return "joiner.int8.onnx" }
func (a ParakeetAsset) Tokens() string  { return "tokens.txt" }

// EnglishOnly reports whether the model transcribes English only.
func (a ParakeetAsset) EnglishOnly() bool { return a.Name != "tdt-0.6b-v3" }

// RequiredFiles lists the files that must exist after extraction.
func (a ParakeetAsset) RequiredFiles() []string {
	return []string{a.Encoder(), a.Decoder(), a.Joiner(), a.Tokens()}
}

// parakeetModelLabels describes the language and size tradeoffs in model pickers.
func parakeetModelLabels() map[string]string {
	return map[string]string{
		"tdt-0.6b-v2": "English — Parakeet v2 (600M)",
		"tdt-0.6b-v3": "Multilingual (25 languages) — Parakeet v3 (600M)",
		"tdt-110m":    "English — Parakeet small (110M)",
	}
}
