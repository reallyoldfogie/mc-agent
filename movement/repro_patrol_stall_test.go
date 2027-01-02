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

// patrolStallWorld is the real terrain around RSIHierRecu-2's 2027-01-01
// 19:42 buried_patrol stall (pathfinding/testdata/patrol_stall_bot2_20270101.txt,
// read from the server's region file). Every listed cell collides as a full
// block; unlisted cells in the box are air; outside the box is solid below
// the surface and air above it.
type patrolStallWorld struct {
	*MockWorld
	mu    sync.RWMutex
	solid map[[3]int]bool
	lava  map[[3]int]bool
}

const (
	patrolStallMinX, patrolStallMaxX = 495, 512
	patrolStallMinY, patrolStallMaxY = 106, 121
	patrolStallMinZ, patrolStallMaxZ = -93, -76
)

func (world *patrolStallWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	return world.GetBlockStatus(int(math.Floor(x)), int(math.Floor(y)), int(math.Floor(z)))
}

func (world *patrolStallWorld) GetBlockStatus(x, y, z int) (uint32, bool) {
	inside := x >= patrolStallMinX && x <= patrolStallMaxX && y >= patrolStallMinY && y <= patrolStallMaxY && z >= patrolStallMinZ && z <= patrolStallMaxZ
	if !inside {
		if y >= 120 {
			return 0, true
		}
		return 1, true
	}
	world.mu.RLock()
	defer world.mu.RUnlock()
	if world.lava[[3]int{x, y, z}] {
		return dropTestLava, true
	}
	if world.solid[[3]int{x, y, z}] {
		return dropTestStone, true
	}
	return 0, true
}

func (world *patrolStallWorld) dig(cell [3]int) {
	world.mu.Lock()
	delete(world.solid, cell)
	world.mu.Unlock()
}

func loadPatrolStallWorld(t *testing.T) *patrolStallWorld {
	t.Helper()
	world := &patrolStallWorld{MockWorld: NewMockWorld(), solid: make(map[[3]int]bool), lava: make(map[[3]int]bool)}
	file, err := os.Open("../pathfinding/testdata/patrol_stall_bot2_20270101.txt")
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
		world.solid[[3]int{x, y, z}] = true
	}
	require.NoError(t, scanner.Err())
	return world
}

// replayPatrolStall drives the live stall's route (pathfinding's
// TestPatrolStallPlansTheLiveRoute, saved to testdata) through the physics
// executor from the exact spot the live bot stalled at,
// (503.4999999999997,114,-84.29556749701666): its hitbox rests on the edge of
// stone (503,113,-84) beside the 1-block hole (503,113,-85) that the route's
// step 1 Descend drops into. Mining is an instant dig. It ticks at the real
// 50 ms rate for one live StepTimeout (jump settle and stuck timing are
// wall-clock). lava, if set, turns that cell to lava (dangerous, passable).
func replayPatrolStall(t *testing.T, standingSneak bool, lava *[3]int) {
	encoded, err := os.ReadFile("testdata/patrol_stall_bot2_path.json")
	require.NoError(t, err)
	var path models.Path
	require.NoError(t, json.Unmarshal(encoded, &path))
	require.True(t, path.Found)

	world := loadPatrolStallWorld(t)
	executor := createTestPhysicsExecutor()
	executor.world = world
	executor.shapeProvider = &dropTestShapes{}
	if lava != nil {
		world.lava[*lava] = true
	}
	executor.SetMineCallback(func(_ context.Context, block models.V3) error {
		world.dig([3]int{int(math.Floor(block.X)), int(math.Floor(block.Y)), int(math.Floor(block.Z))})
		return nil
	})
	t.Cleanup(executor.ClearPath)
	executor.SetStandingSneak(standingSneak)

	executor.physicsState.SetPosition(models.V3{X: 503.4999999999997, Y: 114, Z: -84.29556749701666}, 180, 0, true)
	for range 10 {
		executor.tick()
		time.Sleep(50 * time.Millisecond)
	}

	status, err := executor.BeginSegmentNavigation(context.Background(), &path)
	require.NoError(t, err)
	goal := path.Steps[len(path.Steps)-1].Position
	const maxTicks = 20 * 15
	var position models.V3
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	tick := 1
	for ; tick <= maxTicks; tick++ {
		<-ticker.C
		executor.tick()
		status = executor.SegmentNavigationStatus(status.ID)
		position, _, _, _ = executor.physicsState.GetPosition()
		if os.Getenv("PATROL_STALL_TRACE") != "" && (tick < 30 || tick%20 == 0) {
			t.Logf("tick %3d at (%.3f,%.3f,%.3f) step %d/%d ground=%t", tick, position.X, position.Y, position.Z, executor.currentStep, len(path.Steps), executor.physicsState.OnGround())
		}
		if status.Complete || status.Err != nil {
			break
		}
	}
	t.Logf("after %d ticks at (%.2f,%.2f,%.2f) step %d/%d complete=%t err=%v", tick, position.X, position.Y, position.Z, executor.currentStep, len(path.Steps), status.Complete, status.Err)
	if lava != nil {
		require.False(t, status.Complete, "route must not finish through the lava-floored hole")
		require.GreaterOrEqual(t, position.Y, 114.0, "bot must stay on its ledge above the lava")
		return
	}
	require.NoError(t, status.Err)
	require.True(t, status.Complete, "route should finish within one StepTimeout; stuck at step %d", executor.currentStep)
	require.Less(t, math.Hypot(position.X-(goal.X+0.5), position.Z-(goal.Z+0.5)), 1.0)
}

// TestPatrolStallExecutesFromTheLiveSpot: without sneak the route completes
// in about 2.5 s, so terrain, route and walking are not the problem.
func TestPatrolStallExecutesFromTheLiveSpot(t *testing.T) {
	replayPatrolStall(t, false, nil)
}

// TestPatrolStallExecutesWhileStandingSneak replays the live stall with the
// RL policy's standing sneak set (start_sneak; that episode used it 3
// times). Before applyStandingSneak, path following kept sneaking through
// the Descend, the sneak edge clamp held the bot at z -84.30 (hitbox edge on
// the block edge) and it never dropped into the hole: step 1/8 for the whole
// StepTimeout without an error, as live (step=1/8, recoveries=8, same
// position). The hole's drop is safe, so the sneak now lifts for it.
func TestPatrolStallExecutesWhileStandingSneak(t *testing.T) {
	replayPatrolStall(t, true, nil)
}

// TestPatrolStallHoldsLedgeAboveLava: the same route, standing sneak on,
// with the hole's floor turned to lava. The bot must stay on its ledge. Today
// the executor's own terrain check rejects the Descend first ("no longer
// valid in observed terrain"); applyStandingSneak keeping the sneak on an
// unsafe drop (TestApplyStandingSneak) is the second guard.
func TestPatrolStallHoldsLedgeAboveLava(t *testing.T) {
	replayPatrolStall(t, true, &[3]int{503, 112, -85})
}
