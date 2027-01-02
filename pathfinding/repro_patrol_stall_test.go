package pathfinding_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reallyoldfogie/mc-agent/models"
	navconfig "github.com/reallyoldfogie/mc-agent/navigation/config"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	mctesting "github.com/reallyoldfogie/mc-agent/testing"
)

// patrolStallStart is where RSIHierRecu-2 sat through four buried_patrol
// StepTimeouts on 2027-01-01 19:43, (503.50,114.00,-84.29), floored the way
// MoveTo floors it (z -84.29 is in block -85).
var patrolStallStart = models.V3{X: 503, Y: 114, Z: -85}

// patrolStallLiveGoal is the buried_patrol goal the live log recorded for
// that stall ("[MoveTo] Pathfinding from (503, 114, -85) to (500, 113, -88)",
// 8 steps, stuck on the first, a Descend).
var patrolStallLiveGoal = models.V3{X: 500, Y: 113, Z: -88}

// patrolStallWorld loads testdata/patrol_stall_bot2_20270101.txt, the real
// terrain around that stall read from the server's region file. Every listed
// cell is placed as stone: the mock shape manager only knows a handful of
// block names and treats the rest (coal_ore, iron_ore, andesite) as
// passable, which would let routes walk through ore. Everything else in the
// box is air.
func patrolStallWorld(t *testing.T) *mctesting.MockWorld {
	t.Helper()
	registry := mctesting.NewSimpleBlockRegistry()
	world := mctesting.NewWorldBuilder(registry).Build()
	stone := registry.GetStateID("minecraft:stone", nil)
	file, err := os.Open("testdata/patrol_stall_bot2_20270101.txt")
	require.NoError(t, err)
	defer file.Close()
	placed := 0
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var name string
		var x, y, z float64
		_, err := fmt.Sscanf(line, "%s %f %f %f", &name, &x, &y, &z)
		require.NoError(t, err, line)
		world.SetBlock(x, y, z, stone)
		placed++
	}
	require.NoError(t, scanner.Err())
	require.Greater(t, placed, 4000)
	return world
}

// TestPatrolStallPlansTheLiveRoute plans the live stall's recorded goal
// with the production planner stack. Live it took 0.02-0.19 s and produced
// the same 8-step route (Traverse, Descend into the 1-block hole at
// (503,113,-85), then MineThrough), so planning is not the problem.
// movement's TestPatrolStallExecutesFromTheLiveSpot replays this route;
// regenerate its copy with PATROL_STALL_WRITE_PATH=1 after a planner change.
func TestPatrolStallPlansTheLiveRoute(t *testing.T) {
	world := patrolStallWorld(t)
	shapes := mctesting.NewMockShapeManager()
	lowLevel := pathfinding.NewAStarPathFinderWithConfig(world, shapes, pathfinding.PathfinderConfig{GoalRadius: 0.5}, nil)
	hierarchy := pathfinding.NewHPAPathFinder(world, shapes, lowLevel, 32, nil)
	planner := pathfinding.NewSegmentPlanner(hierarchy, hierarchy, world, shapes, navconfig.Settings{}, 0.5, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	began := time.Now()
	segment, err := planner.FindSegment(ctx, patrolStallStart, patrolStallLiveGoal, 20000)
	elapsed := time.Since(began)
	require.NoError(t, err)
	require.NotNil(t, segment.Path)
	require.True(t, segment.Path.Found)
	var moves []string
	for _, step := range segment.Path.Steps {
		moves = append(moves, fmt.Sprintf("%v", step.Movement))
	}
	t.Logf("planned in %s: %d steps %v", elapsed, len(segment.Path.Steps), moves)
	require.Less(t, elapsed, time.Second)
	require.Len(t, segment.Path.Steps, 8, "live planning produced 8 steps")
	require.Equal(t, "Descend", moves[1], "live navigation stalled on a Descend at step 1")
	require.True(t, pathfinding.PathMovementsValid(world, shapes, segment.Path))

	if os.Getenv("PATROL_STALL_WRITE_PATH") != "" {
		encoded, err := json.MarshalIndent(segment.Path, "", " ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile("../movement/testdata/patrol_stall_bot2_path.json", encoded, 0o644))
	}
}
