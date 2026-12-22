//go:build !integration

package cmd

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts/drama3"
)

func addVoiceStoreFlag(cmd *cobra.Command) {
	cmd.Flags().String("provider", config.Audio8ProviderName, "Engine the voice is for: audio8 or drama-3")
}

// inDrama3Store runs fn when --provider names drama-3. done is false for
// audio8, whose handling is the rest of each command.
func inDrama3Store(cmd *cobra.Command, asJSON bool, fn func() error) (done bool, err error) {
	provider, _ := cmd.Flags().GetString("provider")
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case config.Audio8ProviderName:
		return false, nil
	case config.Drama3ProviderName:
		err = fn()
	default:
		err = codedError(codeInvalidProvider, "--provider %q: registered voices are for audio8 or drama-3", provider)
	}
	if err != nil && asJSON {
		err = emitJSONError(cmd, err)
	}
	return true, err
}

// drama3VoiceJSON is a saved voice plus where it is.
type drama3VoiceJSON struct {
	drama3.Voice
	Path    string `json:"path"`
	Removed bool   `json:"removed,omitzero"`
}

func registerDrama3Voice(cmd *cobra.Command, name string, asJSON bool) error {
	flags := cmd.Flags()
	path, _ := flags.GetString("wav")
	text, _ := flags.GetString("text")
	bootstrap, _ := flags.GetString("from-kokoro")
	locale, _ := flags.GetString("locale")
	consent, _ := flags.GetBool("consent")
	overwrite, _ := flags.GetBool("overwrite")
	path = strings.TrimSpace(path)
	switch {
	case bootstrap != "":
		return usageError("--from-kokoro is for audio8; drama-3 needs --wav FILE with --text")
	case path == "":
		return usageError("give the reference recording: --wav FILE with --text")
	case strings.TrimSpace(text) == "":
		return usageError("--text is required: the model needs the exact transcript of the recording")
	case !consent:
		return codedError(codeConfirmRequired, "pass --consent to confirm you have permission to use the voice in %s", path)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	samples, rate, err := audio.ReadWAVFloat32(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	digest, err := tts.Audio8SourceDigest(path)
	if err != nil {
		return fmt.Errorf("hashing %s: %w", path, err)
	}
	voice, err := drama3.SaveVoice(config.ModelsDirFrom(cfg), drama3.Voice{
		Name: name, Transcript: text, Locale: strings.TrimSpace(locale),
		Provenance: tts.Audio8VoiceProvenance{
			Kind: tts.Audio8VoiceRecorded, SourceFile: filepath.Base(path), SourceSHA256: digest,
			SourceSampleRate: rate, Consent: true,
		},
	}, samples, rate, overwrite)
	if err != nil {
		return err
	}
	if asJSON {
		return encodeJSON(cmd, drama3VoiceJSON{Voice: voice, Path: voice.Dir})
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "\n  %s\n", titleStyle.Render("Registered: "+voice.Name))
	fmt.Fprintf(out, "  reference    %.1fs from %s\n", voice.Seconds, voice.Provenance.SourceFile)
	fmt.Fprintf(out, "  path         %s\n", voice.Dir)
	fmt.Fprintf(out, "  %s\n\n", dimStyle.Render("narrate with it: obey-voice render FILE --out OUT.wav --tts-provider drama-3 --voice "+voice.Name))
	return nil
}

func listDrama3Voices(cmd *cobra.Command, asJSON bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	voices, err := drama3.ListVoices(config.ModelsDirFrom(cfg))
	if err != nil {
		return err
	}
	if asJSON {
		rows := make([]drama3VoiceJSON, 0, len(voices))
		for _, v := range voices {
			rows = append(rows, drama3VoiceJSON{Voice: v, Path: v.Dir})
		}
		return encodeJSON(cmd, map[string]any{"voices": rows})
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "\n  %s\n\n", titleStyle.Render("Registered drama-3 voices:"))
	for _, v := range voices {
		fmt.Fprintf(out, "  %s %s\n", keyStyle.Render(fmt.Sprintf("%-16s", v.Name)),
			dimStyle.Render(fmt.Sprintf("%.1fs · %s", v.Seconds, v.Provenance.SourceFile)))
	}
	fmt.Fprintf(out, "\n  %s\n\n", dimStyle.Render(fmt.Sprintf("%d registered.", len(voices))))
	return nil
}

func removeDrama3Voice(cmd *cobra.Command, name string, asJSON bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	modelsDir := config.ModelsDirFrom(cfg)
	if err := drama3.RemoveVoice(modelsDir, name); err != nil {
		if errors.Is(err, drama3.ErrVoiceNotFound) {
			return codedError(codeNotFound, "%v", err)
		}
		return err
	}
	name = strings.TrimSpace(name)
	if asJSON {
		return encodeJSON(cmd, drama3VoiceJSON{
			Voice: drama3.Voice{Name: name}, Path: filepath.Join(config.Drama3VoicesDir(modelsDir), name), Removed: true,
		})
	}
	fmt.Fprintf(cmd.OutOrStdout(), "\n  Removed %s\n\n", name)
	return nil
}
