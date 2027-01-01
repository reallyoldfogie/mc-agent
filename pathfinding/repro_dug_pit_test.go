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

// dugPitWorld rebuilds the terrain a live goto failure started from
// (RSIHierRecu-5, 2027-01-01 11:34): layered template terrain (grass at
// y119, dirt 116-118, stone below) with the blocks the episode's mine helper
// broke removed, as listed in testdata/dug_pit_bot5_20270101.txt. The helper
// dug a 2-high tunnel diagonally down from the surface near the goal to
// (1270,113,-22); the goto subgoal that followed then made no progress for
// four 15 s steps.
func dugPitWorld(t *testing.T) *mctesting.MockWorld {
	t.Helper()
	registry := mctesting.NewSimpleBlockRegistry()
	stone := registry.GetStateID("minecraft:stone", nil)
	dirt := registry.GetStateID("minecraft:dirt", nil)
	grass := registry.GetStateID("minecraft:grass_block", nil)
	world := mctesting.NewWorldBuilder(registry).Build()
	world.SetBlockRange(1230, 100, -100, 1345, 115, 15, stone)
	world.SetBlockRange(1230, 116, -100, 1345, 118, 15, dirt)
	world.SetBlockRange(1230, 119, -100, 1345, 119, 15, grass)

	file, err := os.Open("testdata/dug_pit_bot5_20270101.txt")
	require.NoError(t, err)
	defer file.Close()
	dug := 0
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
		world.SetBlock(x, y, z, 0)
		dug++
	}
	require.NoError(t, scanner.Err())
	require.Equal(t, 100, dug)
	return world
}

// TestDugPitGotoPlansBackToTheSurface plans the failed goto offline with the
// production planner stack (segment planner over HPA* over A*, default
// navigation settings, goal radius 0.5). If this plans quickly and the route
// is valid, the live stall is in execution, not planning.
func TestDugPitGotoPlansBackToTheSurface(t *testing.T) {
	world := dugPitWorld(t)
	shapes := mctesting.NewMockShapeManager()
	lowLevel := pathfinding.NewAStarPathFinderWithConfig(world, shapes, pathfinding.PathfinderConfig{GoalRadius: 0.5}, nil)
	hierarchy := pathfinding.NewHPAPathFinder(world, shapes, lowLevel, 32, nil)
	planner := pathfinding.NewSegmentPlanner(hierarchy, hierarchy, world, shapes, navconfig.Settings{}, 0.5, nil)

	// MoveTo floors both ends: the bot stood at (1270.70,113,-21.50) and the
	// goal was spawn (1301.44,120,-52.77) + offset (4,0,4).
	start := models.V3{X: 1270, Y: 113, Z: -22}
	goal := models.V3{X: 1305, Y: 120, Z: -49}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	began := time.Now()
	segment, err := planner.FindSegment(ctx, start, goal, 20000)
	elapsed := time.Since(began)
	require.NoError(t, err)
	require.NotNil(t, segment.Path)
	require.True(t, segment.Path.Found)
	require.Nil(t, segment.Continuation, "a fully known world should plan the whole route")

	movements := map[models.MovementType]int{}
	mined := 0
	for _, step := range segment.Path.Steps {
		movements[step.Movement]++
		mined += len(step.MineTargets)
	}
	t.Logf("planned in %s: %d steps, %d blocks to mine, movements %v, end %v", elapsed, len(segment.Path.Steps), mined, movements, segment.Path.Steps[len(segment.Path.Steps)-1].Position)
	for index, step := range segment.Path.Steps {
		if index < 12 || len(step.MineTargets) > 0 {
			t.Logf("step %2d %-16s -> %v mine=%v", index, step.Movement, step.Position, step.MineTargets)
		}
	}
	require.Less(t, elapsed, 3*time.Second, "planning must fit well inside the 15 s step")
	require.True(t, pathfinding.PathMovementsValid(world, shapes, segment.Path), "every planned movement must still be valid against the terrain")
	last := segment.Path.Steps[len(segment.Path.Steps)-1].Position
	require.LessOrEqual(t, last.DistanceTo(goal), 0.5)

	// movement's TestDugPitGotoExecutesFromTheLivePerch replays this route
	// through the physics executor. Regenerate its copy with
	// DUG_PIT_WRITE_PATH=1 after a planner change.
	if os.Getenv("DUG_PIT_WRITE_PATH") != "" {
		encoded, err := json.MarshalIndent(segment.Path, "", " ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile("../movement/testdata/dug_pit_bot5_path.json", encoded, 0o644))
	}
}
