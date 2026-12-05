package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/textclean"
)

// renderUserTurn and renderAgentTurn paint finalized turns (ResponseReady and
// session replay). Live streaming uses renderAgentBubble so think and speakable
// stay on separate accumulators.
func renderUserTurn(text string) string {
	return renderUserBubble("You", text)
}

func renderUserBubble(name, text string) string {
	body := userStyle.Render("› "+name) + "\n" + normalStyle.Render(text)
	return userBubbleStyle.Render(body)
}

func renderAgentTurn(name, text string) string {
	return renderAgentTurnAtWidth(name, text, 0)
}

func renderAgentTurnAtWidth(name, text string, width int) string {
	think, spoken := textclean.SplitThink(text)
	showThink := think != ""
	// Tag-only leftover on ResponseReady / session replay: both halves empty
	// means the stored text is think markup with no inner body. Paint the dim
	// state rather than the raw tags. Live frames no longer call this function.
	if !showThink && spoken == "" && strings.TrimSpace(text) != "" {
		showThink = true
	}
	if width > 0 {
		think = ansi.Wrap(think, width, "")
		spoken = ansi.Wrap(spoken, width, "")
	}
	return renderAgentBubble(name, think, spoken, showThink)
}

func renderAgentBubble(name, think, spoken string, showThink bool) string {
	var b strings.Builder
	b.WriteString(agentStyle.Render("● " + name))
	if showThink {
		b.WriteByte('\n')
		b.WriteString(thinkLabelStyle.Render("thinking"))
		if think != "" {
			b.WriteByte('\n')
			b.WriteString(thinkBodyStyle.Render(think))
		}
	}
	if spoken != "" {
		b.WriteByte('\n')
		b.WriteString(renderAgentBody(spoken))
	}
	return agentBubbleStyle.Render(b.String())
}

// renderAgentBody paints the spoken half of an agent bubble. Prose keeps the
// mention highlighting it always had; a fenced block becomes its own region —
// markers dimmed, body painted — so the code and paths the voice gate holds
// out of speech still reach the user as content to read and copy
// (send-code-blocks-and-paths-20261204-223706). The fence rules mirror
// voiceGate: an odd count of ``` on a line opens or closes a region, an even
// count is an inline span. The fence text itself is kept, so what the user
// selects still matches what the model wrote.
func renderAgentBody(spoken string) string {
	if !strings.Contains(spoken, "```") {
		return renderAgentMentions(spoken)
	}
	lines := strings.Split(spoken, "\n")
	out := make([]string, 0, len(lines))
	prose := make([]string, 0, len(lines))
	flushProse := func() {
		if len(prose) > 0 {
			out = append(out, renderAgentMentions(strings.Join(prose, "\n")))
			prose = prose[:0]
		}
	}
	inFence := false
	for _, line := range lines {
		if markers := strings.Count(line, "```"); markers > 0 {
			flushProse()
			if markers%2 == 1 {
				inFence = !inFence
				out = append(out, codeFenceStyle.Render(line))
				continue
			}
			out = append(out, codeBlockStyle.Render(line))
			continue
		}
		if inFence {
			out = append(out, codeBlockStyle.Render(line))
			continue
		}
		prose = append(prose, line)
	}
	flushProse()
	return strings.Join(out, "\n")
}

func renderAgentMentions(text string) string {
	var b strings.Builder
	last := 0
	for _, mention := range textclean.AgentMentions(text) {
		b.WriteString(text[last:mention.Start])
		b.WriteString(placeholderKnownStyle.Render(text[mention.Start:mention.End]))
		last = mention.End
	}
	b.WriteString(text[last:])
	return normalStyle.Render(b.String())
}
