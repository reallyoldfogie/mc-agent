package pathfinding_test

import (
	"context"
	"math"
	"sync"
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	navconfig "github.com/reallyoldfogie/mc-agent/navigation/config"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	mctesting "github.com/reallyoldfogie/mc-agent/testing"
	"github.com/stretchr/testify/require"
)

type streamingWorld struct {
	models.World
	mutex   sync.RWMutex
	columns map[models.ChunkPos]bool
}

func (world *streamingWorld) load(chunk models.ChunkPos, loaded bool) {
	world.mutex.Lock()
	world.columns[chunk] = loaded
	world.mutex.Unlock()
}

func (world *streamingWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	world.mutex.RLock()
	loaded := world.columns[models.ChunkPos{X: int32(math.Floor(x)) >> 4, Z: int32(math.Floor(z)) >> 4}]
	world.mutex.RUnlock()
	if !loaded {
		return 0, false
	}
	return world.World.GetBlockAt(x, y, z)
}

func (world *streamingWorld) GetBlockStatus(x, y, z int) (uint32, bool) {
	return world.GetBlockAt(float64(x), float64(y), float64(z))
}
func (world *streamingWorld) GetHeightBounds() (int32, int32) { return -64, 319 }

func newStreamingPlanner() (*streamingWorld, *pathfinding.SegmentPlanner) {
	registry := mctesting.NewSimpleBlockRegistry()
	terrain := mctesting.NewWorldBuilder(registry).FlatGroundDirect(-64, -32, 160, 48, 64, 9).Build()
	world := &streamingWorld{World: terrain, columns: make(map[models.ChunkPos]bool)}
	shapes := mctesting.NewMockShapeManager()
	lowLevel := pathfinding.NewAStarPathFinder(world, shapes, nil)
	hierarchy := pathfinding.NewHPAPathFinder(world, shapes, lowLevel, 32, nil)
	return world, pathfinding.NewSegmentPlanner(lowLevel, hierarchy, world, shapes, navconfig.Settings{}, 0.5, nil)
}

func TestSegmentPlannerContinuesAcrossStreamingWindows(t *testing.T) {
	world, planner := newStreamingPlanner()
	world.load(models.ChunkPos{X: 0, Z: 0}, true)
	start := models.V3{X: 8, Y: 65, Z: 8}
	goal := models.V3{X: 70, Y: 65, Z: 8}
	first, err := planner.FindSegment(context.Background(), start, goal, 20000)
	require.NoError(t, err)
	require.NotNil(t, first.Continuation)
	require.Equal(t, float64(15), first.Path.GoalPos.X, "frontier can be inside a 32-block HPA cluster")
	require.Equal(t, goal, first.Continuation.Goal)
	require.True(t, pathfinding.PathTerrainLoaded(world, first.Path))
	require.NotEmpty(t, first.Continuation.Corridor)
	for _, region := range first.Continuation.Corridor {
		require.Equal(t, models.UnknownTerrain, region.Knowledge)
	}
	current := first.Path.GoalPos
	for chunkX := int32(1); chunkX <= 4; chunkX++ {
		world.load(models.ChunkPos{X: chunkX, Z: 0}, true)
		segment, err := planner.FindSegment(context.Background(), current, goal, 20000)
		require.NoError(t, err)
		require.True(t, pathfinding.PathTerrainLoaded(world, segment.Path))
		require.Greater(t, segment.Path.GoalPos.X, current.X)
		current = segment.Path.GoalPos
		if chunkX < 4 {
			require.NotNil(t, segment.Continuation)
		} else {
			require.Nil(t, segment.Continuation)
		}
	}
	require.Equal(t, goal, current)
}

func TestSegmentPlannerAlreadyAtFrontierAndFreshQueries(t *testing.T) {
	world, planner := newStreamingPlanner()
	world.load(models.ChunkPos{X: 0, Z: 0}, true)
	start, goal := models.V3{X: 15, Y: 65, Z: 8}, models.V3{X: 25, Y: 65, Z: 8}
	segment, err := planner.FindSegment(context.Background(), start, goal, 20000)
	require.NoError(t, err)
	require.NotNil(t, segment.Continuation)
	require.Empty(t, segment.Path.Steps)
	world.load(models.ChunkPos{X: 1, Z: 0}, true)
	segment, err = planner.FindSegment(context.Background(), start, goal, 20000)
	require.NoError(t, err)
	require.Nil(t, segment.Continuation)
	require.Equal(t, goal, segment.Path.GoalPos)
}

func TestSegmentPlannerPreservesCompletePathQueries(t *testing.T) {
	world, planner := newStreamingPlanner()
	world.load(models.ChunkPos{X: 0, Z: 0}, true)
	start, goal := models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 25, Y: 65, Z: 8}
	path, err := planner.FindPath(context.Background(), start, goal, 100)
	require.Error(t, err)
	if path != nil {
		require.False(t, path.Found)
	}
}

func TestSegmentPlannerKnownGoalBeyondUnknownColumn(t *testing.T) {
	world, planner := newStreamingPlanner()
	world.load(models.ChunkPos{X: 0, Z: 0}, true)
	world.load(models.ChunkPos{X: 2, Z: 0}, true)
	segment, err := planner.FindSegment(context.Background(), models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 40, Y: 65, Z: 8}, 20000)
	require.NoError(t, err)
	require.NotNil(t, segment.Continuation)
	require.Equal(t, float64(15), segment.Path.GoalPos.X)
	require.Equal(t, models.KnownTerrain, segment.Continuation.Corridor[len(segment.Continuation.Corridor)-1].Knowledge)
}

func TestSegmentPlannerNegativeCoordinatesAndCancellation(t *testing.T) {
	world, planner := newStreamingPlanner()
	world.load(models.ChunkPos{X: -1, Z: 0}, true)
	segment, err := planner.FindSegment(context.Background(), models.V3{X: -8, Y: 65, Z: 8}, models.V3{X: -40, Y: 65, Z: 8}, 20000)
	require.NoError(t, err)
	require.Equal(t, float64(-16), segment.Path.GoalPos.X)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = planner.FindSegment(ctx, models.V3{X: -8, Y: 65, Z: 8}, models.V3{X: -40, Y: 65, Z: 8}, 20000)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSegmentPlannerRejectsUnknownSweptFootprint(t *testing.T) {
	world, _ := newStreamingPlanner()
	world.load(models.ChunkPos{X: 0, Z: 0}, true)
	world.load(models.ChunkPos{X: 1, Z: 1}, true)
	require.False(t, pathfinding.StepTerrainLoaded(world, models.V3{X: 15, Y: 65, Z: 15}, models.PathStep{Position: models.V3{X: 16, Y: 65, Z: 16}, Movement: models.DiagonalTraverse}))
}

func BenchmarkStreamingSegment(b *testing.B) {
	world, planner := newStreamingPlanner()
	world.load(models.ChunkPos{X: 0, Z: 0}, true)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_, err := planner.FindSegment(context.Background(), models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 70, Y: 65, Z: 8}, 20000)
		if err != nil {
			b.Fatal(err)
		}
	}
}
