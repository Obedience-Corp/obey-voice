package brain

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/ollama/ollama/api"
)

const toolTimeAnswerInstruction = "The time budget for this job is nearly used. No more tools are available. Answer now using the results already collected. State what was completed, what remains, and any concrete blocker. Do not claim unfinished work succeeded, promise to answer later, or describe tool-loop reasoning."

const toolRepeatAnswerInstruction = "The same tool calls kept returning the same results without progress. No more tools are available. Answer now using the results already collected. State what was completed, what remains, and the concrete blocker that stopped progress. Do not claim unfinished work succeeded, promise to answer later, or describe tool-loop reasoning."

const toolSameCallAnswerInstruction = "The same tool call was made again and again with nothing else tried in between, and it has not worked. No more tools are available. Answer now using the results already collected. State what was completed, what remains, and the concrete blocker that stopped progress. Do not claim unfinished work succeeded, promise to answer later, or describe tool-loop reasoning."

const toolContextAnswerInstruction = "The context for this turn is nearly full. No more tools are available. Answer the user's request now using the results already collected. State what was completed, what remains, and any concrete blocker. Do not claim unfinished work succeeded, promise to answer later, or describe tool-loop reasoning."

const toolTimerAnswerInstruction = "That is as many timer calls as one turn may make. No more tools are available. Tell the user briefly which timers were set or changed and which were not, from the results above."

const toolReportAnswerInstruction = "The user asked for a report on this job. No more tools are available. Stop here and say what is done, what is not, and where anything you made is. Do not claim unfinished work succeeded, promise to answer later, or describe tool-loop reasoning."

const (
	maxRepeatedToolRounds = 3
	repeatWindowRounds    = 12
	// maxSameCallRounds is how many rounds in a row a live turn may make
	// exactly the same calls, whatever they return. A command whose output
	// carries the time, or the name of a new log file, never returns the
	// same result twice, so the guard above cannot see it repeat: a live
	// turn once ran one failing command 73 times in a row that way. In the
	// conversations that turn was found among, no other went past four.
	maxSameCallRounds = 5
)

const (
	stopRequests = "request limit reached"
	stopTime     = "worker time budget nearly used"
	stopRepeat   = "the same tool call kept returning the same result"
	stopSameCall = "the same tool call was made again and again"
	stopReport   = "a report was requested"
	stopContext  = "the context for this turn is nearly full"
	stopTimers   = "the turn made as many timer calls as it may"
)

// workerTimeReserve is how much of a deadline a worker keeps for its final
// answer, never more than half of it. It is a variable so tests need not wait
// out the real reserve.
var workerTimeReserve = func(total time.Duration) time.Duration {
	return min(max(total/10, 15*time.Second), time.Minute, total/2)
}

// workerAnswerMargin is how long before the deadline a worker's final request
// is cut off, so the worker can report the cut before the job is stopped. It
// is a variable so tests can use short deadlines.
var workerAnswerMargin = func(total time.Duration) time.Duration {
	return min(time.Second, total/20)
}

// ErrWorkerOutOfTime means a worker's final answer was cut off at its deadline.
var ErrWorkerOutOfTime = errors.New("worker ran out of time before it could write its answer")

// WorkerOutOfTimeError carries any answer text received before the cut. It
// also matches context.DeadlineExceeded so hosts still classify it as a limit.
type WorkerOutOfTimeError struct{ Partial string }

func (e *WorkerOutOfTimeError) Error() string {
	if e.Partial == "" {
		return ErrWorkerOutOfTime.Error()
	}
	return ErrWorkerOutOfTime.Error() + "; partial answer: " + e.Partial
}

func (e *WorkerOutOfTimeError) Unwrap() []error {
	return []error{ErrWorkerOutOfTime, context.DeadlineExceeded}
}

