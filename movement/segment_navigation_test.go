package movement

import (
	"context"
	"math"
	"sync"
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type segmentTestWorld struct {
	*MockWorld
	mu        sync.RWMutex
	unknown   map[[3]int]bool
	obstacles map[[3]int]uint32
}

func TestSegmentNavigationRejectsNewObstacleInQueuedExtension(t *testing.T) {
	executor, world := newSegmentTestExecutor(t)
	status, err := executor.BeginSegmentNavigation(context.Background(), segmentTestPath(0.5, 1.5))
	require.NoError(t, err)
	extension := segmentTestPath(1.5, 2.5)
	require.NoError(t, executor.QueuePathExtension(status.ID, status.Revision, extension))
	world.mu.Lock()
	world.obstacles[[3]int{2, 64, 0}] = undiggableMockStateID
	world.mu.Unlock()
	executor.physicsState.SetPosition(models.V3{X: 1.5, Y: 64, Z: 0.5}, 0, 0, true)
	inputs := executor.generateNavigationInputs()
	require.Zero(t, inputs.ThrottleX)
	require.ErrorIs(t, executor.SegmentNavigationStatus(status.ID).Err, models.ErrNavigationChanged)
}

type streamingHazardShapes struct{ *MockShapeProvider }

func (shapes *streamingHazardShapes) IsDangerous(state uint32) bool { return state == 3 }

func TestSegmentNavigationRejectsNewHazardBeforeInputs(t *testing.T) {
	executor, world := newSegmentTestExecutor(t)
	executor.shapeProvider = &streamingHazardShapes{MockShapeProvider: &MockShapeProvider{}}
	status, err := executor.BeginSegmentNavigation(context.Background(), segmentTestPath(0.5, 1.5))
	require.NoError(t, err)
	world.mu.Lock()
	world.obstacles[[3]int{1, 64, 0}] = 3
	world.mu.Unlock()
	inputs := executor.generateNavigationInputs()
	require.Zero(t, inputs.ThrottleX)
	require.ErrorIs(t, executor.SegmentNavigationStatus(status.ID).Err, models.ErrNavigationChanged)
}

func TestSegmentNavigationCentersGridCornerTargets(t *testing.T) {
	executor, _ := newSegmentTestExecutor(t)
	path := segmentTestPath(0, 1)
	path.StartPos.Z, path.GoalPos.Z, path.Steps[0].Position.Z = 0, 0, 0
	status, err := executor.BeginSegmentNavigation(context.Background(), path)
	require.NoError(t, err)
	require.Equal(t, models.V3{X: 1.5, Y: 64, Z: 0.5}, executor.currentPath.Steps[0].Position)
	executor.physicsState.SetPosition(models.V3{X: 0.8, Y: 64, Z: 0.5}, 0, 0, true)
	executor.generateNavigationInputs()
	require.False(t, executor.SegmentNavigationStatus(status.ID).Complete, "approaching the raw corner must not complete before occupying the target cell")
}

func (world *segmentTestWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	world.mu.RLock()
	defer world.mu.RUnlock()
	cell := [3]int{int(math.Floor(x)), int(math.Floor(y)), int(math.Floor(z))}
	if world.unknown[cell] {
		return 0, false
	}
	if state := world.obstacles[cell]; state != 0 {
		return state, true
	}
	if y < 64 {
		return 1, true
	}
	return 0, true
}

func (world *segmentTestWorld) GetBlockStatus(x, y, z int) (uint32, bool) {
	return world.GetBlockAt(float64(x), float64(y), float64(z))
}

func newSegmentTestExecutor(t *testing.T) (*PhysicsMovementExecutor, *segmentTestWorld) {
	t.Helper()
	executor := createTestPhysicsExecutor()
	world := &segmentTestWorld{
		MockWorld: NewMockWorld(),
		unknown:   make(map[[3]int]bool),
		obstacles: make(map[[3]int]uint32),
	}
	executor.world = world
	executor.physicsState.SetPosition(models.V3{X: 0.5, Y: 64, Z: 0.5}, 0, 0, true)
	t.Cleanup(executor.ClearPath)
	return executor, world
}

func segmentTestPath(fromX, toX float64) *models.Path {
	return &models.Path{
		Found:    true,
		StartPos: models.V3{X: fromX, Y: 64, Z: 0.5},
		GoalPos:  models.V3{X: toX, Y: 64, Z: 0.5},
		Steps:    []models.PathStep{{Position: models.V3{X: toX, Y: 64, Z: 0.5}, Movement: models.Traverse}},
	}
}

func TestSegmentNavigationQueuedHandoff(t *testing.T) {
	executor, _ := newSegmentTestExecutor(t)
	initial := segmentTestPath(0.5, 1.5)
	status, err := executor.BeginSegmentNavigation(context.Background(), initial)
	require.NoError(t, err)
	done := executor.pathDone
	extension := segmentTestPath(1.5, 2.5)
	require.NoError(t, executor.QueuePathExtension(status.ID, status.Revision, extension))
	assert.True(t, executor.SegmentNavigationStatus(status.ID).Queued)
	require.ErrorIs(t, executor.QueuePathExtension(status.ID, status.Revision, extension), models.ErrNavigationStale)

	// Mutating caller-owned memory cannot mutate either committed segment.
	initial.Steps[0].Position.X = 50
	extension.Steps[0].Position.X = 100
	executor.physicsState.SetPosition(models.V3{X: 1.5, Y: 64, Z: 0.5}, 0, 0, true)
	inputs := executor.generateNavigationInputs()
	assert.Positive(t, inputs.ThrottleX, "handoff generates extension movement on the same tick")
	assert.Equal(t, PhysicsModeNavigating, executor.GetMode())
	current := executor.SegmentNavigationStatus(status.ID)
	assert.Greater(t, current.Revision, status.Revision)
	assert.Equal(t, 2.5, current.Endpoint.X)
	assert.False(t, current.Complete)
	assert.False(t, current.Queued)
	assert.Equal(t, done, executor.pathDone)
	select {
	case <-done:
		require.FailNow(t, "internal handoff signalled request completion")
	default:
	}
	require.ErrorIs(t, executor.QueuePathExtension(status.ID, status.Revision, segmentTestPath(2.5, 3.5)), models.ErrNavigationStale)

	executor.physicsState.SetPosition(models.V3{X: 2.5, Y: 64, Z: 0.5}, 0, 0, true)
	executor.generateNavigationInputs()
	assert.True(t, executor.SegmentNavigationStatus(status.ID).Complete)
	assert.Equal(t, PhysicsModeIdle, executor.GetMode())
	require.ErrorIs(t, executor.QueuePathExtension(status.ID, current.Revision, segmentTestPath(2.5, 3.5)), models.ErrNavigationStale)
}

func TestSegmentNavigationIdentityAndStaleCleanup(t *testing.T) {
	executor, _ := newSegmentTestExecutor(t)
	ctx, cancel := context.WithCancel(context.Background())
	first, err := executor.BeginSegmentNavigation(ctx, segmentTestPath(0.5, 1.5))
	require.NoError(t, err)
	second, err := executor.BeginSegmentNavigation(context.Background(), segmentTestPath(0.5, 2.5))
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, second.ID)
	cancel()
	executor.StopSegmentNavigation(first.ID)
	require.NoError(t, executor.SegmentNavigationStatus(second.ID).Err)
	require.ErrorIs(t, executor.SegmentNavigationStatus(first.ID).Err, models.ErrNavigationStale)
	require.ErrorIs(t, executor.QueuePathExtension(first.ID, first.Revision, segmentTestPath(1.5, 2.5)), models.ErrNavigationStale)

	newCommand := segmentTestPath(0.5, 3.5)
	require.NoError(t, executor.SetPath(newCommand))
	executor.StopSegmentNavigation(second.ID)
	assert.Same(t, newCommand, executor.currentPath)
	require.ErrorIs(t, executor.SegmentNavigationStatus(second.ID).Err, models.ErrNavigationStale)
}

