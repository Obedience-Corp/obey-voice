package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/render"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// renderRunner executes a validated render invocation. The cgo command layer
// supplies the real synthesizing runner; the integration build supplies a
// plan-only runner. This keeps the command definition (flags + validation)
// cgo-free and shared across both binaries.
type renderRunner func(cmd *cobra.Command, opts render.Options) error

// newRenderCmd builds the `obey-voice render` command. It parses and validates
// flags (cgo-free) and delegates execution to run.
func newRenderCmd(run renderRunner, loadConfig configLoader) *cobra.Command {
	var (
		opts        render.Options
		fromLibrary string
	)

	cmd := &cobra.Command{
		Use:   "render [input]",
		Short: "Render text, articles, or books to audio (batch, scriptable)",
		Long: `Render documents to audio files without the live voice pipeline.

Batch narration is noninteractive and scriptable: it reads text, Markdown, HTML,
URL articles, EPUB, or digital PDF and writes WAV files plus a manifest.

Use --from-library QUERY to resolve the input from the Calibre library
(requires calibre_enabled=true). Mutually exclusive with a positional input.

Examples:
  obey-voice render article.md --out out/article.wav
  obey-voice render article.md --out-dir out/article
  cat notes.txt | obey-voice render --stdin --out notes.wav
  obey-voice render book.epub --out-dir out/book --json
  obey-voice render --from-library "Crypto 101" --out-dir out/crypto
  echo "Hello." | obey-voice render --stdin --out hi.wav --tts-provider openai-speech --voice Miles

--tts-provider picks the speech engine for one call, so a script keeps its
engine and voice whichever engine the app is set to.

Markdown, HTML, URL, and PDF accept either --out (one WAV) or --out-dir (one
WAV per section/heading/page plus a manifest). EPUB requires --out-dir. Plain
text is single-file only (--out).

Scripting:
  WAV is always written and is the source of truth. --audio-format mp3|m4a|m4b|
  aac|opus additionally encodes via an external encoder (default ffmpeg); a
  missing encoder fails before any synthesis. A failed chapter/section is
  recorded in the manifest and the rest still render; rerun with --resume to
  retry only the failed/changed units (unchanged outputs are skipped). With
  --json the summary reports completed/skipped/failed counts and exits non-zero
  if any unit failed, e.g.:
    obey-voice render book.epub --out-dir out/book --audio-format mp3 --json \
      | jq '.failed'`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				opts.Input = args[0]
			}
			if err := resolveFromLibraryFlag(cmd, loadConfig, &opts, fromLibrary, len(args) > 0); err != nil {
				return err
			}
			if err := opts.Validate(); err != nil {
				return err
			}
			return run(cmd, opts)
		},
	}

	f := cmd.Flags()
	f.BoolVar(&opts.Stdin, "stdin", false, "Read input text from stdin")
	f.StringVar((*string)(&opts.Format), "format", string(render.FormatAuto), "Input format: text|markdown|html|url|epub|pdf|auto")
	f.StringVar(&opts.Out, "out", "", "Write a single audio file to PATH")
	f.StringVar(&opts.OutDir, "out-dir", "", "Write chapter/section files and a manifest to DIR (markdown/html/url/epub/pdf)")
	f.StringVar(&opts.Title, "title", "", "Override the document title")
	f.StringVar(&fromLibrary, "from-library", "", "Resolve input from Calibre library search query (mutually exclusive with positional input)")
	addRenderPassthroughFlags(cmd, &opts)

	return cmd
}

