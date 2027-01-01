package rlenv_test

import (
	"bytes"
	"context"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	"github.com/stretchr/testify/require"
)

// navigationStatsAgent is a fakeAgent that reports navigation statistics the
// way agent.NavigationStats does.
type navigationStatsAgent struct {
	*fakeAgent
	stats models.NavigationStatistics
}

func (agent *navigationStatsAgent) NavigationStats() models.NavigationStatistics { return agent.stats }

type lockedLogBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (buffer *lockedLogBuffer) Write(data []byte) (int, error) {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.buffer.Write(data)
}

func (buffer *lockedLogBuffer) String() string {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.buffer.String()
}

func captureLog(t *testing.T) *lockedLogBuffer {
	t.Helper()
	buffer := &lockedLogBuffer{}
	previous := log.Writer()
	log.SetOutput(buffer)
	t.Cleanup(func() { log.SetOutput(previous) })
	return buffer
}

func newLoggingTestEnvironment(t *testing.T, agent rlenv.LiveAgent, cfg rlenv.Config) *rlenv.Environment {
	t.Helper()
	env, err := rlenv.New(agent, actions.NewRegistry(), cfg)
	require.NoError(t, err)
	return env
}

func stepTimeoutLines(output string) []string {
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, "did not resolve within StepTimeout") || strings.Contains(line, "is still inflight") {
			lines = append(lines, line)
		}
	}
	return lines
}

// A goto that outlives its step logs where its navigation request is, both
// when it times out and on a later step that leaves it running.
func TestStepTimeoutLogDescribesTheNavigationRequest(t *testing.T) {
	agent := &navigationStatsAgent{fakeAgent: newFakeAgent(0, 0, 0), stats: models.NavigationStatistics{
		Phase: "executing", PlanCalls: 2, FirstPlanTime: 950 * time.Millisecond, PlanningTime: 1200 * time.Millisecond,
		PlanFailures: 1, LastPlanError: strings.Repeat("x", 500), Segments: 1, SegmentStep: 43, SegmentSteps: 59,
		Recoveries: 2, BoundaryWaits: 1,
	}}
	agent.moveToWithChatDelay = 2 * time.Second
	cfg := testConfig()
	cfg.StepTimeout = 100 * time.Millisecond
	cfg.MaxConsecutiveStepTimeouts = 5
	env := newLoggingTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	_, err := env.Reset(ctx)
	require.NoError(t, err)

	output := captureLog(t)
	_, err = env.Step(ctx, rlenv.ActionGoToTarget)
	require.NoError(t, err)
	_, err = env.Step(ctx, rlenv.ActionWait)
	require.NoError(t, err)

	lines := stepTimeoutLines(output.String())
	require.Len(t, lines, 2, output.String())
	for _, line := range lines {
		require.Contains(t, line, "[nav phase=executing plans=2 first=0.95s total=1.20s failed=1 segments=1 step=43/59 recoveries=2 boundary_waits=1 last_plan_error=")
		require.Contains(t, line, strings.Repeat("x", 160)+`..."]`, "the plan error is truncated")
		require.NotContains(t, line, strings.Repeat("x", 161))
		require.True(t, strings.HasSuffix(line, "agent="+agent.Name()), "agent= stays last for log parsers: %s", line)
	}
}

// Agents without navigation statistics, and requests that never planned,
// log exactly as before.
func TestStepTimeoutLogWithoutNavigationStatistics(t *testing.T) {
	plain := newFakeAgent(0, 0, 0)
	plain.moveToWithChatDelay = 2 * time.Second
	idle := &navigationStatsAgent{fakeAgent: newFakeAgent(0, 0, 0)}
	idle.moveToWithChatDelay = 2 * time.Second
	for name, agent := range map[string]rlenv.LiveAgent{"no statistics": plain, "no request": idle} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig()
			cfg.StepTimeout = 100 * time.Millisecond
			env := newLoggingTestEnvironment(t, agent, cfg)
			_, err := env.Reset(context.Background())
			require.NoError(t, err)
			output := captureLog(t)
			_, err = env.Step(context.Background(), rlenv.ActionGoToTarget)
			require.NoError(t, err)
			lines := stepTimeoutLines(output.String())
			require.Len(t, lines, 1, output.String())
			require.NotContains(t, lines[0], "[nav")
			require.Contains(t, lines[0], ") - consecutiveStepTimeouts now 1 agent=")
		})
	}
}
