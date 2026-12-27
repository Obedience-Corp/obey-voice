package sentence

import (
	"errors"
	"math"
	"os"
	"testing"
)

func TestEmbedWithoutTheModelSaysSo(t *testing.T) {
	t.Parallel()
	if _, err := New(t.TempDir()).Embed(t.Context(), []string{"hello"}); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("error = %v", err)
	}
}

func TestMeanHasLengthOne(t *testing.T) {
	t.Parallel()
	got := mean([]float32{3, 0, 3, 8}, 2)
	if math.Abs(float64(got[0])-0.6) > 1e-6 || math.Abs(float64(got[1])-0.8) > 1e-6 {
		t.Fatalf("mean = %v", got)
	}
}

func TestSimilarTextsLieClose(t *testing.T) {
	dir := os.Getenv("OBEY_VOICE_TEST_SENTENCE_MODEL")
	if dir == "" {
		t.Skip("set OBEY_VOICE_TEST_SENTENCE_MODEL to the folder with the model")
	}
	m := New(dir)
	defer m.Close()
	v, err := m.Embed(t.Context(), []string{"turn off the lamp in the kitchen", "home-lights: control the lights at home", "pdf: read and create PDF files"})
	if err != nil {
		t.Fatal(err)
	}
	dot := func(a, b []float32) (sum float64) {
		for i := range a {
			sum += float64(a[i]) * float64(b[i])
		}
		return sum
	}
	if near, far := dot(v[0], v[1]), dot(v[0], v[2]); near < 0.4 || far > 0.2 {
		t.Fatalf("lights %.2f, pdf %.2f", near, far)
	}
}

func BenchmarkEmbed(b *testing.B) {
	dir := os.Getenv("OBEY_VOICE_TEST_SENTENCE_MODEL")
	if dir == "" {
		b.Skip("set OBEY_VOICE_TEST_SENTENCE_MODEL to the folder with the model")
	}
	m := New(dir)
	defer m.Close()
	for b.Loop() {
		if _, err := m.Embed(b.Context(), []string{"turn off the lamp in the kitchen"}); err != nil {
			b.Fatal(err)
		}
	}
}
