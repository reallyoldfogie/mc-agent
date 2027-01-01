package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/require"
)

// progressNavigationExecutor adds models.SegmentProgressReporter and an
// executor-side recovery to navigationTestExecutor.
type progressNavigationExecutor struct {
	*navigationTestExecutor
	step int
}

func (executor *progressNavigationExecutor) SegmentNavigationProgress(id uint64) (int, int, bool) {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()
	if executor.status.ID != id || executor.active == nil {
		return 0, 0, false
	}
	return executor.step, len(executor.active.Steps), true
}

// recoverPath is a revision change with nothing queued: the executor
// replaced its running path itself.
func (executor *progressNavigationExecutor) recoverPath() {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()
	executor.status.Revision++
}

func waitForNavigationStats(t *testing.T, bot *agent, ready func(models.NavigationStatistics) bool) models.NavigationStatistics {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		stats := bot.NavigationStats()
		if ready(stats) {
			return stats
		}
		if time.Now().After(deadline) {
			t.Fatalf("navigation statistics never reached the expected state: %+v", stats)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNavigationStatsReportPhaseProgressAndRecoveries(t *testing.T) {
	bot, world, planner, base := newNavigationTest(t, true)
	world.extended.Store(true) // the whole route is known: one segment
	executor := &progressNavigationExecutor{navigationTestExecutor: base, step: 3}
	bot.moveExec = executor
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	goal := models.V3{X: 22, Y: 65, Z: 8}
	go func() { result <- bot.navigateSegments(ctx, planner, models.V3{X: 8, Y: 65, Z: 8}, goal) }()
	path := receiveNavigationPath(t, base.starts)

	stats := waitForNavigationStats(t, bot, func(stats models.NavigationStatistics) bool {
		return stats.Phase == "executing" && stats.SegmentSteps == len(path.Steps)
	})
	require.Equal(t, 3, stats.SegmentStep)
	require.Equal(t, uint64(1), stats.PlanCalls)
	require.Equal(t, uint64(1), stats.Segments)
	require.Zero(t, stats.PlanFailures)
	require.Zero(t, stats.Recoveries)
	require.Equal(t, stats.PlanningTime, stats.FirstPlanTime)

	executor.recoverPath()
	waitForNavigationStats(t, bot, func(stats models.NavigationStatistics) bool { return stats.Recoveries == 1 })

	base.advance()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("navigation did not complete")
	}
	stats = bot.NavigationStats()
	require.Equal(t, "done", stats.Phase)
	require.Equal(t, uint64(1), stats.Recoveries, "a handoff-free revision is a recovery, completion is not")
}

type failingNavigationPlanner struct{ err error }

func (planner failingNavigationPlanner) FindSegment(context.Context, models.V3, models.V3, int) (*models.PathSegment, error) {
	return nil, planner.err
}

func TestNavigationStatsRecordPlanFailures(t *testing.T) {
	bot, _, _, _ := newNavigationTest(t, true)
	planErr := errors.New("known destination: goal unreachable")
	err := bot.navigateSegments(context.Background(), failingNavigationPlanner{err: planErr}, models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 22, Y: 65, Z: 8})
	require.ErrorIs(t, err, planErr)
	stats := bot.NavigationStats()
	require.Equal(t, "done", stats.Phase)
	require.Equal(t, uint64(1), stats.PlanCalls)
	require.Equal(t, uint64(1), stats.PlanFailures)
	require.Equal(t, planErr.Error(), stats.LastPlanError)
	require.Zero(t, stats.Segments)
}

func TestNavigationStatsResetPerRequest(t *testing.T) {
	bot, _, _, _ := newNavigationTest(t, true)
	planErr := errors.New("first request failed")
	_ = bot.navigateSegments(context.Background(), failingNavigationPlanner{err: planErr}, models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 22, Y: 65, Z: 8})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = bot.navigateSegments(ctx, failingNavigationPlanner{err: planErr}, models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 22, Y: 65, Z: 8})
	stats := bot.NavigationStats()
	require.Zero(t, stats.PlanFailures, "a new request must not inherit the previous request's failures")
	require.Empty(t, stats.LastPlanError)
}