func TestSegmentNavigationCancelClearAndDeathAreNotCompletion(t *testing.T) {
	for _, action := range []string{"cancel", "clear", "death", "stop"} {
		t.Run(action, func(t *testing.T) {
			executor, _ := newSegmentTestExecutor(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			status, err := executor.BeginSegmentNavigation(ctx, segmentTestPath(0.5, 1.5))
			require.NoError(t, err)
			switch action {
			case "cancel":
				cancel()
				executor.generateNavigationInputs() // deterministic even before AfterFunc runs
			case "clear":
				executor.ClearPath()
			case "death":
				executor.NotifyDead()
			case "stop":
				executor.StopSegmentNavigation(status.ID)
			}
			final := executor.SegmentNavigationStatus(status.ID)
			require.ErrorIs(t, final.Err, context.Canceled)
			assert.False(t, final.Complete)
			assert.Nil(t, executor.currentPath)
			assert.Equal(t, PhysicsModeIdle, executor.GetMode())
		})
	}
}

func TestSegmentNavigationUnknownDependencies(t *testing.T) {
	for _, dependency := range [][3]int{
		{1, 63, 0}, // support
		{1, 65, 0}, // head
		{0, 64, 1}, // diagonal corner
	} {
		t.Run("dependency", func(t *testing.T) {
			executor, world := newSegmentTestExecutor(t)
			path := segmentTestPath(0.5, 1.5)
			path.Steps[0].Position.Z = 1.5
			path.GoalPos.Z = 1.5
			status, err := executor.BeginSegmentNavigation(context.Background(), path)
			require.NoError(t, err)
			world.unknown[dependency] = true
			inputs := executor.generateNavigationInputs()
			assert.Zero(t, inputs.ThrottleX)
			assert.Zero(t, inputs.ThrottleZ)
			assert.False(t, inputs.Jump)
			require.ErrorIs(t, executor.SegmentNavigationStatus(status.ID).Err, models.ErrNavigationUnloaded)
			assert.False(t, executor.SegmentNavigationStatus(status.ID).Complete)
		})
	}
}

func TestSegmentNavigationRevalidatesQueueAndHandoff(t *testing.T) {
	for _, change := range []string{"unloaded", "blocked"} {
		t.Run(change, func(t *testing.T) {
			executor, world := newSegmentTestExecutor(t)
			status, err := executor.BeginSegmentNavigation(context.Background(), segmentTestPath(0.5, 1.5))
			require.NoError(t, err)
			extension := segmentTestPath(1.5, 2.5)
			world.unknown[[3]int{2, 65, 0}] = true
			require.ErrorIs(t, executor.QueuePathExtension(status.ID, status.Revision, extension), models.ErrNavigationUnloaded)
			delete(world.unknown, [3]int{2, 65, 0})
			require.NoError(t, executor.QueuePathExtension(status.ID, status.Revision, extension))
			if change == "unloaded" {
				world.unknown[[3]int{2, 65, 0}] = true
			} else {
				world.obstacles[[3]int{1, 64, 0}] = 1
			}
			executor.physicsState.SetPosition(models.V3{X: 1.5, Y: 64, Z: 0.5}, 0, 0, true)
			inputs := executor.generateNavigationInputs()
			assert.Zero(t, inputs.ThrottleX)
			final := executor.SegmentNavigationStatus(status.ID)
			require.Error(t, final.Err)
			assert.False(t, final.Complete)
			assert.False(t, final.Queued)
			assert.Equal(t, PhysicsModeIdle, executor.GetMode())
		})
	}
}

func TestSegmentNavigationMiningAllowsSolidTargetsButNotUnknown(t *testing.T) {
	executor, world := newSegmentTestExecutor(t)
	target := models.V3{X: 1, Y: 64, Z: 0}
	path := segmentTestPath(0.5, 1.5)
	path.Steps[0].Movement = models.MineThrough
	path.Steps[0].MineTargets = []models.V3{target}
	world.obstacles[[3]int{1, 64, 0}] = 1
	status, err := executor.BeginSegmentNavigation(context.Background(), path)
	require.NoError(t, err, "mining dependencies need to be loaded, not already air")
	path.Steps[0].MineTargets[0].X = 100
	assert.Equal(t, target, executor.currentPath.Steps[0].MineTargets[0])
	world.unknown[[3]int{1, 64, 0}] = true
	executor.SetMineCallback(func(context.Context, models.V3) error {
		assert.Fail(t, "unknown block must not trigger mining")
		return nil
	})
	executor.generateNavigationInputs()
	require.ErrorIs(t, executor.SegmentNavigationStatus(status.ID).Err, models.ErrNavigationUnloaded)
	assert.False(t, executor.waitingForMine)
}

func TestSegmentNavigationEmptySegment(t *testing.T) {
	executor, _ := newSegmentTestExecutor(t)
	path := segmentTestPath(0.5, 0.5)
	path.Steps = nil
	status, err := executor.BeginSegmentNavigation(context.Background(), path)
	require.NoError(t, err)
	assert.True(t, status.Complete)
	assert.Equal(t, PhysicsModeIdle, executor.GetMode())
	require.NoError(t, executor.SegmentNavigationStatus(status.ID).Err)
	executor.StopSegmentNavigation(status.ID)
	require.ErrorIs(t, executor.SegmentNavigationStatus(status.ID).Err, context.Canceled)
}

func TestSegmentNavigationRecoveryInvalidatesQueuedRevision(t *testing.T) {
	executor, _ := newSegmentTestExecutor(t)
	status, err := executor.BeginSegmentNavigation(context.Background(), segmentTestPath(0.5, 1.5))
	require.NoError(t, err)
	require.NoError(t, executor.QueuePathExtension(status.ID, status.Revision, segmentTestPath(1.5, 2.5)))
	executor.SetStuckRecoveryCallback(func(current, goal models.V3, movement string) *pathfinding.Path {
		assert.Equal(t, status.Endpoint, goal, "recovery must use this segment endpoint")
		currentStatus := executor.SegmentNavigationStatus(status.ID)
		assert.Greater(t, currentStatus.Revision, status.Revision)
		assert.False(t, currentStatus.Queued)
		require.ErrorIs(t, executor.QueuePathExtension(status.ID, currentStatus.Revision, segmentTestPath(1.5, 2.5)), models.ErrNavigationStale)
		return segmentTestPath(0.5, 1.5)
	})
	executor.attemptRepathRecovery(models.V3{X: 0.5, Y: 64, Z: 0.5}, models.V3{X: 999, Y: 64})
	final := executor.SegmentNavigationStatus(status.ID)
	require.NoError(t, final.Err)
	assert.Greater(t, final.Revision, status.Revision)
	assert.False(t, final.Queued)
	assert.Equal(t, status.Endpoint, executor.currentPath.GoalPos)
}

func TestSegmentNavigationLateRecoveryCannotReplaceNewCommand(t *testing.T) {
	for _, replacement := range []string{"setpath", "begin", "cancel"} {
		t.Run(replacement, func(t *testing.T) {
			executor, _ := newSegmentTestExecutor(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			status, err := executor.BeginSegmentNavigation(ctx, segmentTestPath(0.5, 1.5))
			require.NoError(t, err)
			started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			executor.SetStuckRecoveryCallback(func(current, goal models.V3, _ string) *pathfinding.Path {
				close(started)
				<-release
				return segmentTestPath(0.5, 1.5)
			})
			go func() {
				defer close(finished)
				executor.attemptRepathRecovery(models.V3{X: 0.5, Y: 64, Z: 0.5}, status.Endpoint)
			}()
			<-started
			newCommand := segmentTestPath(0.5, 3.5)
			switch replacement {
			case "setpath":
				require.NoError(t, executor.SetPath(newCommand))
			case "begin":
				_, err = executor.BeginSegmentNavigation(context.Background(), newCommand)
				require.NoError(t, err)
			case "cancel":
				cancel()
				executor.generateNavigationInputs()
			}
			close(release)
			<-finished
			if replacement == "cancel" {
				assert.Nil(t, executor.currentPath)
				require.ErrorIs(t, executor.SegmentNavigationStatus(status.ID).Err, context.Canceled)
			} else {
				assert.Equal(t, newCommand.GoalPos, executor.currentPath.GoalPos)
			}
		})
	}
}
