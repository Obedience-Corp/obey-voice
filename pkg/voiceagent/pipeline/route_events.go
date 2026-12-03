package pipeline

import (
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func (a *Agency) routeDecisionEvent(d RouteDecision, state, id, message string) events.RouteDecided {
	tier := string(d.Tier)
	if !tieredWorkers(a.currentConfig()) {
		tier = "legacy"
	}
	return events.RouteDecided{Scope: a.pipeline.ConversationScope(), Kind: string(d.Kind), Tier: tier, ReasonCode: d.ReasonCode, State: state, JobID: id, Task: strings.TrimSpace(d.Transcript), Message: message}
}

// emitRouteDecision publishes the decision and records it on the turn, so the
// turn's metrics and its saved host line say whether a job started.
func (a *Agency) emitRouteDecision(metrics *turnMetrics, d RouteDecision, state, id, message string) {
	event := a.routeDecisionEvent(d, state, id, message)
	event.Source = d.Source
	if metrics != nil {
		event.ResponseID = metrics.response.ResponseID
		metrics.routeTaken = &events.TurnRoute{Kind: event.Kind, Source: d.Source, State: state, JobID: id}
	}
	a.pipeline.emit(event)
}
