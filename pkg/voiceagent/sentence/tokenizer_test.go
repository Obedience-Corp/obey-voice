package sentence

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// The ids in testdata/tokens.json are from the model's own tokenizer.
func TestTokenizerSplitsLikeTheOneOfTheModel(t *testing.T) {
	dir := os.Getenv("OBEY_VOICE_TEST_SENTENCE_MODEL")
	if dir == "" {
		t.Skip("set OBEY_VOICE_TEST_SENTENCE_MODEL to the folder with the model")
	}
	raw, err := os.ReadFile("testdata/tokens.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text string  `json:"text"`
		IDs  []int64 `json:"ids"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	tokens, err := newTokenizer(dir + "/" + VocabFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := tokens.encode(c.Text); !slices.Equal(got, c.IDs) {
			t.Errorf("%q = %v, want %v", c.Text, got, c.IDs)
		}
	}
	if got := tokens.encode(strings.Repeat("next task ", 500)); len(got) != maxTokens || got[len(got)-1] != tokens.sep {
		t.Errorf("a long text gives %d ids", len(got))
	}
}

func TestWords(t *testing.T) {
	t.Parallel()
	got := words(" Café,\tdon't 東京\u200b x_y ")
	want := []string{"cafe", ",", "don", "'", "t", "東", "京", "x", "_", "y"}
	if !slices.Equal(got, want) {
		t.Fatalf("words = %q, want %q", got, want)
	}
}

func TestPiecesTakeTheLongestPart(t *testing.T) {
	t.Parallel()
	tokens := &tokenizer{unk: 9, ids: map[string]int64{"un": 1, "unit": 2, "##it": 3, "##s": 4, "##ed": 5}}
	for word, want := range map[string][]int64{"units": {2, 4}, "uned": {1, 5}, "xyz": {9}, "unitx": {9}} {
		if got := tokens.pieces(word); !slices.Equal(got, want) {
			t.Errorf("pieces(%q) = %v, want %v", word, got, want)
		}
	}
}
