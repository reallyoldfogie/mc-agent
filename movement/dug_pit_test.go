package movement

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/require"
)

// dugPitWorld is the terrain of a live goto stall (RSIHierRecu-5,
// 2027-01-01 11:34): layered template terrain with the blocks that episode's
// mine helper broke removed (pathfinding/testdata/dug_pit_bot5_20270101.txt).
type dugPitWorld struct {
	*MockWorld
	mu  sync.RWMutex
	air map[[3]int]bool
}

func (world *dugPitWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	return world.GetBlockStatus(int(math.Floor(x)), int(math.Floor(y)), int(math.Floor(z)))
}

func (world *dugPitWorld) GetBlockStatus(x, y, z int) (uint32, bool) {
	world.mu.RLock()
	defer world.mu.RUnlock()
	if world.air[[3]int{x, y, z}] || y >= 120 {
		return 0, true
	}
	return 1, true // stone, dirt and grass all collide as full blocks here
}

func (world *dugPitWorld) dig(cell [3]int) {
	world.mu.Lock()
	world.air[cell] = true
	world.mu.Unlock()
}

func loadDugPitWorld(t *testing.T) *dugPitWorld {
	t.Helper()
	world := &dugPitWorld{MockWorld: NewMockWorld(), air: make(map[[3]int]bool)}
	file, err := os.Open("../pathfinding/testdata/dug_pit_bot5_20270101.txt")
	require.NoError(t, err)
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var name string
		var x, y, z int
		_, err := fmt.Sscanf(line, "%s %d %d %d", &name, &x, &y, &z)
		require.NoError(t, err, line)
		world.air[[3]int{x, y, z}] = true
	}
	require.NoError(t, scanner.Err())
	return world
}

// TestDugPitGotoExecutesFromTheLivePerch replays the planner's route out of
// the pit (pathfinding's TestDugPitGotoPlansBackToTheSurface, saved to
// testdata) through the physics executor, starting where the live bot sat
// for four StepTimeouts without moving: (1270.70,113,-21.50), its hitbox just
// overlapping the block beside the dug-out column (1270,112,-22). Mining is
// simulated as an instant dig. It ticks at the real 50 ms rate (the
// executor's jump settle gap and stuck timing are wall-clock), so a run takes
// about a minute.
//
// It fails today, on two bugs it found (2027-01-01): the route's step 40
// mines (1289,118,-42) and step 42 then lands on it, and the executor counts
// that jump complete in mid-air, lets the bot fall two blocks and then jumps
// at step 43 (three blocks up) forever without reporting an error. It runs
// only with DUG_PIT_REPLAY=1 until those are fixed; DUG_PIT_TRACE=1 logs every
// tick around the stall.
func TestDugPitGotoExecutesFromTheLivePerch(t *testing.T) {
	if os.Getenv("DUG_PIT_REPLAY") == "" {
		t.Skip("known failure (route stands on a block it mined; executor never reports the fall): set DUG_PIT_REPLAY=1 to run")
	}
	const perchX = 1270.701
	encoded, err := os.ReadFile("testdata/dug_pit_bot5_path.json")
	require.NoError(t, err)
	var path models.Path
	require.NoError(t, json.Unmarshal(encoded, &path))
	require.True(t, path.Found)

	world := loadDugPitWorld(t)
	executor := createTestPhysicsExecutor()
	executor.world = world
	executor.SetMineCallback(func(_ context.Context, block models.V3) error {
		world.dig([3]int{int(math.Floor(block.X)), int(math.Floor(block.Y)), int(math.Floor(block.Z))})
		return nil
	})
	t.Cleanup(executor.ClearPath)

	// Let the perch settle first, exactly as the live bot had.
	executor.physicsState.SetPosition(models.V3{X: perchX, Y: 113, Z: -21.50}, 0, 0, true)
	for range 20 {
		executor.tick()
		time.Sleep(50 * time.Millisecond)
	}
	settled, _, _, _ := executor.physicsState.GetPosition()
	t.Logf("settled at %v", settled)

	status, err := executor.BeginSegmentNavigation(context.Background(), &path)
	require.NoError(t, err)

	goal := path.Steps[len(path.Steps)-1].Position
	const maxTicks = 20 * 60 // a minute of game time, four live StepTimeouts
	var last models.V3
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for tick := 1; tick <= maxTicks; tick++ {
		<-ticker.C
		executor.tick()
		status = executor.SegmentNavigationStatus(status.ID)
		position, _, _, _ := executor.physicsState.GetPosition()
		if os.Getenv("DUG_PIT_TRACE") != "" && executor.currentStep >= 39 && executor.currentStep <= 43 && tick < 330 {
			velocity := executor.physicsState.Velocity()
			t.Logf("trace %4d pos (%.3f,%.3f,%.3f) vel (%.3f,%.3f,%.3f) step %d ground=%t", tick, position.X, position.Y, position.Z, velocity.X, velocity.Y, velocity.Z, executor.currentStep, executor.physicsState.OnGround())
		}
		if tick%100 == 0 {
			t.Logf("tick %4d at (%.2f,%.2f,%.2f) step %d/%d complete=%t err=%v", tick, position.X, position.Y, position.Z, executor.currentStep, len(path.Steps), status.Complete, status.Err)
		}
		last = position
		if status.Complete || status.Err != nil {
			t.Logf("tick %4d finished at (%.2f,%.2f,%.2f) complete=%t err=%v", tick, position.X, position.Y, position.Z, status.Complete, status.Err)
			break
		}
	}
	require.NoError(t, status.Err)
	require.True(t, status.Complete, "the route out of the pit should complete within a minute; stalled at %v", last)
	require.Less(t, math.Hypot(last.X-(goal.X+0.5), last.Z-(goal.Z+0.5)), 1.0)
}
