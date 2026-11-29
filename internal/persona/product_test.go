package persona

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func productProfile(id, name string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("schema: obey-voice.persona.v1\nid: " + id + "\ndisplay_name: " + name +
		"\nbuiltin: true\ntts:\n    provider: openai-speech\n    voice: Harper\nprompts:\n    persona: " + id + "\n")}
}

func productPrompt(name string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("schema: obey-voice.prompt.v1\nprompt:\n  name: " + name + "\n  kind: persona\n  system_prompt: |-\n    You are {agent_name}, the product's own.\n")}
}

// A product with its own cast: a new install has that cast and nothing else,
// starts on the product's persona, and that persona is what a load applies.
func TestProductCastIsTheOnlyOneANewInstallHas(t *testing.T) {
	if ids := ShippedIDs(); len(ids) < 2 || ids[0] != ObeyID || DefaultID() != ObeyID {
		t.Fatalf("Obey Voice's own catalog = %q, default %q", ids, DefaultID())
	}

	config.SetProductForTest(t, config.Product{
		Name: "Nora", Slug: "nora",
		Personas:       fstest.MapFS{"nora.yaml": productProfile("nora", "Nora")},
		DefaultPersona: "nora",
		Prompts:        fstest.MapFS{"persona.yaml": productPrompt("nora")},
	})
	setConfigDir(t, t.TempDir())

	if DefaultID() != "nora" {
		t.Fatalf("DefaultID = %q", DefaultID())
	}
	if ids := ShippedIDs(); len(ids) != 1 || ids[0] != "nora" {
		t.Fatalf("catalog = %q, want only the product's persona", ids)
	}
	if IsBuiltinID("samantha") || IsBuiltinID(ObeyID) || !IsBuiltinID("nora") {
		t.Error("Obey Voice's ids are still treated as shipped under another product")
	}

	cfg, err := config.Load() // through the persona hook, as the application loads
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(onDisk) != 1 || onDisk[0].ID != "nora" {
		t.Fatalf("a new install was seeded with %d personas, want only nora", len(onDisk))
	}
	if cfg.ActivePersona != "nora" || ActiveID(cfg) != "nora" || cfg.AgentName != "Nora" || cfg.Persona != "nora" {
		t.Errorf("after a load: active=%q agent=%q prompt=%q", cfg.ActivePersona, cfg.AgentName, cfg.Persona)
	}
	if cfg.OpenAISpeechVoice != "Harper" || !config.OpenAISpeechSelected(cfg) {
		t.Errorf("the persona's voice was not applied: %q through %q", cfg.OpenAISpeechVoice, cfg.TTSProvider)
	}
}

func TestCheckCatalogSaysWhatIsWrong(t *testing.T) {
	good := fstest.MapFS{"nora.yaml": productProfile("nora", "Nora")}
	if err := CheckCatalog(good, "nora"); err != nil {
		t.Fatalf("a usable catalog: %v", err)
	}
	for why, tc := range map[string]struct {
		files fstest.MapFS
		id    string
		want  string
	}{
		"the starting persona is not in it": {good, "juno", "missing default id"},
		"empty":                             {fstest.MapFS{}, "nora", "missing default id"},
		"not a profile":                     {fstest.MapFS{"nora.yaml": {Data: []byte("id: [")}}, "nora", "nora.yaml"},
		"two files, one id":                 {fstest.MapFS{"a.yaml": productProfile("nora", "Nora"), "b.yaml": productProfile("nora", "Nora")}, "nora", "duplicate"},
	} {
		if err := CheckCatalog(tc.files, tc.id); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one naming %q", why, err, tc.want)
		}
	}
}
