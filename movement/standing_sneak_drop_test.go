package movement

import (
	"math"
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	"github.com/stretchr/testify/require"
)

const (
	dropTestStone uint32 = 1
	dropTestLava  uint32 = 2
	dropTestWater uint32 = 3
)

// dropTestShapes is MockShapeProvider with lava (dangerous, passable) and
// water (passable) block IDs.
type dropTestShapes struct{ MockShapeProvider }

func (dropTestShapes) IsPassable(block uint32) bool {
	return block == 0 || block == dropTestLava || block == dropTestWater
}
func (dropTestShapes) IsDangerous(block uint32) bool { return block == dropTestLava }
func (dropTestShapes) IsLava(block uint32) bool      { return block == dropTestLava }
func (dropTestShapes) IsWater(block uint32) bool     { return block == dropTestWater }
func (dropTestShapes) IsFluid(block uint32) bool {
	return block == dropTestLava || block == dropTestWater
}

// dropTestWorld is stone below y 64 and air from y 64 up, all loaded,
// with per-cell overrides and unloaded cells.
type dropTestWorld struct {
	*MockWorld
	cells    map[[3]int]uint32
	unloaded map[[3]int]bool
}

func newDropTestWorld() *dropTestWorld {
	return &dropTestWorld{MockWorld: NewMockWorld(), cells: map[[3]int]uint32{}, unloaded: map[[3]int]bool{}}
}

func (world *dropTestWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	return world.GetBlockStatus(int(math.Floor(x)), int(math.Floor(y)), int(math.Floor(z)))
}

func (world *dropTestWorld) GetBlockStatus(x, y, z int) (uint32, bool) {
	cell := [3]int{x, y, z}
	if world.unloaded[cell] {
		return 0, false
	}
	if block, ok := world.cells[cell]; ok {
		return block, true
	}
	if y < 64 {
		return dropTestStone, true
	}
	return 0, true
}

// hole digs column (1, bottom..63, 0) out to air, so a bot standing at
// (0.5, 64, 0.5) has a hole east of it whose floor is bottom-1.
func (world *dropTestWorld) hole(bottom int) {
	for y := bottom; y < 64; y++ {
		world.cells[[3]int{1, y, 0}] = 0
	}
}

// TestApplyStandingSneak covers which steps keep the RL standing sneak
// during path following: every step except climbs, and except a step down
// into a lower block whose drop is safe, where the sneak edge clamp would
// hold the bot at the ledge (TestPatrolStallExecutesWhileStandingSneak).
func TestApplyStandingSneak(t *testing.T) {
	at := models.V3{X: 0.5, Y: 64, Z: 0.5}
	descend := pathfinding.PathStep{Position: models.V3{X: 1, Y: 63, Z: 0}, Movement: pathfinding.Descend}

	cases := []struct {
		name    string
		sneak   bool
		step    pathfinding.PathStep
		world   func(*dropTestWorld)
		applied bool
	}{
		{name: "not requested", sneak: false, step: descend, world: func(w *dropTestWorld) { w.hole(63) }, applied: false},
		{name: "level traverse keeps sneak", sneak: true, step: pathfinding.PathStep{Position: models.V3{X: 1, Y: 64, Z: 0}, Movement: pathfinding.Traverse}, applied: true},
		{name: "ascend keeps sneak", sneak: true, step: pathfinding.PathStep{Position: models.V3{X: 1, Y: 65, Z: 0}, Movement: pathfinding.AscendJump}, applied: true},
		{name: "climb never sneaks", sneak: true, step: pathfinding.PathStep{Position: models.V3{X: 0, Y: 63, Z: 0}, Movement: pathfinding.Climb}, applied: false},
		{name: "safe 1-block descend lifts sneak", sneak: true, step: descend, world: func(w *dropTestWorld) { w.hole(63) }, applied: false},
		{name: "safe 3-block drop lifts sneak", sneak: true, step: pathfinding.PathStep{Position: models.V3{X: 1, Y: 61, Z: 0}, Movement: pathfinding.Descend}, world: func(w *dropTestWorld) { w.hole(61) }, applied: false},
		{name: "drop deeper than a damage-free fall keeps sneak", sneak: true, step: descend, world: func(w *dropTestWorld) { w.hole(59) }, applied: true},
		{name: "deep drop into water lifts sneak", sneak: true, step: descend, world: func(w *dropTestWorld) {
			w.hole(56)
			w.cells[[3]int{1, 56, 0}] = dropTestWater
		}, applied: false},
		{name: "lava landing keeps sneak", sneak: true, step: descend, world: func(w *dropTestWorld) {
			w.hole(63)
			w.cells[[3]int{1, 62, 0}] = dropTestLava
		}, applied: true},
		{name: "lava in the target cell keeps sneak", sneak: true, step: descend, world: func(w *dropTestWorld) {
			w.hole(63)
			w.cells[[3]int{1, 63, 0}] = dropTestLava
		}, applied: true},
		{name: "lava at head height keeps sneak", sneak: true, step: descend, world: func(w *dropTestWorld) {
			w.hole(63)
			w.cells[[3]int{1, 65, 0}] = dropTestLava
		}, applied: true},
		{name: "unloaded landing keeps sneak", sneak: true, step: descend, world: func(w *dropTestWorld) {
			w.hole(63)
			w.unloaded[[3]int{1, 62, 0}] = true
		}, applied: true},
		{name: "target still solid keeps sneak", sneak: true, step: pathfinding.PathStep{Position: models.V3{X: 1, Y: 63, Z: 0}, Movement: pathfinding.MineDownDiagonal}, applied: true},
		{name: "mined-out target lifts sneak", sneak: true, step: pathfinding.PathStep{Position: models.V3{X: 1, Y: 63, Z: 0}, Movement: pathfinding.MineDownDiagonal}, world: func(w *dropTestWorld) { w.hole(63) }, applied: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			world := newDropTestWorld()
			if tc.world != nil {
				tc.world(world)
			}
			executor := createTestPhysicsExecutor()
			executor.world = world
			executor.shapeProvider = &dropTestShapes{}
			executor.SetStandingSneak(tc.sneak)
			require.Equal(t, tc.applied, executor.applyStandingSneak(tc.step, at))
		})
	}
}
