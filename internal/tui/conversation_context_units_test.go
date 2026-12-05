package tui

import "testing"

func TestContextTokensNamesMillions(t *testing.T) {
	for n, want := range map[int]string{
		999:     "999",
		3100:    "3.1k",
		32768:   "32k",
		262144:  "256k",
		1048576: "1M",
		2097152: "2M",
		1200000: "1.2M",
	} {
		if got := contextTokens(n); got != want {
			t.Errorf("contextTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestContextPercentShowsAnyUse(t *testing.T) {
	for _, c := range []struct {
		used, window int
		want         string
	}{{0, 1048576, "0%"}, {3600, 1048576, "<1%"}, {8000, 1048576, "1%"}, {16384, 32768, "50%"}} {
		if got := contextPercent(c.used, c.window); got != c.want {
			t.Errorf("contextPercent(%d, %d) = %q, want %q", c.used, c.window, got, c.want)
		}
	}
}
