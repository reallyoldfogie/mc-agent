package agent

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ledgeTestWorld is a minimal models.World stub for
// checkLedgeDangerAfterKnockback's tests - only GetBlockStatus is
// actually consulted by physics.PredictFallDistance/GetDropSafety (see
// fall_damage.go), every other method is a trivial zero-value stub,
// mirroring find_visible_blocks_test.go's own raceWorld convention for
// satisfying this same large interface.
type ledgeTestWorld struct {
	// solid holds every (x, y, z) column coordinate that is solid ground
	// (testStoneStateID); everything else reads back as air (state 0).
	solid map[[3]int]bool
}

func newLedgeTestWorld() *ledgeTestWorld {
	return &ledgeTestWorld{solid: map[[3]int]bool{}}
}

// setGround marks (x, y, z) as solid ground.
func (w *ledgeTestWorld) setGround(x, y, z int) {
	w.solid[[3]int{x, y, z}] = true
}

const ledgeTestStoneStateID = uint32(1)

func (w *ledgeTestWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	return w.GetBlockStatus(int(x), int(y), int(z))
}
func (w *ledgeTestWorld) GetBlockStatus(x, y, z int) (uint32, bool) {
	if w.solid[[3]int{x, y, z}] {
		return ledgeTestStoneStateID, true
	}
	return 0, true
}
func (w *ledgeTestWorld) GetEntitiesInRange(models.AABB) []models.EntityBounds { return nil }
func (w *ledgeTestWorld) GetWorldAge() (int64, bool)                           { return 0, false }
func (w *ledgeTestWorld) GetTimeOfDay() (int64, bool)                          { return 0, false }
func (w *ledgeTestWorld) SetWorldTime(worldAge, timeOfDay int64)               {}
func (w *ledgeTestWorld) GetLightLevel(x, y, z int) (uint8, uint8, bool)       { return 0, 0, false }
func (w *ledgeTestWorld) GetBiomeAt(x, y, z int) (uint32, bool)                { return 0, false }
func (w *ledgeTestWorld) GetWorldBorder() (models.WorldBorder, bool) {
	return models.WorldBorder{}, false
}
func (w *ledgeTestWorld) SetWorldBorder(models.WorldBorder)                      {}
func (w *ledgeTestWorld) SetWorldBorderCenter(x, z float64)                      {}
func (w *ledgeTestWorld) SetWorldBorderSize(diameter float64)                    {}
func (w *ledgeTestWorld) SetWorldBorderLerpSize(oldD, newD float64, speed int64) {}
func (w *ledgeTestWorld) SetWorldBorderWarningDelay(warningTimeTicks int32)      {}
func (w *ledgeTestWorld) SetWorldBorderWarningDistance(warningBlocks int32)      {}
func (w *ledgeTestWorld) GetDifficulty() (uint8, bool, bool)                     { return 0, false, false }
func (w *ledgeTestWorld) SetDifficulty(difficulty uint8, locked bool)            {}
func (w *ledgeTestWorld) Reset()                                                 {}
func (w *ledgeTestWorld) GetHeightBounds() (minY, maxY int32)                    { return -64, 319 }
func (w *ledgeTestWorld) SetHeightBounds(minY, maxY int32)                       {}

// ledgeTestShapeMgr is a minimal models.BlockShapeManager stub -
// IsPassable is the only method checkLedgeDangerAfterKnockback's call
// path actually consults (via GetLandingBlock/GetDamageReduction in
// fall_damage.go); every other method returns a safe, inert default.
type ledgeTestShapeMgr struct{}

func (ledgeTestShapeMgr) GetCollisionBoxes(blockStateID uint32, x, y, z int) []models.AABB {
	return nil
}
func (ledgeTestShapeMgr) IsPassable(blockStateID uint32) bool                  { return blockStateID == 0 }
func (ledgeTestShapeMgr) IsSolid(blockStateID uint32) bool                     { return blockStateID != 0 }
func (ledgeTestShapeMgr) GetStandingSurfaceHeight(blockStateID uint32) float64 { return 1.0 }
func (ledgeTestShapeMgr) IsClimbable(blockStateID uint32) bool                 { return false }
func (ledgeTestShapeMgr) IsFluid(blockStateID uint32) bool                     { return false }
func (ledgeTestShapeMgr) IsWater(blockStateID uint32) bool                     { return false }
func (ledgeTestShapeMgr) IsLava(blockStateID uint32) bool                      { return false }
func (ledgeTestShapeMgr) IsDangerous(blockStateID uint32) bool                 { return false }
func (ledgeTestShapeMgr) IsMagma(blockStateID uint32) bool                     { return false }
func (ledgeTestShapeMgr) IsDoorLike(blockStateID uint32) bool                  { return false }
func (ledgeTestShapeMgr) IsFenceLike(blockStateID uint32) bool                 { return false }
func (ledgeTestShapeMgr) IsSlab(blockStateID uint32) bool                      { return false }
func (ledgeTestShapeMgr) IsStair(blockStateID uint32) bool                     { return false }
func (ledgeTestShapeMgr) IsLogOrLeaf(blockStateID uint32) bool                 { return false }
func (ledgeTestShapeMgr) IsHayBale(blockStateID uint32) bool                   { return false }
func (ledgeTestShapeMgr) IsBed(blockStateID uint32) bool                       { return false }
func (ledgeTestShapeMgr) IsHoneyBlock(blockStateID uint32) bool                { return false }
func (ledgeTestShapeMgr) IsSlimeBlock(blockStateID uint32) bool                { return false }
func (ledgeTestShapeMgr) IsPowderSnow(blockStateID uint32) bool                { return false }
func (ledgeTestShapeMgr) IsCobweb(blockStateID uint32) bool                    { return false }
func (ledgeTestShapeMgr) IsScaffolding(blockStateID uint32) bool               { return false }
func (ledgeTestShapeMgr) IsIce(blockStateID uint32) bool                       { return false }
func (ledgeTestShapeMgr) IsBlueIce(blockStateID uint32) bool                   { return false }
func (ledgeTestShapeMgr) BlockName(blockStateID uint32) string                 { return "" }
func (ledgeTestShapeMgr) FullBlockName(blockStateID uint32) string             { return "" }
func (ledgeTestShapeMgr) GetBlockProperties(blockStateID uint32) map[string]string {
	return nil
}
func (ledgeTestShapeMgr) GetMiningInfo(blockStateID uint32) (float64, []string, bool) {
	return 0, nil, false
}
func (ledgeTestShapeMgr) GetWaterFlowDirection(x, y, z int, world models.World) models.V3 {
	return models.V3{}
}
func (ledgeTestShapeMgr) GetWaterFlowSpeed(blockStateID uint32) float64 { return 0 }

