package brain

import (
	"context"
	"strings"

	"github.com/ollama/ollama/api"
)

const playAudioToolName = "play_audio"

const playAudioDescription = `Play an audio file to the user through this conversation, so they hear it on the phone, tablet or computer they are talking to you from. Use it when the user asks to hear a file, or after you made audio for them. It plays once your reply has been spoken, and the user's next words stop it: if they ask you to stop it, it has already stopped, so just say so. A 16-bit WAV always works; MP3, M4A and others work where ffmpeg is installed. Never play sound with a command such as afplay: the user may not be at that computer. To read text aloud, do not make a file: say the text in your reply.`

func playAudioTool() api.Tool {
	return api.Tool{Type: "function", Function: api.ToolFunction{
		Name:        playAudioToolName,
		Description: playAudioDescription,
		Parameters: api.ToolFunctionParameters{
			Type:     "object",
			Required: []string{"path"},
			Properties: orderedProps(map[string]api.ToolProperty{
				"path": {Type: api.PropertyType{"string"}, Description: "Audio file path, from the work directory or absolute."},
			}),
		},
	}}
}

// AudioPlayer plays audio files for the person a turn answers, after the
// turn's reply. Queue checks the file at an absolute path and returns what
// the model reads about it.
type AudioPlayer interface {
	Queue(ctx context.Context, path string) (string, error)
}

// offersPlayAudio reports whether a turn's tools include play_audio: the
// host can play sound to the person, and it is a live direct turn answering
// them.
func (o *OllamaBrain) offersPlayAudio(opts StreamOptions) bool {
	return opts.AudioPlayer != nil && !customAgent(o.cfg) && opts.ToolsEnabled && o.answersLive(opts) &&
		opts.Control == nil && !opts.OmitTurnInstruction
}

func (s *toolSession) runPlayAudio(ctx context.Context, workDir, path string) (string, toolEnd) {
	if s.audio == nil {
		return failWith("play_audio is not available in this turn")
	}
	if strings.TrimSpace(path) == "" {
		return failWith("path is required")
	}
	text, err := s.audio.Queue(ctx, resolvePath(workDir, path))
	if err != nil {
		return failWith(err.Error())
	}
	return text, toolSucceeded()
}
