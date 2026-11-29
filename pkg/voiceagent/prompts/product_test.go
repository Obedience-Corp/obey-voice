package prompts

import (
	"strings"
	"testing"
	"testing/fstest"
)

func promptFile(kind, name, text string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("schema: obey-voice.prompt.v1\nprompt:\n  name: " + name + "\n  kind: " + kind + "\n  system_prompt: |-\n    " + text + "\n")}
}

func useProductDocuments(t *testing.T, files fstest.MapFS) {
	t.Helper()
	if err := SetProductDocuments("Nora", files); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := SetProductDocuments("", nil); err != nil {
			t.Fatal(err)
		}
	})
}

func personaNames(t *testing.T) []string {
	t.Helper()
	docs, err := Shipped()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, doc := range docs {
		if doc.Prompt.Kind == KindPersona {
			names = append(names, doc.Prompt.Name)
		}
	}
	return names
}

// A product with a persona of its own has only that cast. Everything that is
// not a persona stays Obey Voice's, because a product is not asked to rewrite
// the turn, compaction and system documents to exist.
func TestProductPersonasReplaceTheShippedOnes(t *testing.T) {
	before, err := Shipped()
	if err != nil {
		t.Fatal(err)
	}
	shippedPersonas := len(personaNames(t))
	if shippedPersonas < 2 {
		t.Fatalf("Obey Voice ships %d personas; this test needs companions to remove", shippedPersonas)
	}

	useProductDocuments(t, fstest.MapFS{"persona.yaml": promptFile("persona", "nora", "You are {agent_name}, Nora's own.")})

	if got := personaNames(t); len(got) != 1 || got[0] != "nora" {
		t.Fatalf("personas = %q, want only the product's", got)
	}
	after, _ := Shipped()
	if len(after) != len(before)-shippedPersonas+1 {
		t.Errorf("%d documents, want every non-persona one kept (%d before, %d personas)", len(after), len(before), shippedPersonas)
	}
	def, err := Default(KindPersona)
	if err != nil || def.Prompt.Name != "nora" {
		t.Fatalf("the persona an install starts with = %+v, %v", def, err)
	}
	if doc, err := (Resolver{}).Resolve(KindPersona, "nora"); err != nil || !strings.Contains(doc.Assemble(), "Nora's own") {
		t.Errorf("Resolve(nora) = %v, %v", doc, err)
	}
	if _, err := (Resolver{}).Resolve(KindPersona, "samantha"); err == nil {
		t.Error("a shipped companion is still resolvable under a product with its own cast")
	}
	if _, err := Default(KindTurn); err != nil {
		t.Errorf("the turn document went with the personas: %v", err)
	}
	// And they are what a new install is seeded with.
	dir := t.TempDir()
	written, err := Seed(dir)
	if err != nil {
		t.Fatal(err)
	}
	var personas []string
	for _, rel := range written {
		if strings.HasPrefix(rel, "persona/") {
			personas = append(personas, rel)
		}
	}
	if len(personas) != 1 || personas[0] != "persona/nora.yaml" {
		t.Errorf("seeded personas = %q", personas)
	}
}

// A product that brings no persona keeps Obey Voice's, and can still replace
// or add any other document.
func TestProductDocumentsOverlayByFileName(t *testing.T) {
	shipped := personaNames(t)
	useProductDocuments(t, fstest.MapFS{
		"turn.yaml":           promptFile("turn", "turn", "The product's turn instruction."),
		"turn.terse.yaml":     promptFile("turn", "terse", "Be terse."),
		"notes.txt":           {Data: []byte("not a prompt document")},
		"nested/ignored.yaml": promptFile("turn", "ignored", "Not at the root."),
	})
	if got := personaNames(t); len(got) != len(shipped) {
		t.Errorf("personas = %q, want Obey Voice's %q kept", got, shipped)
	}
	if doc, err := Default(KindTurn); err != nil || !strings.Contains(doc.Assemble(), "The product's turn instruction.") {
		t.Errorf("the replaced turn document = %v, %v", doc, err)
	}
	if doc, err := (Resolver{}).Resolve(KindTurn, "terse"); err != nil || !strings.Contains(doc.Assemble(), "Be terse.") {
		t.Errorf("the added turn document = %v, %v", doc, err)
	}
	if _, err := (Resolver{}).Resolve(KindTurn, "ignored"); err == nil {
		t.Error("a document outside the root was picked up")
	}
}

func TestProductDocumentsThatCannotBeUsed(t *testing.T) {
	t.Cleanup(func() { _ = SetProductDocuments("", nil) })
	for why, files := range map[string]fstest.MapFS{
		"not a prompt document":           {"persona.yaml": {Data: []byte("schema: nonsense\n")}},
		"a cast with no starting persona": {"persona.nora.yaml": promptFile("persona", "nora", "x")},
		"two documents under one name": {
			"persona.yaml":   promptFile("persona", "nora", "x"),
			"persona.b.yaml": promptFile("persona", "nora", "y"),
		},
	} {
		if err := SetProductDocuments("Nora", files); err == nil {
			t.Errorf("%s: accepted", why)
		}
		// A refusal leaves the documents in force alone.
		if def, err := Default(KindPersona); err != nil || def.Prompt.Name != "obey" {
			t.Errorf("%s: the default persona became %+v, %v", why, def, err)
		}
	}
}

// The built-in documents a product keeps name the product, not Obey Voice.
func TestBuiltInDocumentsNameTheProduct(t *testing.T) {
	mentions := func() (obey, nora int) {
		docs, err := Shipped()
		if err != nil {
			t.Fatal(err)
		}
		for _, doc := range docs {
			text := doc.Assemble()
			obey += strings.Count(text, "Obey Voice")
			nora += strings.Count(text, "Nora")
		}
		return
	}
	obey, _ := mentions()
	if obey == 0 {
		t.Fatal("no built-in document names Obey Voice, so this test proves nothing")
	}
	useProductDocuments(t, fstest.MapFS{"persona.yaml": promptFile("persona", "nora", "You are {agent_name}.")})
	if stillObey, nora := mentions(); stillObey != 0 || nora == 0 {
		t.Errorf("under a product: %d mentions of Obey Voice, %d of the product", stillObey, nora)
	}
	// A product with no documents of its own is still named.
	if err := SetProductDocuments("Juno", nil); err != nil {
		t.Fatal(err)
	}
	if def, err := Default(KindPersona); err != nil || !strings.Contains(def.Assemble(), "the voice of Juno") {
		t.Errorf("the default persona under a product with no cast = %v, %v", def, err)
	}
	// Obey Voice by its own name is Obey Voice: nothing is rewritten.
	if err := SetProductDocuments("Obey Voice", nil); err != nil {
		t.Fatal(err)
	}
	if again, _ := mentions(); again != obey {
		t.Errorf("Obey Voice's own documents changed: %d mentions, were %d", again, obey)
	}
}
