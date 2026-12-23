package tui

import "strings"

// spacedDigits is six digits as both screens say them.
func spacedDigits(digits string) string {
	if len(digits) != 6 {
		return digits
	}
	return digits[:3] + " " + digits[3:]
}

var digitShapes = [10][3]string{
	{"█▀█", "█ █", "▀▀▀"}, {" ▀█", "  █", "  ▀"}, {"▀▀█", "█▀▀", "▀▀▀"}, {"▀▀█", " ▀█", "▀▀▀"}, {"█ █", "▀▀█", "  ▀"},
	{"█▀▀", "▀▀█", "▀▀▀"}, {"█▀▀", "█▀█", "▀▀▀"}, {"▀▀█", "  █", "  ▀"}, {"█▀█", "█▀█", "▀▀▀"}, {"█▀█", "▀▀█", "▀▀▀"},
}

// largeDigits is three lines of text, 26 columns wide.
func largeDigits(digits string) []string {
	var lines [3]strings.Builder
	for i, r := range digits {
		if r < '0' || r > '9' {
			return []string{spacedDigits(digits)}
		}
		for line := range lines {
			if i > 0 {
				lines[line].WriteString(strings.Repeat(" ", 1+2*(1-min(i%3, 1))))
			}
			lines[line].WriteString(digitShapes[r-'0'][line])
		}
	}
	return []string{lines[0].String(), lines[1].String(), lines[2].String()}
}

// digitRows shows them as large as the screen has room for.
func digitRows(digits string, width, height int) []setupRow {
	art := []string{spacedDigits(digits)}
	if width >= 40 && height >= 20 {
		art = append(largeDigits(digits), "")
	}
	return []setupRow{{}, {art: art, mark: selectedStyle}}
}