// toolRounds decides when a turn's tool loop must stop and answer. A turn runs
// until the work is done, bounded by the no-progress guard, and on a live turn
// by its context window; a worker also by its deadline and request budget.
type toolRounds struct {
	worker      bool
	start       time.Time
	budget      *WorkerBudget
	instruction string
	stop        string
	// forced is why a worker's final round was imposed; empty otherwise.
	forced ForcedAnswer
	recent []string
	stale  int
	// lastCalls is the previous round's calls, and again how many rounds
	// in a row have made exactly those.
	lastCalls string
	again     int
	// reporting reports a job asked to stop using tools and answer.
	reporting func() bool
}

func newToolRounds(cfg *config.Config, opts StreamOptions) *toolRounds {
	r := &toolRounds{
		worker: (cfg != nil && cfg.IsWorker) || opts.workerBudget() != nil,
		start:  time.Now(),
		budget: opts.workerBudget(),
	}
	for _, ctl := range []*WorkerControl{opts.Control, opts.ReplyControl} {
		if ctl != nil {
			r.reporting = ctl.reporting
		}
	}
	return r
}

// final reports whether round i is the tools-free answer round, and the
// instruction to append to it. Once a round is final, later rounds stay final.
// A limit due at the same round as a report is the reason given.
func (r *toolRounds) final(ctx context.Context, i int) (bool, string) {
	if r.instruction != "" {
		return true, r.instruction
	}
	if r.worker {
		r.instruction = r.limitInstruction(ctx, i)
	}
	if r.instruction == "" && r.reporting != nil && r.reporting() {
		r.instruction, r.stop, r.forced = toolReportAnswerInstruction, stopReport, ForcedByReport
	}
	return r.instruction != "", r.instruction
}

// contextFull makes the next request of a live turn its answer round, because
// another tool round no longer fits the context window. It reports whether it
// did; workers compact their context instead.
func (r *toolRounds) contextFull() bool {
	if r.worker || r.instruction != "" {
		return false
	}
	r.instruction, r.stop = toolContextAnswerInstruction, stopContext
	return true
}

// answerRoundTokens is the most an answer round's instruction adds to a
// request.
func answerRoundTokens() int {
	n := 0
	for _, instruction := range []string{toolContextAnswerInstruction, toolRepeatAnswerInstruction, toolSameCallAnswerInstruction} {
		n = max(n, estimateMessageTokens([]api.Message{{Role: "user", Content: instruction}}, nil))
	}
	return n
}

func (r *toolRounds) limitInstruction(ctx context.Context, i int) string {
	switch r.limitReached(ctx) {
	case ForcedByTime:
		r.stop, r.forced = stopTime, ForcedByTime
		return toolTimeAnswerInstruction
	case ForcedByRequests:
		r.stop, r.forced = stopRequests, ForcedByRequests
		return toolLimitAnswerInstruction
	}
	return ""
}

// limitReached reports a time or request limit that forces the next round to
// be the answer round, without changing any state.
func (r *toolRounds) limitReached(ctx context.Context) ForcedAnswer {
	return WorkerLimitDue(ctx, r.budget, r.start)
}

// limitAnswer reports a final round a time or request limit imposed, which a
// correction cannot change.
func (r *toolRounds) limitAnswer() bool {
	return r.forced == ForcedByTime || r.forced == ForcedByRequests
}

// redirect starts the repeat guard over when the user corrects the job, and
// lifts a final round the guard imposed: the repeated calls belonged to the
// task as it was. A time or request limit, or a report, is never lifted.
func (r *toolRounds) redirect() {
	if r.forced != "" && r.forced != ForcedByRepeat {
		return
	}
	r.instruction, r.forced, r.stop, r.recent, r.stale = "", "", "", nil, 0
	r.lastCalls, r.again = "", 0
}

// stopErr describes a final round that produced no usable answer.
func (r *toolRounds) stopErr(detail string) error {
	if r.stop == "" {
		return errors.New(detail)
	}
	return fmt.Errorf("%s: %s", r.stop, detail)
}