// addRenderPassthroughFlags registers the render flags shared with task
// wrappers such as `audiobook create`, so their semantics cannot drift apart.
func addRenderPassthroughFlags(cmd *cobra.Command, opts *render.Options) {
	f := cmd.Flags()
	f.StringVar(&opts.Provider, "tts-provider", "", "Use this TTS engine for this render only (kokoro|qwen3-tts|audio8|openai-speech|drama-3); the saved setting is unchanged")
	f.StringVar(&opts.Voice, "voice", "", "Override the configured TTS voice")
	f.StringVar(&opts.Language, "language", "", "Override the configured Qwen synthesis language")
	f.Float64Var(&opts.Speed, "speed", 0, "Override the configured speech speed")
	f.Int64Var(&opts.Seed, "seed", 0, "Pick a different take of the same text (drama-3 only; the same seed repeats a take)")
	f.StringVar(&opts.Manifest, "manifest", "", "Write the render manifest to PATH (default OUT_DIR/manifest.json for --out-dir)")
	f.BoolVar(&opts.JSON, "json", false, "Print a machine-readable summary")
	f.BoolVar(&opts.Resume, "resume", false, "Skip completed manifest entries with matching text hash")
	f.BoolVar(&opts.Overwrite, "overwrite", false, "Replace existing outputs")
	f.StringVar(&opts.AudioFormat, "audio-format", "", "Also encode output to mp3|m4a|m4b|aac|opus via an external encoder (WAV is always written)")
	f.StringVar(&opts.EncoderBin, "encoder", "", "External encoder binary to use (default: ffmpeg)")
	f.IntVar(&opts.MaxSegmentChars, "max-segment-chars", 0, "Max characters per TTS segment (0 = default 1500; min 100 when set)")
	f.StringVar(&opts.PauseHeading, "pause-heading", "", "Silence after section headings in --out-dir renders (Go duration, e.g. 750ms; default none)")
	f.StringVar(&opts.PauseParagraph, "pause-paragraph", "", "Silence after paragraphs (Go duration, e.g. 500ms; default none)")
	f.StringVar(&opts.CodeBlocks, "code-blocks", "", "Markdown fenced code policy: skip|read (default skip)")
}

// applyRenderProvider points cfg at the --tts-provider engine, in memory only,
// so one render can name its engine without touching the saved setting.
func applyRenderProvider(cfg *config.Config, opts *render.Options) error {
	if opts.Provider == "" {
		return nil
	}
	name := strings.ToLower(strings.TrimSpace(opts.Provider))
	engines := config.RenderTTSProviders()
	if !slices.Contains(engines, name) {
		return fmt.Errorf("render: unknown --tts-provider %q (choose %s)", opts.Provider, strings.Join(engines, ", "))
	}
	cfg.TTSProvider = name
	opts.Provider = name
	return nil
}

// applyVoiceOverrides folds CLI --voice/--speed into cfg and writes the
// resolved effective values back into opts, so manifests and resume keys record
// the voice/speed actually used even when they came from config.
func applyVoiceOverrides(cfg *config.Config, opts *render.Options) {
	if strings.EqualFold(strings.TrimSpace(cfg.TTSProvider), "qwen3-tts") {
		if opts.Voice != "" {
			cfg.QwenTTSVoice = opts.Voice
		}
		opts.Voice = cfg.QwenTTSVoice
		if opts.Language != "" {
			cfg.QwenTTSLanguage = opts.Language
		}
		opts.Language = cfg.QwenTTSLanguage
	} else {
		// Onto the key the provider reads: routing an audio8 voice into
		// tts_voice would render the packaged reference and say nothing about
		// the voice that was asked for.
		if opts.Voice != "" {
			config.SetTTSVoiceFor(cfg, cfg.TTSProvider, opts.Voice)
		}
		opts.Voice = config.TTSVoiceFor(cfg, cfg.TTSProvider)
	}
	if opts.Speed > 0 {
		cfg.SpeechSpeed = opts.Speed
	}
	if strings.EqualFold(cfg.TTSProvider, config.Drama3ProviderName) {
		cfg.SpeechSpeed = 0 // It paces itself; the shared speed default is Kokoro's.
	}
	opts.Speed = cfg.SpeechSpeed
}

func writeRenderJSON(out io.Writer, payload map[string]any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}

// runRenderPlan reports the resolved render plan. The synthesis runtime is wired
// in the next task; for now this validates the invocation and shows what would
// be produced.
func runRenderPlan(cmd *cobra.Command, opts render.Options) error {
	out := cmd.OutOrStdout()

	input := "stdin"
	if !opts.Stdin {
		input = opts.Input
	}
	output := opts.Out
	if opts.MultiFile() {
		output = opts.OutDir + " (multi-file + manifest)"
	}

	fmt.Fprintln(out, "  Render plan")
	fmt.Fprintf(out, "    input:  %s\n", input)
	fmt.Fprintf(out, "    format: %s\n", opts.ResolveFormat())
	fmt.Fprintf(out, "    output: %s\n", output)
	if opts.Voice != "" {
		fmt.Fprintf(out, "    voice:  %s\n", opts.Voice)
	}
	if opts.Language != "" {
		fmt.Fprintf(out, "    language: %s\n", opts.Language)
	}
	fmt.Fprintln(out, "  (render runtime is wired in the next task; no audio produced yet)")
	return nil
}