// fakeLedgeRecoveryExecutor records TriggerLedgeRecovery calls, standing
// in for movement.PhysicsMovementExecutor's own implementation - see
// ledgeRecoveryExecutor's own doc comment for why this is a separate,
// optional type assertion rather than a models.MovementExecutor method.
type fakeLedgeRecoveryExecutor struct {
	fakeMoveExec
	triggered    bool
	awayX, awayZ float64
}

func (f *fakeLedgeRecoveryExecutor) TriggerLedgeRecovery(awayX, awayZ float64) {
	f.triggered = true
	f.awayX, f.awayZ = awayX, awayZ
}

func newLedgeTestAgent(t *testing.T) (*agent, *fakeLedgeRecoveryExecutor) {
	agentInt, err := New(models.AgentConfig{Version: "1.21.11", Address: "127.0.0.1:25565", Name: "LedgeTest"})
	require.NoError(t, err)
	a := agentInt.(*agent)
	require.NoError(t, a.Init(context.Background()))

	exec := &fakeLedgeRecoveryExecutor{}
	a.SetMovementExecutor(exec)
	return a, exec
}

// TestCheckLedgeDangerAfterKnockback_TriggersRecoveryTowardSafety sets
// solid ground directly under the bot but a void beyond
// ledgeDangerLookahead in the knockback's own +X direction - a
// DropLethal fall - and confirms TriggerLedgeRecovery fires with the
// opposite (-X) retreat direction.
func TestCheckLedgeDangerAfterKnockback_TriggersRecoveryTowardSafety(t *testing.T) {
	a, exec := newLedgeTestAgent(t)
	world := newLedgeTestWorld()
	world.setGround(0, 63, 0) // ground right under the bot
	a.worldMgr = world
	a.shapeMgr = ledgeTestShapeMgr{}
	a.UpdatePosition(models.V3{X: 0, Y: 64, Z: 0}, 0, 0)

	a.checkLedgeDangerAfterKnockback(1.0, 0.0) // knockback purely in +X

	require.True(t, exec.triggered, "a lethal void ahead must trigger ledge recovery")
	assert.Less(t, exec.awayX, 0.0, "retreat must point away from the knockback's own +X direction")
	assert.InDelta(t, 0, exec.awayZ, 1e-9)
}

// TestCheckLedgeDangerAfterKnockback_NoOpOnSafeGround confirms solid
// ground all the way through the lookahead point never triggers
// recovery - a safe, ordinary knockback.
func TestCheckLedgeDangerAfterKnockback_NoOpOnSafeGround(t *testing.T) {
	a, exec := newLedgeTestAgent(t)
	world := newLedgeTestWorld()
	for x := -1; x <= 5; x++ {
		world.setGround(x, 63, 0)
	}
	a.worldMgr = world
	a.shapeMgr = ledgeTestShapeMgr{}
	a.UpdatePosition(models.V3{X: 0, Y: 64, Z: 0}, 0, 0)

	a.checkLedgeDangerAfterKnockback(1.0, 0.0)

	assert.False(t, exec.triggered, "continuous ground ahead must never trigger ledge recovery")
}

// TestCheckLedgeDangerAfterKnockback_NoOpOnPurelyVerticalKnockback
// confirms a knockback with no horizontal component (e.g. launched
// straight up) is a harmless no-op, not a crash or a spurious trigger -
// there is no horizontal direction to project a lookahead point along.
func TestCheckLedgeDangerAfterKnockback_NoOpOnPurelyVerticalKnockback(t *testing.T) {
	a, exec := newLedgeTestAgent(t)
	world := newLedgeTestWorld() // no ground anywhere - would be lethal if checked
	a.worldMgr = world
	a.shapeMgr = ledgeTestShapeMgr{}
	a.UpdatePosition(models.V3{X: 0, Y: 64, Z: 0}, 0, 0)

	a.checkLedgeDangerAfterKnockback(0, 0)

	assert.False(t, exec.triggered, "a purely vertical knockback has no horizontal ledge to check")
}
