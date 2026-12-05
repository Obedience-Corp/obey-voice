package tui

import (
	"strings"
	"testing"
)

// The chat-only contract (send-code-blocks-and-paths-20261204-223706): a
// fenced block is displayed content. The bubble keeps the fences for copy
// fidelity, dims the markers, and paints the body so it reads as a block
// apart from the spoken caption around it.
func TestRenderAgentTurnFencesCodeAsItsOwnBlock(t *testing.T) {
	workerTestColors(t)
	view := renderAgentTurn("Santa", "Here is the fix.\n```go\nfmt.Println(apiKey)\n```\nDone.")
	for _, want := range []string{
		"Here is the fix.",
		"Done.",
		codeFenceStyle.Render("```go"),
		codeFenceStyle.Render("```"),
		codeBlockStyle.Render("fmt.Println(apiKey)"),
	} {
		if !strings.Contains(view, want) {
			t.Errorf("bubble missing %q:\n%q", want, view)
		}
	}
	if !strings.Contains(view, "● Santa") {
		t.Errorf("agent header missing:\n%s", view)
	}
	if strings.Contains(view, codeBlockStyle.Render("Here is the fix.")) {
		t.Errorf("prose painted as code:\n%q", view)
	}
}

// The live bubble paints whatever has streamed so far: a fence the model has
// not closed yet is still a code region, and the tail styles the moment its
// markers arrive.
func TestRenderAgentBubbleStreamsOpenFenceAsCode(t *testing.T) {
	workerTestColors(t)
	view := renderAgentBubble("Santa", "", "Sure.\n```go\nfmt.Println(", false)
	if !strings.Contains(view, codeBlockStyle.Render("fmt.Println(")) {
		t.Errorf("open fence body not painted as code:\n%q", view)
	}
	if !strings.Contains(view, codeFenceStyle.Render("```go")) {
		t.Errorf("open fence marker not dimmed:\n%q", view)
	}
}

// The transcript wraps the painted bubble before the viewport shows it; the
// code styling has to survive that wrap.
func TestTranscriptKeepsCodeBlockPaintAfterWrap(t *testing.T) {
	workerTestColors(t)
	m := sizedConversation(t, 80, 24)
	m.appendTranscript(renderAgentTurn("Santa", "```go\nfmt.Println(apiKey)\n```"))
	if view := m.View(); !strings.Contains(view, codeBlockStyle.Render("fmt.Println(apiKey)")) {
		t.Errorf("transcript lost the code paint:\n%q", view)
	}
}

// A reply without fences must paint exactly as it did before block rendering:
// no code styling leaks into an ordinary answer.
func TestRenderAgentBodyLeavesPlainRepliesAlone(t *testing.T) {
	workerTestColors(t)
	plain := "Sure thing. It is done."
	if got, want := renderAgentBody(plain), renderAgentMentions(plain); got != want {
		t.Errorf("plain reply changed:\ngot  %q\nwant %q", got, want)
	}
	styled := codeBlockStyle.Render("done")
	if styled == "done" {
		t.Skip("test requires terminal colors")
	}
	if view := renderAgentTurn("Santa", plain); strings.Contains(view, styled) {
		t.Errorf("plain reply painted as code:\n%q", view)
	}
}
