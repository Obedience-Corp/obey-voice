//go:build !integration

package cmd

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

// The agent's conversation follows the agent to the folder it works in now.
// A folder chosen for a persona stays chosen.
func TestTheAgentsConversationWorksWhereTheAgentDoes(t *testing.T) {
	personaEnv(t)
	t.Setenv("OBEY_VOICE_WORK_DIR", "")
	t.Setenv("WORK_DIR", "")
	if lastConversation(&config.Config{}) != nil {
		t.Fatal("a conversation was found where none is saved")
	}
	before, _ := filepath.EvalSymlinks(t.TempDir())
	now, _ := filepath.EvalSymlinks(t.TempDir())
	chosen, _ := filepath.EvalSymlinks(t.TempDir())
	sess := session.New("ollama", "test")
	sess.WorkDir, sess.WorkDirSource = before, "launch-dir"
	sess.Directories = &config.ConversationDirectories{
		Default: config.ConversationDirectory{Dir: before, Source: "launch-dir"},
		Personas: map[string]config.ConversationDirectory{
			"samantha": {Dir: before, Source: "launch-dir"},
			"jarvis":   {Dir: chosen, Source: "persona"},
		},
	}
	if err := sess.Save(nil); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{ActivePersona: "samantha", WorkDir: now, WorkDirSource: "config"}
	last := lastConversation(cfg)
	if last == nil || last.ID != sess.ID {
		t.Fatalf("picked up %+v, want %s", last, sess.ID)
	}
	if err := resolveConversationDirectory(cfg, "samantha", "", last); err != nil {
		t.Fatal(err)
	}
	if cfg.WorkDir != now {
		t.Fatalf("working in %s, want %s", cfg.WorkDir, now)
	}
	if got := cfg.ConversationDirectories.Personas["jarvis"].Dir; got != chosen {
		t.Fatalf("a persona's own folder became %q", got)
	}
}

// One saved conversation that cannot be opened does not keep the agent
// down. A failure that is not the conversation's is tried again with it.
func TestAConversationThatCannotBeContinuedStartsANewOne(t *testing.T) {
	last := &session.Session{ID: "saved"}
	broken := &appTUI.PersonaBindingError{Err: errors.New("unreadable"), SessionID: "saved"}
	for name, tc := range map[string]struct {
		err   error
		fresh bool
	}{
		"its own failure":   {broken, true},
		"a missing model":   {errors.New("model not found"), false},
		"another one fails": {&appTUI.PersonaBindingError{Err: errors.New("x"), SessionID: "other"}, false},
	} {
		var seeds []*session.Session
		build := continuing(last, func(seed *session.Session) appTUI.RuntimeBuilder {
			return func(context.Context, appTUI.BuildProgress, string, string) (*appTUI.ConversationRuntime, error) {
				seeds = append(seeds, seed)
				if seed != nil {
					return nil, tc.err
				}
				return &appTUI.ConversationRuntime{}, nil
			}
		})
		rt, err := build(context.Background(), nil, "", "")
		if tc.fresh != (err == nil && rt != nil && len(seeds) == 2 && seeds[1] == nil) {
			t.Errorf("%s: err %v, built from %d seeds", name, err, len(seeds))
		}
		if !tc.fresh && !errors.Is(err, tc.err) {
			t.Errorf("%s: err %v, want its own", name, err)
		}
	}
}
