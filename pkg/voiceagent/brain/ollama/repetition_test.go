package ollama

import (
	"strings"
	"testing"
)

func TestReplyPrefixGateWhitespaceAndChunks(t *testing.T) {
	const gardenReply = "Keep the blue flowers by the garden path."
	for _, size := range []int{1, 7, 1024} {
		g := replyPrefixGate{prior: NormalizeReplyPrefix(gardenReply)}
		reply := strings.ReplaceAll(gardenReply, " ", "\n  ") + " New details."
		for offset := 0; offset < len(reply); offset += size {
			if text := g.feed(reply[offset:min(offset+size, len(reply))]); text != "" {
				t.Fatalf("size=%d leaked %q", size, text)
			}
		}
		if !g.repeat || g.release() != reply {
			t.Fatalf("size=%d failed to preserve whole reply", size)
		}
	}
}

func TestRestatementSkip(t *testing.T) {
	const already = "The test run finished."
	tests := []struct {
		soFar string
		skip  bool
	}{
		{"", false},
		{"The test", true},
		{"The test run finished.", true},
		{"The test run finished. And then this.", false},
		{"Something else entirely.", false},
	}
	for _, tt := range tests {
		if got := restatementSkip(already, tt.soFar); got != tt.skip {
			t.Errorf("restatementSkip(%q, %q) = %v, want %v", already, tt.soFar, got, tt.skip)
		}
	}
	if restatementSkip("", "hello") {
		t.Error("empty already must not skip; that is the first iteration")
	}
	if !restatementSkip(already, "<think>plan a greeting</think>"+already) {
		t.Error("tagged restatement of the same reply must skip")
	}
}

func TestReplyCoreDropsAGreeting(t *testing.T) {
	for in, want := range map[string]string{
		"Hey Lance,  the pond\nis deep.":  "the pond is deep.",
		"Hello there! The pond is deep.":  "The pond is deep.",
		"hi — the pond is deep.":          "the pond is deep.",
		"Hey Lance.":                      "",
		"Hidden ponds, mostly.":           "Hidden ponds, mostly.",
		"Hey that pond is deep, careful.": "Hey that pond is deep, careful.",
		"The pond, hey, is deep.":         "The pond, hey, is deep.",
	} {
		if got := ReplyCore(in); got != want {
			t.Errorf("ReplyCore(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReplyPrefixGateGreeting(t *testing.T) {
	const pond = "The pond by the garden path is deep."
	for _, size := range []int{1, 5, 1024} {
		send := func(reply string) (string, *replyPrefixGate) {
			g := &replyPrefixGate{prior: pond}
			var sent strings.Builder
			for offset := 0; offset < len(reply); offset += size {
				sent.WriteString(g.feed(reply[offset:min(offset+size, len(reply))]))
			}
			return sent.String(), g
		}
		if sent, g := send("Hey Lance, " + pond); sent != "" || !g.repeat || g.matched != pond {
			t.Errorf("size=%d: sent %q, repeat %v, matched %q", size, sent, g.repeat, g.matched)
		}
		// A greeting with something new after it streams whole.
		for _, fresh := range []string{"Hey Lance, a bench would fit there.", "Hey you over by the gate", "Heron ponds are shallow."} {
			if sent, g := send(fresh); sent != fresh || g.repeat {
				t.Errorf("size=%d: sent %q of %q, repeat %v", size, sent, fresh, g.repeat)
			}
		}
	}
}
