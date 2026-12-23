package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// setupRow is a line of a screen where everything there is to do is in one
// list: a heading, a line of text, or something to choose.
type setupRow struct {
	// key is set for what can be chosen. It stays the same while the rows
	// around it change, so that the cursor does too: a device turning up
	// must not put it under a key press meant for something else.
	key    string
	label  string
	value  string
	mark   lipgloss.Style
	hint   string // shown while chosen
	indent int
	input  *textinput.Model
	art    []string // lines that are not wrapped
}

func setupHeading(text string) setupRow { return setupRow{label: text, mark: headerStyle} }
func setupText(text string) setupRow {
	return setupRow{label: text, mark: dimStyle, indent: 1}
}

const (
	// setupLabel is the column of what is shown beside a label.
	setupLabel = 36
	setupMax   = 96
)

// moveSetup is the row the cursor is on after a key that moves it. From a row
// that has gone it goes to the last one, which only leaves the screen.
func moveSetup(rows []setupRow, at string, by int) string {
	var keys []string
	now := -1
	for _, row := range rows {
		if row.key == "" {
			continue
		}
		if row.key == at {
			now = len(keys)
		}
		keys = append(keys, row.key)
	}
	if len(keys) == 0 {
		return ""
	}
	if now < 0 {
		return keys[len(keys)-1]
	}
	return keys[min(max(now+by, 0), len(keys)-1)]
}

// setupStep is which way a key moves the cursor, 0 for any other key. A text
// field keeps the letters.
func setupStep(msg tea.KeyMsg, typing bool) int {
	switch msg.String() {
	case "up", "shift+tab":
		return -1
	case "down", "tab":
		return 1
	case "k":
		if !typing {
			return -1
		}
	case "j":
		if !typing {
			return 1
		}
	}
	return 0
}

// viewSetup draws the rows in what fits, with the chosen one in view.
func viewSetup(title string, rows []setupRow, at string, note string, noteErr bool, width, height int) string {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	room := min(width-1, setupMax)
	var lines []string
	first, last := 0, 0
	for _, row := range rows {
		from := len(lines)
		chosen := row.key != "" && row.key == at
		lines = append(lines, row.lines(chosen, room)...)
		if chosen {
			first, last = from, len(lines)
		}
	}

	head := []string{ansi.Truncate(headerStyle.Render("  "+title), width, "…")}
	if note != "" {
		style := statusStyle
		if noteErr {
			style = errorStyle
		}
		for _, line := range wrapWords(note, max(room-2, 8)) {
			head = append(head, "  "+style.Render(line))
		}
	}
	head = append(head, "")
	foot := dimStyle.Render(ansi.Truncate("  ↑/↓ move · enter choose · esc back", width, "…"))
	// Bubble Tea drops the top of what does not fit.
	visible := max(height-len(head)-2, 1)
	start := 0
	if len(lines) > visible {
		// Near the end of the list, all of the end.
		start = min(max(last-visible+1, 0), len(lines)-visible)
		if first < start {
			start = first
		}
		if last <= visible-1 {
			start = 0
		}
	}
	shown := append([]string(nil), lines[start:min(start+visible, len(lines))]...)
	if len(shown) > 2 {
		if start > 0 && first > start {
			shown[0] = dimStyle.Render("  ↑ more")
		}
		if start+visible < len(lines) && last < start+visible {
			shown[len(shown)-1] = dimStyle.Render("  ↓ more")
		}
	}
	return strings.Join(head, "\n") + "\n" + strings.Join(shown, "\n") + "\n\n" + foot
}

func (r setupRow) lines(chosen bool, room int) []string {
	pad := strings.Repeat("  ", r.indent+1)
	if r.art != nil {
		out := make([]string, len(r.art))
		for i, line := range r.art {
			out[i] = pad + r.mark.Render(ansi.Truncate(line, max(room-len(pad), 1), ""))
		}
		return out
	}
	if r.key == "" {
		if r.label == "" {
			return []string{""}
		}
		if r.value != "" {
			return []string{pad + dimStyle.Render(fmt.Sprintf("%-9s", r.label)) + r.mark.Render(ansi.Truncate(r.value, max(room-len(pad)-9, 1), "…"))}
		}
		var out []string
		for _, line := range wrapWords(r.label, max(room-len(pad), 8)) {
			out = append(out, pad+r.mark.Render(line))
		}
		if r.mark.GetBold() {
			out = append([]string{""}, out...)
		}
		return out
	}
	marker, style := "  ", normalStyle
	if chosen {
		marker, style = selectedStyle.Render("▸ "), selectedStyle
	}
	lead := "  " + strings.Repeat("  ", r.indent) + marker
	used := lipgloss.Width(lead)
	column := min(setupLabel, max(room*3/5, 12))
	label := r.label
	value := r.value
	if r.input != nil {
		column = 24
		value = r.input.View()
	} else if need := used + ansi.StringWidth(label) + 1; column < min(need, setupLabel) {
		// A narrow terminal keeps the words and gives up the column.
		column = max(column, min(need, room-ansi.StringWidth(value)))
	}
	line := lead
	if value == "" {
		line += style.Render(ansi.Truncate(label, max(room-used, 1), "…"))
	} else {
		label = ansi.Truncate(label, max(column-used-1, 1), "…")
		line += style.Render(label) + strings.Repeat(" ", max(column-used-ansi.StringWidth(label), 1))
		if r.input == nil {
			value = r.mark.Render(value)
		}
		line += ansi.Truncate(value, max(room-column, 1), "…")
	}
	out := []string{line}
	if chosen && r.hint != "" {
		inset := strings.Repeat(" ", used)
		for _, hint := range wrapWords(r.hint, max(room-used, 8)) {
			out = append(out, inset+dimStyle.Render(hint))
		}
	}
	return out
}

func setupOnOff(on bool) (string, lipgloss.Style) {
	if on {
		return "on ✓", statusStyle
	}
	return "off", dimStyle
}
