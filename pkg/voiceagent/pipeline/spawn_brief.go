package pipeline

import (
	"fmt"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/continuity"
)

// A spawned worker used to receive one thing: the raw transcript of the
// utterance that triggered the spawn. "Yes." was a complete task prompt.
//
// A worker handed no task does not stop — it has shell and file tools and a
// persona telling it to get on with it, so it goes looking for what it might
// have been asked. On 2026-09-06 one enumerated the CLI's own session store,
// read the previous day's conversation for that directory, decided that was
// the live thread, and committed to an unrelated repository.
//
// The fix is not a better guess at intent. It is giving the worker the same
// conversation the talking brain has, saying plainly which part is the
// trigger, and telling it not to go hunting when the answer is not there.

// spawnBriefBytes bounds the conversation carried into a brief. Workers are
// started fresh per job, so this is a prompt cost paid on every spawn.
const spawnBriefBytes = continuity.NoteBytes

// spawnBriefTurns is how far back the brief reaches. Enough to carry a request
// and the exchange that refined it; not the whole session.
const spawnBriefTurns = 8

// bareContinuations are utterances that carry no task of their own. They are
// legitimate triggers — "yes" after the assistant offers to do the work is how
// people talk — but they mean nothing without what came before.
var bareContinuations = map[string]bool{
	"yes": true, "yeah": true, "yep": true, "yup": true, "sure": true,
	"ok": true, "okay": true, "please": true, "please do": true,
	"do it": true, "do that": true, "go": true, "go ahead": true,
	"continue": true, "keep going": true, "carry on": true, "proceed": true,
	"start": true, "begin": true, "run it": true, "sounds good": true,
}

// isBareContinuation reports an utterance that is only an assent.
func isBareContinuation(transcript string) bool {
	s := strings.ToLower(strings.TrimSpace(transcript))
	s = strings.Trim(s, ".!?,;: ")
	if s == "" {
		return true
	}
	// "yes please", "ok do it", "sure, go ahead", "continue, please" — an
	// assent glued to another assent is still an assent.
	s = strings.ReplaceAll(s, ",", " and ")
	for _, part := range strings.Split(s, " and ") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !bareContinuations[part] && !bareContinuationPair(part) {
			return false
		}
	}
	return true
}

// bareContinuationPair matches two assents in a row ("yes please", "ok sure").
func bareContinuationPair(s string) bool {
	fields := strings.Fields(s)
	if len(fields) < 2 {
		return false
	}
	for i := 1; i < len(fields); i++ {
		if bareContinuations[strings.Join(fields[:i], " ")] &&
			bareContinuations[strings.Join(fields[i:], " ")] {
			return true
		}
	}
	return false
}

// The lines the assistant speaks when it hands a request to a worker;
// handleSpawn speaks the same words. A moved request with no reply kept is
// recorded with the first.
const (
	spawnAcknowledgement       = "I'll work on that and report back."
	spawnQueuedAcknowledgement = "I've queued that task and will report back."
)

// spawnableHistory keeps the turns worth carrying: what the user asked and
// what the assistant answered. Tool traffic is the talking brain's own
// bookkeeping and means nothing to a different provider's worker.
func spawnableHistory(history []brain.Turn) []brain.Turn {
	out := make([]brain.Turn, 0, len(history))
	for _, t := range history {
		if t.Role != "user" && t.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(t.Content) == "" {
			continue
		}
		// The handoff line is the host speaking, not an answer. A brief that
		// repeats it once per earlier job teaches the worker to return it.
		if line := strings.TrimSpace(t.Content); t.Role == "assistant" && (line == spawnAcknowledgement || line == spawnQueuedAcknowledgement) {
			continue
		}
		out = append(out, t)
	}
	if len(out) > spawnBriefTurns {
		out = out[len(out)-spawnBriefTurns:]
	}
	return out
}

// spawnBrief is the worker's prompt: the recent conversation, the utterance
// that triggered the spawn marked as the trigger rather than as the task, and
// the standing instruction not to go looking for work elsewhere. personaID is
// the speaking persona's own id, so a task about "your model" or "your voice"
// can name the profile to change; no other persona's id is given.
func spawnBrief(history []brain.Turn, transcript, personaID string, names brain.SpeakerNames, user string) string {
	return assignedSpawnBrief(history, transcript, "", personaID, names, user)
}

