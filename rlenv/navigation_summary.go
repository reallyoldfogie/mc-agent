package rlenv

import (
	"fmt"

	"github.com/reallyoldfogie/mc-agent/models"
)

// navigationStatsReporter is the agent's view of its latest MoveTo request
// (agent.NavigationStats).
type navigationStatsReporter interface {
	NavigationStats() models.NavigationStatistics
}

// navigationSummaryErrorLimit caps how much of the last plan error a log line
// carries.
const navigationSummaryErrorLimit = 160

// navigationSummary describes where a move action's navigation request is,
// for the step-timeout and action-error log lines: whether it is still
// planning or executing, how long planning took, how far through its segment
// the executor got and whether the executor had to recover. It is empty for
// other actions and for agents that don't report navigation statistics.
//
// Added 2027-01-01: goto subgoals that followed a mine helper into a dug pit
// sat through several 15 s StepTimeouts without moving, and nothing in the
// log said whether the time went into planning or execution.
func (e *Environment) navigationSummary(actionName string) string {
	if actionName != moveToActionName && actionName != moveToAndSneakActionName {
		return ""
	}
	reporter, ok := e.agent.(navigationStatsReporter)
	if !ok {
		return ""
	}
	stats := reporter.NavigationStats()
	if stats.Phase == "" && stats.PlanCalls == 0 {
		return ""
	}
	summary := fmt.Sprintf(" [nav phase=%s plans=%d first=%.2fs total=%.2fs failed=%d segments=%d step=%d/%d recoveries=%d boundary_waits=%d",
		stats.Phase, stats.PlanCalls, stats.FirstPlanTime.Seconds(), stats.PlanningTime.Seconds(), stats.PlanFailures,
		stats.Segments, stats.SegmentStep, stats.SegmentSteps, stats.Recoveries, stats.BoundaryWaits)
	if stats.LastPlanError != "" {
		lastError := stats.LastPlanError
		if len(lastError) > navigationSummaryErrorLimit {
			lastError = lastError[:navigationSummaryErrorLimit] + "..."
		}
		summary += fmt.Sprintf(" last_plan_error=%q", lastError)
	}
	return summary + "]"
}
