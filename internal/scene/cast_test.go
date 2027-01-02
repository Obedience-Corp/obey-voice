package scene

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

const threeVoiceScript = `schema: obey-voice.scene.v1
id: kitchen
mode: generate
cast:
  - {id: sam, persona: samantha}
  - {id: uncle, persona: uncle-fu}
  - {id: rita, persona: rita}
scene:
  opener: {speaker: uncle, text: "Who ate the last dumpling?"}
  max_turns: 7
`

func threeCast() []CastRuntime {
	return append(generateCast(), CastRuntime{
		ID: "rita", PersonaID: "rita", DisplayName: "Rita",
		BrainProvider: "ollama", BrainModel: "qwen3:8b",
		Template: SynthTemplate{Provider: "kokoro", Voice: "bf_emma"},
		Config:   &config.Config{AgentName: "Rita"},
	})
}

// Three speakers go round in cast order, and each one hears everything said
// since they last spoke, with the name of whoever said it.
func TestSceneResolveThreeSpeakersTakeTurns(t *testing.T) {
	req := generateRequest(t, t.TempDir(), threeVoiceScript, Options{})
	req.Cast = threeCast()
	brains := newFakeBrains()
	brains.setup = func(b *fakeBrain) {
		if b.name == "Rita" {
			b.reply = func(int) (string, error) { return "Rita: It was me.", nil }
		}
	}
	resolved, err := resolveWith(t, req, brains)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got, want := speakers(resolved.Turns), []string{"uncle", "rita", "sam", "uncle", "rita", "sam", "uncle"}; !slices.Equal(got, want) {
		t.Fatalf("speakers = %v, want %v", got, want)
	}
	if got := resolved.Turns[1].Text; got != "It was me." {
		t.Errorf("rita's line = %q, want her own name taken off", got)
	}
	if got, want := brains.sam().inputs[0], "Uncle Fu: Who ate the last dumpling?\nRita: It was me."; got != want {
		t.Errorf("sam heard %q, want %q", got, want)
	}
	if got, want := brains.uncle().inputs[0], "Rita: It was me.\nSamantha: Samantha line 1"; got != want {
		t.Errorf("uncle heard %q, want %q", got, want)
	}
	briefing := brains.sam().loaded[0][0].Content
	for _, want := range []string{"Samantha and Uncle Fu and Rita", "You are talking to the other characters", "do not write the others' words"} {
		if !strings.Contains(briefing, want) {
			t.Errorf("briefing lacks %q:\n%s", want, briefing)
		}
	}
}

// A resumed scene gives each brain the history an uninterrupted one would have
// built, whatever the number of speakers.
func TestSceneResolveThreeSpeakersResume(t *testing.T) {
	dir := t.TempDir()
	whole := generateRequest(t, t.TempDir(), threeVoiceScript, Options{})
	whole.Cast = threeCast()
	straight := newFakeBrains()
	if _, err := resolveWith(t, whole, straight); err != nil {
		t.Fatal(err)
	}

	first := generateRequest(t, dir, threeVoiceScript, Options{MaxTurns: 5, MaxTurnsSet: true})
	first.Cast = threeCast()
	if _, err := resolveWith(t, first, newFakeBrains()); err != nil {
		t.Fatal(err)
	}
	second := generateRequest(t, dir, threeVoiceScript, Options{Resume: true})
	second.Cast = threeCast()
	brains := newFakeBrains()
	if _, err := resolveWith(t, second, brains); err != nil {
		t.Fatal(err)
	}
	for name, b := range brains.made {
		want := straight.made[name].history
		if len(b.history) != len(want) {
			t.Fatalf("%s: resumed history has %d turns, a straight run %d", name, len(b.history), len(want))
		}
		for i := range want {
			// The fakes number their lines per run, so only the shape and who
			// spoke can match on the lines written after resuming.
			if b.history[i].Role != want[i].Role || strings.Count(b.history[i].Content, "\n") != strings.Count(want[i].Content, "\n") {
				t.Errorf("%s: history[%d] = %+v, want the shape of %+v", name, i, b.history[i], want[i])
			}
		}
	}
}

func drama3Cast() []*ttsPersona {
	return []*ttsPersona{
		{id: "sam", persona: "samantha", template: SynthTemplate{Provider: "drama-3", Voice: "ana", VoiceRevision: "a1"}},
		{id: "uncle", persona: "uncle-fu", template: SynthTemplate{Provider: "drama-3", Voice: "ben", VoiceRevision: "b1"}},
	}
}

// Every Drama 3 line travels with its own speaker's voice, and the manifest
// says which take it was.
func TestSceneRenderDrama3KeepsEachVoice(t *testing.T) {
	req := sceneFixture(t, t.TempDir(), drama3Cast()...)
	req.Options.Seed = 3
	audio, synth := newFakeAudio(), &fakeSynth{rate: 44100}
	result, err := newRenderer(audio, synth).Render(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	var voices []string
	for _, call := range synth.calls {
		voices = append(voices, call.Template.Voice)
	}
	if want := []string{"ana", "ben", "ana"}; !slices.Equal(voices, want) {
		t.Errorf("voices = %v, want %v", voices, want)
	}
	for _, turn := range result.Manifest.Turns {
		if turn.Seed != 3 {
			t.Errorf("turn %s seed = %d, want 3", turn.ID, turn.Seed)
		}
	}
}

// Another seed retakes only what is missing; a voice registered again retakes
// that speaker's lines.
func TestSceneRenderDrama3Resume(t *testing.T) {
	dir := t.TempDir()
	req := sceneFixture(t, dir, drama3Cast()...)
	audio, synth := newFakeAudio(), &fakeSynth{rate: 44100}
	render := func() Result {
		t.Helper()
		result, err := newRenderer(audio, synth).Render(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteRunManifest(ManifestPath(req.Options.OutDir), result.Manifest); err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := render()

	if err := os.Remove(filepath.Join(req.Options.OutDir, first.Manifest.Turns[1].WAV)); err != nil {
		t.Fatal(err)
	}
	req.Options.Resume, req.Options.Seed = true, 2
	synth.calls = nil
	second := render()
	if len(synth.calls) != 1 || synth.calls[0].Template.Voice != "ben" {
		t.Fatalf("calls = %+v, want only the missing line", synth.calls)
	}
	var seeds []int64
	for _, turn := range second.Manifest.Turns {
		seeds = append(seeds, turn.Seed)
	}
	if want := []int64{0, 2, 0}; !slices.Equal(seeds, want) {
		t.Errorf("seeds = %v, want %v", seeds, want)
	}

	req.Cast[0].Template.VoiceRevision = "a2"
	synth.calls = nil
	render()
	if len(synth.calls) != 2 || synth.calls[0].Template.Voice != "ana" || synth.calls[1].Template.Voice != "ana" {
		t.Errorf("calls = %+v, want both of the re-registered speaker's lines", synth.calls)
	}
}

// Keys written before voice revisions existed must still match.
func TestSceneTurnResumeKeyWithoutRevisionIsUnchanged(t *testing.T) {
	member := kokoroCast()[0].runtime()
	const want = "29b315b80f110deba14e90f196b6c0c1ab237be8339d83e7c4e6a5ace3e793d6"
	if got := turnResumeKey(member, "hi", "turns/000-sam.wav"); got != want {
		t.Errorf("resume key = %s, want %s", got, want)
	}
}
