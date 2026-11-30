package config

import (
	"strings"
	"testing"
)

// A product's colours are hex, are stored one way, and a misspelt one is
// refused when the product is set, not when a screen first paints.
func TestProductPaletteIsCheckedWhenTheProductIsSet(t *testing.T) {
	p, err := Product{Name: "Nora", Slug: "nora", Palette: Palette{Accent: " #FB7185 ", Dim: "#8f8794"}}.normalized()
	if err != nil {
		t.Fatal(err)
	}
	if p.Palette.Accent != "#fb7185" || p.Palette.Dim != "#8f8794" || p.Palette.User != "" {
		t.Fatalf("palette = %+v", p.Palette)
	}
	if p.Palette.IsZero() || !(Palette{}).IsZero() {
		t.Fatal("IsZero does not tell a palette from none")
	}
	for _, bad := range []string{"rose", "#fb718", "fb7185", "#fb7185ff", "205"} {
		_, err := Product{Name: "Nora", Slug: "nora", Palette: Palette{Hearing: bad}}.normalized()
		if err == nil || !strings.Contains(err.Error(), "Hearing") || !strings.Contains(err.Error(), bad) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	if !CurrentProduct().Palette.IsZero() {
		t.Error("Obey Voice has a palette")
	}
}
