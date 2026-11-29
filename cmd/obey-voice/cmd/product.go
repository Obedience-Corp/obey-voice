package cmd

import "github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"

// applyProduct names the command tree after the running product. The tree is
// built at package initialization, before a program can have said which
// product it is, so this runs at the top of Execute.
//
// Obey Voice keeps the text written on rootCmd. Any other product gets its own
// command name and header, so its --help never introduces it as Obey Voice.
func applyProduct() {
	if config.IsObeyVoice() {
		return
	}
	running := config.CurrentProduct()
	rootCmd.Use = running.Command
	rootCmd.Short = running.Tagline
	rootCmd.Long = running.Name
	if running.Tagline != "" {
		rootCmd.Long = running.Name + " — " + running.Tagline
	} else {
		rootCmd.Short = running.Name
	}
}
