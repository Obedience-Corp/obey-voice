package tui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// It replaces what is on the clipboard, so it runs only when asked for.
func TestWindowsClipboardPictureRoundTrip(t *testing.T) {
	if os.Getenv("OBEY_VOICE_TEST_CLIPBOARD") == "" {
		t.Skip("set OBEY_VOICE_TEST_CLIPBOARD=1 to use the real clipboard")
	}
	want := image.NewRGBA(image.Rect(0, 0, 5, 3))
	want.Set(4, 2, color.RGBA{R: 200, G: 30, B: 90, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, want); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "it's é $x.png")
	if err := os.WriteFile(path, encoded.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeImageClipboardOn(t.Context(), "windows", path, "png"); err != nil {
		t.Fatal(err)
	}
	data, err := readImageClipboard(t.Context(), "windows")
	if err != nil {
		t.Fatal(err)
	}
	got, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != want.Bounds() {
		t.Fatal(got.Bounds())
	}
	if r, g, b, _ := got.At(4, 2).RGBA(); r>>8 != 200 || g>>8 != 30 || b>>8 != 90 {
		t.Fatal(r>>8, g>>8, b>>8)
	}
}