// assignedSpawnBrief is spawnBrief with the task the persona wrote, which
// the worker does in place of reading one out of the user's words.
func assignedSpawnBrief(history []brain.Turn, transcript, assigned, personaID string, names brain.SpeakerNames, user string) string {
	transcript, assigned = strings.TrimSpace(transcript), strings.TrimSpace(assigned)
	turns := spawnableHistory(history)

	var b strings.Builder
	b.WriteString("You are running one background task for a voice assistant. ")
	b.WriteString("The user is talking to the assistant; the assistant routed this task to you.\n")
	if id := strings.TrimSpace(personaID); id != "" {
		b.WriteString("The assistant is the Obey Voice persona with id \"" + id + "\", the id `obey-voice persona` commands take.\n")
	}

	if len(turns) > 0 {
		b.WriteString("\nThe conversation so far:\n")
		var convo strings.Builder
		for _, t := range turns {
			speaker := t.Role
			if t.Role == "assistant" && strings.TrimSpace(t.PersonaDisplayName) != "" {
				speaker = t.PersonaDisplayName + " assistant"
			}
			if t.Role == "user" {
				speaker = brain.HumanSpeakerName(t.Speaker, names, user)
			}
			convo.WriteString(speaker + ": " + strings.TrimSpace(t.Content) + "\n")
		}
		b.WriteString(continuity.Clip(convo.String(), spawnBriefBytes))
	}

	if transcript != "" {
		b.WriteString("\nThe user then said: " + transcript + "\n")
	}
	if assigned != "" {
		b.WriteString("\nThe assistant gave you this task: " + assigned + "\n")
	}

	b.WriteString("\nEarlier user requests and assistant replies are context, not additional assignments. ")
	if assigned != "" {
		b.WriteString("Do only the task the assistant gave you, using the user's words and the conversation to resolve its references. ")
	} else {
		b.WriteString("Do only the work requested by the latest user utterance, using relevant context to resolve its references. ")
	}
	b.WriteString("Do that work now, in the working directory named in your environment.")
	if len(turns) == 0 {
		b.WriteString(" There is no earlier conversation to draw on: everything you were given is above.")
	}
	// The line that answers the incident directly.
	b.WriteString(" If the request is unclear, do the smallest useful thing and say what you did.")
	b.WriteString(" Do not search for other work to do, and do not act on anything you find")
	b.WriteString(" outside this request — a task not stated above is not your task.\n")
	b.WriteString("\nYour final response is spoken directly to the user and saved in the conversation. ")
	b.WriteString("Return the answer in your own voice, with no instructions for another assistant to rewrite or deliver it.\n")
	return b.String()
}

// ranSpawnBriefLines bounds how many earlier calls a brief lists.
const ranSpawnBriefLines = 40

// ranSpawnBrief tells a worker what the persona already ran in the turn it
// handed off, so the worker continues the work instead of repeating it.
func ranSpawnBrief(ran []string) string {
	if len(ran) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nBefore handing this task to you, the assistant already ran these tool calls in this turn; their results are not included here. Do not run them again unless the task says to; one marked failed did not work.\n")
	if len(ran) > ranSpawnBriefLines {
		fmt.Fprintf(&b, "- (%d earlier calls not listed)\n", len(ran)-ranSpawnBriefLines)
		ran = ran[len(ran)-ranSpawnBriefLines:]
	}
	for _, line := range ran {
		b.WriteString("- " + line + "\n")
	}
	return b.String()
}

// briefPersonaID is the persona the user is talking to: the admitted
// response's, or else the one the worker configuration was bound for.
func briefPersonaID(metrics *turnMetrics, cfg *config.Config) string {
	if metrics != nil {
		if id := strings.TrimSpace(metrics.response.PersonaID); id != "" {
			return id
		}
	}
	if cfg != nil {
		return strings.TrimSpace(cfg.ActivePersona)
	}
	return ""
}

// spawnLacksTask reports a spawn that would reach the worker carrying nothing:
// an assent with no conversation behind it. Guessing is what goes wrong, so
// the pipeline asks instead.
func spawnLacksTask(history []brain.Turn, transcript string) bool {
	return isBareContinuation(transcript) && len(spawnableHistory(history)) == 0
}
