package summon

import (
	"reflect"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func productRoster(t *testing.T, identities ...Identity) *Roster {
	t.Helper()
	r, err := NewRoster(identities)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNamedOnlyInProductName(t *testing.T) {
	r := productRoster(t,
		Identity{ID: "obey", DisplayName: "Obey"},
		Identity{ID: "wren", DisplayName: "Wren"},
		Identity{ID: "voice", DisplayName: "Voice"},
	)
	for _, tc := range []struct {
		text, id string
		want     bool
	}{
		{text: "This is just a test of Obey voice.", id: "obey", want: true},
		{text: "obey-voice is slow today", id: "obey", want: true},
		{text: "OBEY_VOICE crashed", id: "obey", want: true},
		{text: "I installed Obey Voice and Obey Voice again", id: "obey", want: true},
		{text: "This is just a test of Obey voice.", id: "voice", want: true},
		{text: "Obey, how do you like Obey Voice?", id: "obey", want: false},
		{text: "How do you like Obey Voice, Obey?", id: "obey", want: false},
		{text: "Obey, voice memo please", id: "obey", want: false},
		{text: "Obey. Voice notes are off", id: "obey", want: false},
		{text: "Obey what do you think", id: "obey", want: false},
		{text: "Wren, Obey Voice is slow", id: "wren", want: false},
		{text: "Is ObeyVoice running?", id: "obey", want: true},
		{text: "Obey Voices are many", id: "obey", want: false},
		{text: "Obey—voice is slow", id: "obey", want: true},
		{text: "Obey - Voice is slow", id: "obey", want: true},
		{text: "Obey -voice is slow", id: "obey", want: true},
		{text: "Obey; voice is slow", id: "obey", want: false},
		{text: "Obey\nvoice is slow", id: "obey", want: false},
		{text: "Obey -\nvoice is slow", id: "obey", want: false},
		{text: "Obey\t voice is slow", id: "obey", want: true},
		{text: "Obey  Voice is slow", id: "obey", want: true},
	} {
		if got := r.NamedOnlyInProductName(tc.text, tc.id); got != tc.want {
			t.Errorf("NamedOnlyInProductName(%q, %q) = %v, want %v", tc.text, tc.id, got, tc.want)
		}
	}
}

func TestPersonaNamedAfterTheProductIsStillAddressed(t *testing.T) {
	r := productRoster(t, Identity{ID: "app", DisplayName: "Obey Voice"}, Identity{ID: "wren", DisplayName: "Wren"})
	text := "Obey Voice, what time is it?"
	if r.NamedOnlyInProductName(text, "app") {
		t.Fatal("the product-named persona's whole name counted as only the product name")
	}
	got, err := r.Resolve(text)
	want := Address{PersonaID: "app", Remainder: "what time is it?", Reason: ReasonVocative}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Resolve(%q) = %#v, %v", text, got, err)
	}
}

func TestNamesThatGoPastTheProductNameAreStillNames(t *testing.T) {
	r := productRoster(t,
		Identity{ID: "assistant", DisplayName: "Obey Voice Assistant", Aliases: []string{"obey voice bot"}},
		Identity{ID: "wren", DisplayName: "Wren"},
	)
	for _, tc := range []struct {
		text string
		want bool
	}{
		{text: "what do you think, Obey Voice Assistant?", want: false},
		{text: "Obey Voice Assistant what do you think", want: false},
		{text: "Obey-Voice bot, hi", want: false},
		{text: "ObeyVoice Assistant, hi", want: false},
		{text: "Wren, Obey Voice is slow today", want: true},
	} {
		if got := r.NamedOnlyInProductName(tc.text, "assistant"); got != tc.want {
			t.Errorf("NamedOnlyInProductName(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
	got, err := r.Resolve("Obey Voice Assistant, hi")
	if err != nil || got.PersonaID != "assistant" {
		t.Fatalf("Resolve = %#v, %v", got, err)
	}
}

func TestGrammarDoesNotReadTheProductNameAsAName(t *testing.T) {
	r := productRoster(t, Identity{ID: "obey", DisplayName: "Obey"}, Identity{ID: "wren", DisplayName: "Wren"})
	for _, text := range []string{"Obey-voice, what time is it?", "Obey-voice.", "Obey—voice, hi", "Obey - Voice is slow", "Obey – voice, hi", "Hey obey-voice, hi", "Obey Voice, what time is it?", "Hey Obey voice"} {
		got, err := r.Resolve(text)
		if err != nil || got.PersonaID != "" {
			t.Errorf("Resolve(%q) = %#v, %v", text, got, err)
		}
		if exact := r.ResolveForegroundControl(text); exact.Kind != ExactControlNone {
			t.Errorf("ResolveForegroundControl(%q) = %#v", text, exact)
		}
	}
	for text, want := range map[string]string{
		"Obey, voice memo please": ReasonVocative,
		"Obey; voice memo please": ReasonVocative,
		"Obey, what time is it?":  ReasonVocative,
		"Obey what do you think":  ReasonImperative,
		"Hey Obey":                ReasonBareName,
	} {
		got, err := r.Resolve(text)
		if err != nil || got.PersonaID != "obey" || got.Reason != want {
			t.Errorf("Resolve(%q) = %#v, %v", text, got, err)
		}
	}
}

// Another product's name is the one treated as the product name. The usual
// case for a focused product is a name that is also its agent's: "Nora" the
// product, "Nora" the persona. Saying it must address the persona.
func TestProductNameFollowsTheRunningProduct(t *testing.T) {
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora"})
	r := productRoster(t, Identity{ID: "nora", DisplayName: "Nora", Aliases: []string{"Norah"}})
	for _, text := range []string{"Nora, what time is it?", "Hey Nora what time is it?", "Norah, what time is it?"} {
		if r.NamedOnlyInProductName(text, "nora") {
			t.Errorf("%q: the persona's own name counted as only the product's", text)
		}
		got, err := r.Resolve(text)
		if err != nil || got.PersonaID != "nora" || got.Remainder != "what time is it?" {
			t.Errorf("Resolve(%q) = %#v, %v", text, got, err)
		}
	}
	// Obey Voice is no longer the product, so its name is ordinary words here.
	other := productRoster(t, Identity{ID: "obey", DisplayName: "Obey"}, Identity{ID: "nora", DisplayName: "Nora"})
	if other.NamedOnlyInProductName("Obey Voice is running", "obey") {
		t.Error("Obey Voice was still treated as the product name under another product")
	}

	// A two-word product with a persona named for its first word behaves as
	// Obey Voice does with Obey.
	config.SetProductForTest(t, config.Product{Name: "Nora Home", Slug: "nora-home"})
	two := productRoster(t, Identity{ID: "nora", DisplayName: "Nora"})
	if !two.NamedOnlyInProductName("Is Nora-Home running?", "nora") {
		t.Error("a mention inside the two-word product name counted as naming the persona")
	}
	if two.NamedOnlyInProductName("Nora, is Nora Home running?", "nora") {
		t.Error("the persona named beside the product name was not counted")
	}
}
