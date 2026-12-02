package testing

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type UnloadedNavigationSuite struct{ VersionWorldSuite }

func TestUnloadedNavigationSuite(t *testing.T) {
	RunVersionWorldSuite(t, models.StandardVersionTests, func() suite.TestingSuite {
		return &UnloadedNavigationSuite{VersionWorldSuite: VersionWorldSuite{
			WorldGen: WorldGenFlat,
			ExtraEnv: map[string]string{"VIEW_DISTANCE": "2", "SIMULATION_DISTANCE": "2"},
		}}
	})
}

type navigationStatisticsProvider interface {
	NavigationStats() models.NavigationStatistics
}

// seedBedrock briefly loads server-side fixture columns, never the bot's
// client world. /fill can fail textually while RCON reports no transport error.
func (testSuite *UnloadedNavigationSuite) seedBedrock(minimum, maximum models.V3) {
	test := testSuite.T()
	_, err := testSuite.Inst.RCON.Exec(testSuite.Ctx, fmt.Sprintf("forceload add %d %d %d %d", int(minimum.X), int(minimum.Z), int(maximum.X), int(maximum.Z)))
	require.NoError(test, err)
	defer func() {
		_, cleanupErr := testSuite.Inst.RCON.Exec(testSuite.Ctx, fmt.Sprintf("forceload remove %d %d %d %d", int(minimum.X), int(minimum.Z), int(maximum.X), int(maximum.Z)))
		require.NoError(test, cleanupErr)
	}()
	var lastResponse string
	defer func() {
		if test.Failed() {
			test.Logf("last fixture readiness response: %q", lastResponse)
		}
	}()
	require.Eventually(test, func() bool {
		response, queryErr := testSuite.Inst.RCON.Exec(testSuite.Ctx, fmt.Sprintf("fill %d %d %d %d %d %d minecraft:bedrock", int(minimum.X), int(minimum.Y), int(minimum.Z), int(maximum.X), int(maximum.Y), int(maximum.Z)))
		lastResponse = response
		return queryErr == nil && strings.Contains(response, "Successfully filled")
	}, 10*time.Second, 100*time.Millisecond, "server fixture must actually be filled")
}

func (testSuite *UnloadedNavigationSuite) TestStreamingWindows() {
	test := testSuite.T()
	managed, err := testSuite.SpawnWorkingAreaAgentNoCam("StreamNavBot", "nav_unloaded")
	require.NoError(test, err)
	start := managed.Origin
	goal := models.V3{X: math.Floor(start.X) + 160, Y: math.Floor(start.Y), Z: math.Floor(start.Z)}
	world := managed.Agent.GetWorld()
	require.Eventually(test, func() bool {
		_, loaded := world.GetBlockAt(start.X, start.Y, start.Z)
		return loaded
	}, 10*time.Second, 50*time.Millisecond)
	_, goalLoaded := world.GetBlockAt(goal.X, goal.Y, goal.Z)
	require.False(test, goalLoaded, "destination must genuinely be unknown to the travelling bot")

	// Fixture-only RCON places an unmineable wall; navigation must take a
	// loaded-terrain detour rather than fabricate a straight continuation.
	wallX, floorY, centerZ := int(math.Floor(start.X))+40, int(goal.Y), int(goal.Z)
	testSuite.seedBedrock(models.V3{X: float64(wallX), Y: float64(floorY), Z: float64(centerZ - 4)}, models.V3{X: float64(wallX), Y: float64(floorY + 3), Z: float64(centerZ + 4)})
	ctx, cancel := context.WithTimeout(testSuite.Ctx, 3*time.Minute)
	defer cancel()
	err = managed.Agent.MoveTo(ctx, goal.X, goal.Y, goal.Z, false)
	statistics := managed.Agent.(navigationStatisticsProvider).NavigationStats()
	test.Logf("streamed navigation statistics: %+v", statistics)
	require.NoError(test, err)
	require.Greater(test, statistics.Segments, uint64(1))
	require.Positive(test, statistics.ProactivePlans, "extension search must start while its predecessor is moving")
	require.Positive(test, statistics.QueuedExtensions)
	require.Positive(test, statistics.Handoffs)
	_, goalLoaded = world.GetBlockAt(goal.X, goal.Y, goal.Z)
	require.True(test, goalLoaded)
	position, _, _, initialized := managed.Agent.GetPosition()
	require.True(test, initialized)
	require.Equal(test, goal.X, math.Floor(position.X))
	require.Equal(test, goal.Y, math.Floor(position.Y+1e-6))
	require.Equal(test, goal.Z, math.Floor(position.Z))
}

func (testSuite *UnloadedNavigationSuite) TestRevealedUnreachable() {
	test := testSuite.T()
	managed, err := testSuite.SpawnWorkingAreaAgentNoCam("StreamFailBot", "nav_unloaded_blocked")
	require.NoError(test, err)
	start := managed.Origin
	goal := models.V3{X: math.Floor(start.X) + 160, Y: math.Floor(start.Y), Z: math.Floor(start.Z)}
	_, loaded := managed.Agent.GetWorld().GetBlockAt(goal.X, goal.Y, goal.Z)
	require.False(test, loaded)
	testSuite.seedBedrock(goal.Add(models.V3{X: -1, Y: -1, Z: -1}), goal.Add(models.V3{X: 1, Y: 2, Z: 1}))
	_, loaded = managed.Agent.GetWorld().GetBlockAt(goal.X, goal.Y, goal.Z)
	require.False(test, loaded, "server fixture generation must not reveal the goal to the client")
	ctx, cancel := context.WithTimeout(testSuite.Ctx, 3*time.Minute)
	defer cancel()
	err = managed.Agent.MoveTo(ctx, goal.X, goal.Y, goal.Z, false)
	require.ErrorIs(test, err, models.ErrGoalUnreachable, "revealed solid goal must not report successful arrival")
	statistics := managed.Agent.(navigationStatisticsProvider).NavigationStats()
	require.Positive(test, statistics.Segments, "unreachability must be learned after real travel")
}
