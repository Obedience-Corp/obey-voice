package brain

import (
	"slices"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/ollama/ollama/api"
)

func streamReply(t *testing.T, h *steerHarness, input string, opts StreamOptions) {
	t.Helper()
	stream, err := h.o.ThinkStream(t.Context(), input, opts)
	if err != nil {
		t.Fatal(err)
	}
	for range stream.Chunks {
	}
	if result := <-stream.Done; result.Err != nil {
		t.Fatal(result.Err)
	}
}

func replyHarness(t *testing.T, reply steerReply) (*steerHarness, StreamOptions) {
	h := newSteerHarness(t, &config.Config{AgentName: "Obey", MaxHistory: 100, OllamaNumCtx: 32768}, reply)
	opts := h.opts()
	opts.Control, opts.ReplyControl = nil, h.ctl
	opts.ToolsEnabled = true
	return h, opts
}

func TestReplyTakesACorrectionBetweenToolCalls(t *testing.T) {
	h, opts := replyHarness(t, func(_ *steerHarness, n int, _ api.ChatRequest) (api.ChatResponse, int) {
		if n == 1 {
			return toolResponse([]api.ToolCall{readCallID("call-a", "a.txt"), readCallID("call-b", "b.txt")}), 0
		}
		return answerResponse("Read only the first file."), 0
	})
	opts.OnToolEnd = h.steerOnce("Only the first file.")
	streamReply(t, h, "Read both files.", opts)

	reqs := h.requests()
	if len(reqs) != 2 || len(h.started) != 1 {
		t.Fatalf("requests=%d started=%q", len(reqs), h.started)
	}
	var results []api.Message
	for _, m := range reqs[1].Messages {
		if m.Role == "tool" {
			results = append(results, m)
		}
	}
	if len(results) != 2 || results[1].Content != ToolNotRunCorrection {
		t.Fatalf("results=%+v", results)
	}
	if countText(reqs[1], "Only the first file.") != 1 {
		t.Fatalf("user turns=%q", userTexts(reqs[1]))
	}
	if got := finalStates(h.dispositions()); got[1].State != CorrectionIncluded {
		t.Fatalf("dispositions=%+v", h.dispositions())
	}
}

func TestReplyAskedToReportStopsUsingTools(t *testing.T) {
	h, opts := replyHarness(t, func(_ *steerHarness, n int, _ api.ChatRequest) (api.ChatResponse, int) {
		if n == 1 {
			return toolResponse([]api.ToolCall{readCallID("call-a", "a.txt"), readCallID("call-b", "b.txt")}), 0
		}
		return answerResponse("Read one file so far."), 0
	})
	opts.OnToolEnd = func(ToolResult) { h.ctl.Report(func() string { return "" }) }
	streamReply(t, h, "Read both files.", opts)

	reqs := h.requests()
	if len(reqs) != 2 || len(reqs[1].Tools) != 0 || len(h.started) != 1 {
		t.Fatalf("requests=%d tools=%d started=%q", len(reqs), len(reqs[len(reqs)-1].Tools), h.started)
	}
	if users := userTexts(reqs[1]); !slices.Contains(users, toolReportAnswerInstruction) {
		t.Fatalf("user turns=%q", users)
	}
}

func TestReplyAnswersAgainForACorrectionThatArrivedWithItsAnswer(t *testing.T) {
	h, opts := replyHarness(t, func(h *steerHarness, n int, _ api.ChatRequest) (api.ChatResponse, int) {
		if n == 1 {
			h.ctl.Steer("In French.")
			return answerResponse("It is done."), 0
		}
		return answerResponse("C'est fait."), 0
	})
	streamReply(t, h, "Finish up.", opts)

	if reqs := h.requests(); len(reqs) != 2 || countText(reqs[1], "In French.") != 1 {
		t.Fatalf("requests=%d", len(reqs))
	}
	if c := h.ctl.Steer("Too late."); c.State != CorrectionRefused {
		t.Fatalf("correction after the answer: %+v", c)
	}
}