// answerContext bounds a worker's final request by its deadline.
func (r *toolRounds) answerContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, timed := WorkerDeadline(ctx)
	if !r.worker || !timed {
		return ctx, func() {}
	}
	return context.WithDeadline(ctx, deadline.Add(-workerAnswerMargin(deadline.Sub(r.start))))
}

// cutOff reports a final request that answerContext ended, or nil when the
// request failed for another reason.
func (r *toolRounds) cutOff(ctx, request context.Context, partial string) error {
	if ctx.Err() != nil || !errors.Is(request.Err(), context.DeadlineExceeded) {
		return nil
	}
	return &WorkerOutOfTimeError{Partial: strings.TrimSpace(cleanForVoice(partial))}
}

// observe records a completed round for the no-progress guard. results holds
// what each call returned, in call order. A turn must answer once a round has
// recurred with the same results and nothing new has happened in between. A
// recurring round separated by new work, such as a test rerun after each edit,
// is progress. A live turn's forced answer is an ordinary reply; only a
// worker's is reported as cut short.
//
// A live turn must also answer once it has made exactly the same calls
// maxSameCallRounds times in a row, whatever they returned. A worker may:
// waiting on something by asking again is part of a job.
func (r *toolRounds) observe(calls []api.ToolCall, results []string) {
	if made := canonicalToolCalls(calls); made == r.lastCalls {
		r.again++
	} else {
		r.lastCalls, r.again = made, 1
	}
	sig := roundSignature(calls, results)
	if slices.Contains(r.recent, sig) {
		r.stale++
	} else {
		r.stale = 0
	}
	r.recent = append(r.recent, sig)
	if len(r.recent) > repeatWindowRounds {
		r.recent = r.recent[1:]
	}
	stuck := r.stale >= maxRepeatedToolRounds-1 && count(r.recent, sig) >= maxRepeatedToolRounds
	// A report accepted while the round ran is the reason the job answers.
	if r.instruction == "" && stuck && (r.reporting == nil || !r.reporting()) {
		r.instruction, r.stop = toolRepeatAnswerInstruction, stopRepeat
		if r.worker {
			r.forced = ForcedByRepeat
		}
	}
	if r.instruction == "" && !r.worker && r.again >= maxSameCallRounds {
		r.instruction, r.stop = toolSameCallAnswerInstruction, stopSameCall
	}
}

// timersSpent makes the next request the answer round once a turn has made
// all the timer calls it may.
func (r *toolRounds) timersSpent() {
	if r.instruction == "" {
		r.instruction, r.stop = toolTimerAnswerInstruction, stopTimers
	}
}

func count(sigs []string, sig string) int {
	n := 0
	for _, s := range sigs {
		if s == sig {
			n++
		}
	}
	return n
}

// roundSignature hashes each call with its result so large results are not
// retained and call order does not matter.
func roundSignature(calls []api.ToolCall, results []string) string {
	parts := make([]string, len(calls))
	for i, c := range calls {
		var result string
		if i < len(results) {
			result = results[i]
		}
		sum := sha256.Sum256([]byte(result))
		parts[i] = canonicalToolCalls([]api.ToolCall{c}) + "\x02" + string(sum[:])
	}
	slices.Sort(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x01")))
	return string(sum[:])
}

// canonicalToolCalls encodes names and arguments so that argument key order
// and call order do not matter.
func canonicalToolCalls(calls []api.ToolCall) string {
	parts := make([]string, 0, len(calls))
	for _, c := range calls {
		var args any
		if raw, err := json.Marshal(c.Function.Arguments); err == nil {
			_ = json.Unmarshal(raw, &args)
		}
		canon, _ := json.Marshal(args)
		parts = append(parts, c.Function.Name+"\x00"+string(canon))
	}
	slices.Sort(parts)
	return strings.Join(parts, "\x01")
}

// ranWork reports a round that ran a tool other than the route decision,
// which with its reply is one response.
func ranWork(calls []api.ToolCall) bool {
	for _, c := range calls {
		if strings.TrimSpace(c.Function.Name) != "route" {
			return true
		}
	}
	return false
}
