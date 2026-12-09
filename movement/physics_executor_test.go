package movement

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	"github.com/reallyoldfogie/mc-agent/physics"
)

// MockWorld implements models.World for testing.
type MockWorld struct {
	mu        sync.RWMutex
	blocks    map[[3]int]uint32
	worldAge  int64 // -1 = not initialized
	timeOfDay int64 // -1 = not initialized
}

func NewMockWorld() *MockWorld {
	return &MockWorld{
		blocks:    make(map[[3]int]uint32),
		worldAge:  -1,
		timeOfDay: -1,
	}
}

func (mw *MockWorld) GetBlockStatus(x, y, z int) (uint32, bool) {
	val, found := mw.blocks[[3]int{x, y, z}]
	return val, found
}

func (mw *MockWorld) SetBlock(x, y, z int, blockState uint32) {
	mw.blocks[[3]int{x, y, z}] = blockState
}

func (mw *MockWorld) GetEntitiesInRange(bb physics.AABB) []models.EntityBounds {
	return []models.EntityBounds{} // No entities in mock world
}

func (mw *MockWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	return 0, true // Not used in physics executor tests
}

func (mw *MockWorld) GetWorldAge() (int64, bool) {
	mw.mu.RLock()
	defer mw.mu.RUnlock()
	if mw.worldAge < 0 {
		return 0, false
	}
	return mw.worldAge, true
}

func (mw *MockWorld) GetTimeOfDay() (int64, bool) {
	mw.mu.RLock()
	defer mw.mu.RUnlock()
	if mw.timeOfDay < 0 {
		return 0, false
	}
	return mw.timeOfDay, true
}

func (mw *MockWorld) SetWorldTime(worldAge, timeOfDay int64) {
	mw.mu.Lock()
	defer mw.mu.Unlock()
	mw.worldAge = worldAge
	mw.timeOfDay = timeOfDay
}

// GetLightLevel, GetBiomeAt, and the world-border/difficulty accessors below
// are stubbed to keep MockWorld satisfying models.World post-merge — real
// implementations deferred, see docs/plans/WORLD_STRUCT_CONSOLIDATION.md.

func (mw *MockWorld) GetLightLevel(x, y, z int) (skyLight, blockLight uint8, loaded bool) {
	return 0, 0, false
}

func (mw *MockWorld) GetBiomeAt(x, y, z int) (biomeID uint32, loaded bool) {
	return 0, false
}

func (mw *MockWorld) GetWorldBorder() (models.WorldBorder, bool) {
	return models.WorldBorder{}, false
}

func (mw *MockWorld) SetWorldBorder(b models.WorldBorder)                    {}
func (mw *MockWorld) SetWorldBorderCenter(x, z float64)                      {}
func (mw *MockWorld) SetWorldBorderSize(diameter float64)                    {}
func (mw *MockWorld) SetWorldBorderLerpSize(oldD, newD float64, speed int64) {}
func (mw *MockWorld) SetWorldBorderWarningDelay(warningTimeTicks int32)      {}
func (mw *MockWorld) SetWorldBorderWarningDistance(warningBlocks int32)      {}

func (mw *MockWorld) GetDifficulty() (difficulty uint8, locked bool, ok bool) {
	return 0, false, false
}

func (mw *MockWorld) SetDifficulty(difficulty uint8, locked bool) {}

func (mw *MockWorld) Reset() {}

func (mw *MockWorld) GetHeightBounds() (minY, maxY int32) { return -64, 319 }

func (mw *MockWorld) SetHeightBounds(minY, maxY int32) {}

// MockShapeProvider implements physics.BlockShapeProvider for testing
type MockShapeProvider struct{}

func (msp *MockShapeProvider) GetCollisionBoxes(blockStateID uint32, x, y, z int) []physics.AABB {
	if blockStateID == 0 {
		// Air - no collision
		return []physics.AABB{}
	}
	// Solid block - full 1x1x1 collision box
	return []physics.AABB{
		{
			X:       physics.MinMax{Min: float64(x), Max: float64(x) + 1},
			Y:       physics.MinMax{Min: float64(y), Max: float64(y) + 1},
			Z:       physics.MinMax{Min: float64(z), Max: float64(z) + 1},
			BlockID: blockStateID,
		},
	}
}

func (msp *MockShapeProvider) IsPassable(blockStateID uint32) bool {
	return blockStateID == 0 // Only air (0) is passable
}

func (msp *MockShapeProvider) IsSolid(blockStateID uint32) bool {
	return blockStateID != 0
}

func (msp *MockShapeProvider) GetStandingSurfaceHeight(blockStateID uint32) float64 {
	if blockStateID == 0 {
		return 0
	}
	return 1.0
}

func (msp *MockShapeProvider) IsClimbable(blockStateID uint32) bool {
	return false // No climbable blocks in mock
}

func (msp *MockShapeProvider) IsFluid(blockStateID uint32) bool {
	return false // No fluid blocks in mock
}

func (msp *MockShapeProvider) IsWater(blockStateID uint32) bool {
	return false // No water blocks in mock
}

func (msp *MockShapeProvider) IsLava(blockStateID uint32) bool {
	return false // No lava blocks in mock
}

func (msp *MockShapeProvider) IsDangerous(blockStateID uint32) bool {
	return false // No dangerous blocks in mock
}

func (msp *MockShapeProvider) IsMagma(blockStateID uint32) bool {
	return false // No magma blocks in mock
}

func (msp *MockShapeProvider) IsDoorLike(blockStateID uint32) bool {
	return false // No door-like blocks in mock
}

func (msp *MockShapeProvider) IsFenceLike(blockStateID uint32) bool {
	return false // No fence-like blocks in mock
}

func (msp *MockShapeProvider) IsSlab(blockStateID uint32) bool {
	return false // No slabs in mock
}

func (msp *MockShapeProvider) IsStair(blockStateID uint32) bool {
	return false // No stairs in mock
}

func (msp *MockShapeProvider) IsLogOrLeaf(blockStateID uint32) bool {
	return false // No logs or leaves in mock
}

func (msp *MockShapeProvider) IsHayBale(blockStateID uint32) bool {
	return false // No hay bales in mock
}

func (msp *MockShapeProvider) IsBed(blockStateID uint32) bool {
	return false // No beds in mock
}

func (msp *MockShapeProvider) IsHoneyBlock(blockStateID uint32) bool {
	return false // No honey blocks in mock
}

func (msp *MockShapeProvider) IsSlimeBlock(blockStateID uint32) bool {
	return false // No slime blocks in mock
}

func (msp *MockShapeProvider) IsPowderSnow(blockStateID uint32) bool {
	return false // No powder snow in mock
}

func (msp *MockShapeProvider) IsCobweb(blockStateID uint32) bool {
	return false // No cobwebs in mock
}

func (msp *MockShapeProvider) IsScaffolding(blockStateID uint32) bool {
	return false // No scaffolding in mock
}

func (msp *MockShapeProvider) IsIce(blockStateID uint32) bool {
	return false // No ice in mock
}

func (msp *MockShapeProvider) IsBlueIce(blockStateID uint32) bool {
	return false // No blue ice in mock
}

func (msp *MockShapeProvider) BlockName(blockStateID uint32) string {
	if blockStateID == 0 {
		return "minecraft:air"
	}
	return "minecraft:stone"
}

func (msp *MockShapeProvider) FullBlockName(blockStateID uint32) string {
	return msp.BlockName(blockStateID)
}

func (msp *MockShapeProvider) GetBlockProperties(blockStateID uint32) map[string]string {
	return map[string]string{}
}

func (msp *MockShapeProvider) GetWaterFlowSpeed(blockStateID uint32) float64 {
	return 0.0 // No water in mock
}

func (msp *MockShapeProvider) GetWaterFlowDirection(x, y, z int, world models.World) models.V3 {
	return models.V3{} // No water flow in mock
}

// undiggableMockStateID is a sentinel (bedrock/obsidian stand-in) used by
// TestMineThroughCornerTargets_SkipsAnUndiggableCorner - every other solid
// state ID in these tests (just 1, "Stone") stays diggable.
const undiggableMockStateID = 2

func (msp *MockShapeProvider) GetMiningInfo(blockStateID uint32) (float64, []string, bool) {
	if blockStateID == 0 {
		return 0, nil, false
	}
	if blockStateID == undiggableMockStateID {
		return -1, nil, false
	}
	return 1.5, []string{"mineable/pickaxe"}, true
}

// Test helper: Create physics executor for testing
func createTestPhysicsExecutor() *PhysicsMovementExecutor {
	// Mock position tracking
	currentX, currentY, currentZ := 0.0, 64.0, 0.0
	var currentYaw, currentPitch float64 = 0.0, 0.0
	var entityID int32 = 1

	getBotPos := func() (models.V3, float64, float64, bool) {
		return models.V3{X: currentX, Y: currentY, Z: currentZ}, currentYaw, currentPitch, true
	}

	setBotPos := func(pos models.V3, yaw, pitch float64) {
		currentX, currentY, currentZ = pos.X, pos.Y, pos.Z
		currentYaw, currentPitch = yaw, pitch
	}

	getBotEntityID := func() int32 {
		return entityID
	}

	world := NewMockWorld()
	shapeProvider := &MockShapeProvider{}

	// Build a solid world floor at Y=63 (bot starts at Y=64, standing on Y=63 ground)
	// Also add blocks below to prevent falling through
	for x := -20; x <= 20; x++ {
		for z := -20; z <= 20; z++ {
			for y := 0; y <= 63; y++ {
				world.SetBlock(x, y, z, 1) // Stone
			}
		}
	}

	return NewPhysicsMovementExecutor(
		context.Background(),
		nil, // client (nil for test mode)
		nil, // packetMgr (nil for test mode)
		getBotPos,
		setBotPos,
		getBotEntityID,
		world,
		shapeProvider,
		nil,
	)
}

// TestPhysicsExecutor_Creation tests that executor is created correctly
func TestPhysicsExecutor_Creation(t *testing.T) {
	exec := createTestPhysicsExecutor()

	if exec == nil {
		t.Fatal("Failed to create physics executor")
	}

	if exec.physicsState == nil {
		t.Error("Physics state not initialized")
	}

	if exec.inputGen == nil {
		t.Error("Input generator not initialized")
	}

	if exec.tickRate != 50*time.Millisecond {
		t.Errorf("Unexpected tick rate: %v (expected 50ms)", exec.tickRate)
	}
}

// TestPhysicsExecutor_InitialPosition tests that initial position is set correctly
func TestPhysicsExecutor_InitialPosition(t *testing.T) {
	exec := createTestPhysicsExecutor()

	pos, yaw, pitch, _ := exec.physicsState.GetPosition()

	if pos.X != 0 || pos.Y != 64 || pos.Z != 0 {
		t.Errorf("Initial position incorrect: (%.1f, %.1f, %.1f), expected (0, 64, 0)",
			pos.X, pos.Y, pos.Z)
	}

	if yaw != 0 || pitch != 0 {
		t.Errorf("Initial rotation incorrect: yaw=%.1f pitch=%.1f, expected (0, 0)", yaw, pitch)
	}
}

// TestPhysicsExecutor_SyncWithServer tests server position correction
func TestPhysicsExecutor_SyncWithServer(t *testing.T) {
	exec := createTestPhysicsExecutor()

	// Initial position
	pos, _, _, _ := exec.physicsState.GetPosition()
	if pos.X != 0 {
		t.Errorf("Initial X should be 0, got %.1f", pos.X)
	}

	// Simulate server correction
	exec.SyncWithServer(5.0, 64.0, 5.0, 90.0, 0.0, true)

	// Verify position updated
	pos, yaw, pitch, onGround := exec.physicsState.GetPosition()
	if pos.X != 5.0 || pos.Y != 64.0 || pos.Z != 5.0 {
		t.Errorf("Position after sync incorrect: (%.1f, %.1f, %.1f), expected (5, 64, 5)",
			pos.X, pos.Y, pos.Z)
	}

	if yaw != 90.0 {
		t.Errorf("Yaw after sync incorrect: %.1f, expected 90", yaw)
	}

	if pitch != 0.0 {
		t.Errorf("Pitch after sync incorrect: %.1f, expected 0", pitch)
	}

	if !onGround {
		t.Error("OnGround should be true after sync")
	}

	// Verify velocity was reset
	vel := exec.physicsState.GetVelocity()
	if vel.X != 0 || vel.Y != 0 || vel.Z != 0 {
		t.Errorf("Velocity should be reset after sync, got (%.3f, %.3f, %.3f)",
			vel.X, vel.Y, vel.Z)
	}
}

// TestPhysicsExecutor_PredictionErrorTracking tests prediction error monitoring
func TestPhysicsExecutor_PredictionErrorTracking(t *testing.T) {
	exec := createTestPhysicsExecutor()

	// Initially no errors
	avgError := exec.GetAveragePredictionError()
	if avgError != 0 {
		t.Errorf("Initial average error should be 0, got %.6f", avgError)
	}

	// Simulate a small correction (0.1 blocks in each axis)
	exec.SyncWithServer(0.1, 64.1, 0.1, 0, 0, true)

	// Error = 0.1² + 0.1² + 0.1² = 0.03
	avgError = exec.GetAveragePredictionError()
	expectedError := 0.1*0.1 + 0.1*0.1 + 0.1*0.1
	if avgError < expectedError-0.001 || avgError > expectedError+0.001 {
		t.Errorf("Average error incorrect: %.6f, expected %.6f", avgError, expectedError)
	}

	// Simulate multiple corrections
	for i := 0; i < 10; i++ {
		exec.SyncWithServer(
			float64(i)*0.1,
			64.0,
			float64(i)*0.1,
			0, 0, true,
		)
	}

	// Should have 11 errors tracked (1 initial + 10 in loop)
	if len(exec.predictionErrors) != 11 {
		t.Errorf("Should have 11 errors tracked, got %d", len(exec.predictionErrors))
	}
}

// TestPhysicsExecutor_ExecutePath_SimpleTraverse tests path execution
func TestPhysicsExecutor_ExecutePath_SimpleTraverse(t *testing.T) {
	exec := createTestPhysicsExecutor()

	// Reduce tick rate for faster testing
	exec.tickRate = 1 * time.Millisecond

	// Start continuous mode
	exec.Start()
	defer exec.Stop()

	// Create a simple 3-step path
	path := &pathfinding.Path{
		Steps: []pathfinding.PathStep{
			{Position: models.V3{X: 1, Y: 64, Z: 0}, Movement: pathfinding.Traverse, Cost: 1.0},
			{Position: models.V3{X: 2, Y: 64, Z: 0}, Movement: pathfinding.Traverse, Cost: 1.0},
			{Position: models.V3{X: 3, Y: 64, Z: 0}, Movement: pathfinding.Traverse, Cost: 1.0},
		},
		TotalCost: 3.0,
		StartPos:  models.V3{X: 0, Y: 64, Z: 0},
		GoalPos:   models.V3{X: 3, Y: 64, Z: 0},
		Found:     true,
	}

	// Execute path
	err := exec.ExecutePath(path)
	if err != nil {
		t.Fatalf("ExecutePath failed: %v", err)
	}

	// Check final position
	pos, _, _, _ := exec.physicsState.GetPosition()

	// Should be close to (3, 64, 0)
	deltaX := pos.X - 3.0
	deltaY := pos.Y - 64.0
	deltaZ := pos.Z - 0.0

	if deltaX*deltaX > 0.18*0.18 {
		t.Errorf("Final X position too far from target: %.2f (expected ~3.0)", pos.X)
	}

	if deltaY < -0.065 || deltaY > 0.08 {
		t.Errorf("Final Y position out of range: %.2f (expected ~64.0)", pos.Y)
	}

	if deltaZ*deltaZ > 0.18*0.18 {
		t.Errorf("Final Z position too far from target: %.2f (expected ~0.0)", pos.Z)
	}
}

// TestPhysicsExecutor_ExecutePath_NotFound tests handling of failed paths
func TestPhysicsExecutor_ExecutePath_NotFound(t *testing.T) {
	exec := createTestPhysicsExecutor()

	// Start continuous mode
	exec.Start()
	defer exec.Stop()

	// Create a path that wasn't found
	path := &pathfinding.Path{
		Steps:     []pathfinding.PathStep{},
		TotalCost: 0,
		StartPos:  models.V3{X: 0, Y: 64, Z: 0},
		GoalPos:   models.V3{X: 100, Y: 64, Z: 100},
		Found:     false,
	}

	// Execute path should fail
	err := exec.ExecutePath(path)
	if err == nil {
		t.Error("ExecutePath should fail for path not found")
	}
}

// TestExecutePathWithContext_TimeoutIsNotTreatedAsSuccess reproduces the
// bug found live, 2026-11-08/09 (docs/plans/21-buried-mining-success.md):
// a bot wedged trying to Descend one block kept "succeeding" every ~30s,
// forever, because ExecutePathWithContext's own internal per-step timeout
// (len(path.Steps)*30s) used to return nil instead of an error once it
// elapsed - every safety net downstream of this (rlenv's StuckTimeout and
// MaxConsecutiveStepTimeouts, both already fixed for every OTHER way a
// step can fail to make real progress) kept seeing a clean, error-free
// resolution and resetting back to 0, so none of them ever had a chance
// to end the episode. The tick loop is deliberately never started here -
// the path can never complete regardless of physics, isolating this
// ctx-deadline-exceeded branch from needing any particular simulated
// outcome.
func TestExecutePathWithContext_TimeoutIsNotTreatedAsSuccess(t *testing.T) {
	exec := createTestPhysicsExecutor()

	path := &pathfinding.Path{
		Steps: []pathfinding.PathStep{
			{Position: models.V3{X: 1, Y: 64, Z: 0}, Movement: pathfinding.Traverse, Cost: 1.0},
		},
		TotalCost: 1.0,
		StartPos:  models.V3{X: 0, Y: 64, Z: 0},
		GoalPos:   models.V3{X: 1, Y: 64, Z: 0},
		Found:     true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err := exec.ExecutePathWithContext(ctx, path)
	if err == nil {
		t.Fatal("ExecutePathWithContext timed out without the path ever completing, want a non-nil error - a timeout must not be reported as success")
	}
}

// TestPhysicsExecutor_Sprint tests sprint state management
func TestPhysicsExecutor_Sprint(t *testing.T) {
	exec := createTestPhysicsExecutor()

	// Initially not sprinting
	if exec.IsSprinting() {
		t.Error("Should not be sprinting initially")
	}

	// Note: We can't actually test StartSprinting/StopSprinting with nil client
	// because it will panic trying to send packets. The state management
	// is tested through movementPacketSender tests in executor_test.go
	// Just verify the IsSprinting method works
	// TODO: Need to add validation that changing the Sprint value is reflected by IsSprinting
}

// TestPhysicsExecutor_Sneak tests sneak state management. The previous
// version of this test (stale, not actually true of the current code)
// claimed StartSneaking/StopSneaking couldn't be exercised here because a
// nil client would panic — movementPacketSender.StartSneaking/StopSneaking
// (movement/movement_packet_sender.go) both explicitly check for a nil
// client first and just update their own isSneaking field directly in that
// case, exactly createTestPhysicsExecutor's own setup (client: nil) — so
// this is safe to test directly, and leaving it untested was the actual
// gap, not a real limitation.
func TestPhysicsExecutor_Sneak(t *testing.T) {
	exec := createTestPhysicsExecutor()

	// Initially not sneaking
	if exec.IsSneaking() {
		t.Error("Should not be sneaking initially")
	}

	if err := exec.StartSneaking(); err != nil {
		t.Fatalf("StartSneaking returned an error: %v", err)
	}
	if !exec.IsSneaking() {
		t.Error("Should be sneaking after StartSneaking")
	}

	if err := exec.StopSneaking(); err != nil {
		t.Fatalf("StopSneaking returned an error: %v", err)
	}
	if exec.IsSneaking() {
		t.Error("Should not be sneaking after StopSneaking")
	}
}

// TestIsClimbStepKind pins down the exact step-kind boundary
// generateNavigationInputsLocked's own call to isClimbStepKind depends on:
// an externally-requested standing sneak (StartSneaking) must never be
// honored for these five kinds specifically (sneaking prevents ladder
// descent — see isClimbStepKind's own doc comment), and must be honored
// for every other kind. Enumerating the complete step-kind list here turns
// that into an explicit, reviewable assertion that breaks loudly if a
// future step kind is added without a decision being made about which side
// of this boundary it belongs on, rather than silently defaulting to one
// side.
func TestIsClimbStepKind(t *testing.T) {
	climbKinds := map[pathfinding.MovementType]bool{
		pathfinding.Climb:        true,
		pathfinding.EnterClimb:   true,
		pathfinding.ExitClimb:    true,
		pathfinding.JumpToClimb:  true,
		pathfinding.Jump2ToClimb: true,
	}

	allKinds := []pathfinding.MovementType{
		pathfinding.Traverse, pathfinding.Sprint, pathfinding.AscendStairs, pathfinding.DescendStairs,
		pathfinding.AscendJump, pathfinding.Descend, pathfinding.Jump2,
		pathfinding.DiagonalTraverse, pathfinding.DiagonalAscend,
		pathfinding.Swim, pathfinding.WadeWater,
		pathfinding.Climb, pathfinding.EnterClimb, pathfinding.ExitClimb, pathfinding.JumpToClimb, pathfinding.Jump2ToClimb,
		pathfinding.SwimUp, pathfinding.SwimDown, pathfinding.ExitWater,
		pathfinding.Drop2North, pathfinding.Drop2South, pathfinding.Drop2East, pathfinding.Drop2West,
		pathfinding.TraverseNorthEast, pathfinding.TraverseNorthWest, pathfinding.TraverseSouthEast, pathfinding.TraverseSouthWest,
		pathfinding.Sneak, pathfinding.SneakThrough, pathfinding.SneakTraverse,
		pathfinding.MountVehicle, pathfinding.DismountVehicle, pathfinding.PlaceVehicle,
		pathfinding.VehicleTraverse, pathfinding.VehicleAscend, pathfinding.VehicleLavaTraverse,
		pathfinding.VehicleRailTraverse, pathfinding.VehicleSwim, pathfinding.VehicleFly3D,
		pathfinding.MineThrough, pathfinding.MineDown, pathfinding.MineDownDiagonal,
		pathfinding.MineNeighborFloor, pathfinding.MineUpDiagonal, pathfinding.MineNeighborRoof,
	}

	seen := make(map[pathfinding.MovementType]bool, len(allKinds))
	for _, kind := range allKinds {
		seen[kind] = true
		want := climbKinds[kind]
		if got := isClimbStepKind(kind); got != want {
			t.Errorf("isClimbStepKind(%v) = %v, want %v", kind, got, want)
		}
	}
	for kind := range climbKinds {
		if !seen[kind] {
			t.Errorf("climb kind %v missing from allKinds — test's own list is incomplete", kind)
		}
	}
}

// TestPhysicsExecutor_GetCurrentPosition tests position query
func TestPhysicsExecutor_GetCurrentPosition(t *testing.T) {
	exec := createTestPhysicsExecutor()

	x, y, z := exec.GetCurrentPosition()

	if x != 0 || y != 64 || z != 0 {
		t.Errorf("GetCurrentPosition returned (%.1f, %.1f, %.1f), expected (0, 64, 0)", x, y, z)
	}

	// Move to new position
	exec.SyncWithServer(10, 65, 20, 0, 0, true)

	x, y, z = exec.GetCurrentPosition()
	if x != 10 || y != 65 || z != 20 {
		t.Errorf("GetCurrentPosition returned (%.1f, %.1f, %.1f), expected (10, 65, 20)", x, y, z)
	}
}

// TestPhysicsExecutor_MoveTowards_NotSupported tests that MoveTowards is not supported
func TestPhysicsExecutor_MoveTowards_NotSupported(t *testing.T) {
	exec := createTestPhysicsExecutor()

	_, _, _, err := exec.MoveTowards(1, 64, 0, 0.1, true)
	if err == nil {
		t.Error("MoveTowards should return error (not supported by physics executor)")
	}
}

// TestPhysicsExecutor_AttemptRepathRecovery_AcceptsEmptyFoundPathAsSuccess
// covers the live-found bug where a stuck-recovery callback returning
// Found=true with zero Steps (pathfinding.FindPath's own short-circuit for
// "start already within goalRadius of goal" - see
// pathfinding/a_star.go:166) was treated identically to a genuine !Found
// failure here, so a bot whose stuck-detector fired while it was already
// basically at its goal could never clear that state: every recovery
// "failed" by definition, forever (agent/agent.go's own stuck-recovery
// callback has the matching fix and doc comment). A zero-step Found path
// must be accepted as the new current path, not rejected - see
// generateNavigationInputs's own currentStep >= len(Steps) guard for why
// that's already safe (it's the same "path complete" handling a normal
// arrival uses).
func TestPhysicsExecutor_AttemptRepathRecovery_AcceptsEmptyFoundPathAsSuccess(t *testing.T) {
	exec := createTestPhysicsExecutor()

	emptyFoundPath := &pathfinding.Path{Found: true, Steps: []pathfinding.PathStep{}}
	exec.SetStuckRecoveryCallback(func(currentPos, goalPos models.V3, _ string) *pathfinding.Path {
		return emptyFoundPath
	})

	pos := models.V3{X: 9, Y: -59, Z: -1}
	exec.attemptRepathRecovery(pos, pos)

	exec.pathMu.RLock()
	defer exec.pathMu.RUnlock()
	if exec.currentPath != emptyFoundPath {
		t.Error("attemptRepathRecovery must accept a Found=true, zero-step path (already at goal) as a successful recovery, not silently discard it as a failure")
	}
}

// TestPhysicsExecutor_AttemptRepathRecovery_RejectsGenuineNotFound covers
// the other side of the same fix: a real !Found path (or nil) must still
// be treated as a failed recovery, so this doesn't regress into accepting
// everything.
func TestPhysicsExecutor_AttemptRepathRecovery_RejectsGenuineNotFound(t *testing.T) {
	exec := createTestPhysicsExecutor()

	exec.SetStuckRecoveryCallback(func(currentPos, goalPos models.V3, _ string) *pathfinding.Path {
		return &pathfinding.Path{Found: false}
	})

	pos := models.V3{X: 9, Y: -59, Z: -1}
	exec.attemptRepathRecovery(pos, pos)

	exec.pathMu.RLock()
	defer exec.pathMu.RUnlock()
	if exec.currentPath != nil {
		t.Error("attemptRepathRecovery must still reject a genuine Found=false path as a failed recovery")
	}
}

// horizDistance is a small test-only helper mirroring models.V3's own
// DistanceTo but horizontal-only (X/Z), for asserting on
// repathRecoveryStart's geometric backup without hardcoding its exact
// trigonometry inline in every test.
func horizDistance(a, b models.V3) float64 {
	dx, dz := a.X-b.X, a.Z-b.Z
	return math.Sqrt(dx*dx + dz*dz)
}

// TestRepathRecoveryStart_FirstAttemptUsesCurrentPosition covers the
// common case (not yet a repeat): repathRecoveryStart must behave
// exactly as a plain pass-through of currentPos, matching the behavior
// before this field existed.
func TestRepathRecoveryStart_FirstAttemptUsesCurrentPosition(t *testing.T) {
	exec := createTestPhysicsExecutor()
	target := models.V3{X: 501, Y: -4, Z: -84}
	currentPos := models.V3{X: 503.3, Y: -5, Z: -83.7}
	goalPos := models.V3{X: 501, Y: -4, Z: -86}

	got := exec.repathRecoveryStart(target, currentPos, goalPos)

	if got != currentPos {
		t.Errorf("repathRecoveryStart = %v on the first attempt, want the plain current position %v", got, currentPos)
	}
	if exec.repeatedRepathCount != 1 {
		t.Errorf("repeatedRepathCount = %d after the first attempt, want 1", exec.repeatedRepathCount)
	}
}

// TestRepathRecoveryStart_SecondConsecutiveAttemptBacksAwayFromGoal
// reproduces the live bug this exists to fix (found 2026-11-11): a stuck
// Jump2 step kept re-pathing to the exact same failing edge forever,
// since A* is a deterministic function of (start block, goal block,
// world state) with no memory of a prior attempt's physical execution
// failure. The second consecutive repath for the same step target must
// back away from goalPos by repathBackupDistance instead of repathing
// from the identical stuck position that produced the identical (also-
// failing) path last time. An earlier version of this fix instead used
// lastProgressPos, found live not to reliably differ from the stuck
// block - this backup is a fixed geometric distance specifically so it
// can't collapse to the same floored block the way that did.
func TestRepathRecoveryStart_SecondConsecutiveAttemptBacksAwayFromGoal(t *testing.T) {
	exec := createTestPhysicsExecutor()
	target := models.V3{X: 501, Y: -4, Z: -84}
	stuckPos := models.V3{X: 503.3, Y: -5, Z: -83.7}
	goalPos := models.V3{X: 501, Y: -4, Z: -86}

	first := exec.repathRecoveryStart(target, stuckPos, goalPos)
	second := exec.repathRecoveryStart(target, stuckPos, goalPos)

	if first != stuckPos {
		t.Errorf("first attempt = %v, want the stuck position %v unchanged", first, stuckPos)
	}
	if second == stuckPos {
		t.Fatalf("second consecutive attempt at the same target returned the identical stuck position %v - repathing from the same block for the same goal is exactly the bug this fixes", stuckPos)
	}
	if second.Y != stuckPos.Y {
		t.Errorf("second attempt's Y = %v, want it unchanged at %v - only the horizontal position should move, to avoid landing inside solid ground with no validity check before A*", second.Y, stuckPos.Y)
	}
	if gotBackupDist := horizDistance(second, stuckPos); math.Abs(gotBackupDist-repathBackupDistance) > 0.001 {
		t.Errorf("horizontal distance from the stuck position to the second attempt's start = %v, want %v (repathBackupDistance)", gotBackupDist, repathBackupDistance)
	}
	if horizDistance(second, goalPos) <= horizDistance(stuckPos, goalPos) {
		t.Errorf("second attempt's start (%v) is not farther from goalPos (%v) than the stuck position (%v) was - want it to back AWAY from the goal, not toward or sideways of it", second, goalPos, stuckPos)
	}
	if exec.repeatedRepathCount != 2 {
		t.Errorf("repeatedRepathCount = %d after two consecutive attempts at the same target, want 2", exec.repeatedRepathCount)
	}
}

// TestRepathRecoveryStart_KeepsBackingAwayOnFurtherRepeats confirms the
// escalation isn't a one-shot special case for exactly the second
// attempt - a third (or later) consecutive failure at the same target
// must still back away by the same fixed distance, not revert to the
// stuck position.
func TestRepathRecoveryStart_KeepsBackingAwayOnFurtherRepeats(t *testing.T) {
	exec := createTestPhysicsExecutor()
	target := models.V3{X: 501, Y: -4, Z: -84}
	stuckPos := models.V3{X: 503.3, Y: -5, Z: -83.7}
	goalPos := models.V3{X: 501, Y: -4, Z: -86}

	exec.repathRecoveryStart(target, stuckPos, goalPos)
	exec.repathRecoveryStart(target, stuckPos, goalPos)
	third := exec.repathRecoveryStart(target, stuckPos, goalPos)

	if third == stuckPos {
		t.Fatalf("third consecutive attempt at the same target = %v, want it still backed away from the stuck position, not reverted to it", third)
	}
	if gotBackupDist := horizDistance(third, stuckPos); math.Abs(gotBackupDist-repathBackupDistance) > 0.001 {
		t.Errorf("horizontal distance from the stuck position to the third attempt's start = %v, want %v", gotBackupDist, repathBackupDistance)
	}
	if exec.repeatedRepathCount != 3 {
		t.Errorf("repeatedRepathCount = %d after three consecutive attempts at the same target, want 3", exec.repeatedRepathCount)
	}
}

// TestRepathRecoveryStart_DifferentTargetResetsTheRepeatCount confirms
// the escalation is scoped to repeats of THIS specific step, not a
// sticky global "always back away from now on" state - a stuck episode
// on a genuinely different step must get the normal, unescalated first
// attempt.
func TestRepathRecoveryStart_DifferentTargetResetsTheRepeatCount(t *testing.T) {
	exec := createTestPhysicsExecutor()
	targetA := models.V3{X: 501, Y: -4, Z: -84}
	targetB := models.V3{X: 10, Y: -4, Z: 20}
	stuckPos := models.V3{X: 503.3, Y: -5, Z: -83.7}
	goalPos := models.V3{X: 501, Y: -4, Z: -86}

	exec.repathRecoveryStart(targetA, stuckPos, goalPos) // count=1 for targetA
	exec.repathRecoveryStart(targetA, stuckPos, goalPos) // count=2 for targetA

	got := exec.repathRecoveryStart(targetB, stuckPos, goalPos)

	if got != stuckPos {
		t.Errorf("first attempt at a new target = %v, want the plain current position %v, not an escalation carried over from the previous target", got, stuckPos)
	}
	if exec.repeatedRepathCount != 1 {
		t.Errorf("repeatedRepathCount = %d for a newly stuck target, want 1", exec.repeatedRepathCount)
	}
}

// TestRepathRecoveryStart_DegenerateZeroDistanceGoalFallsBackToCurrentPosition
// covers the edge case where goalPos is (horizontally) exactly where the
// bot already is - nothing meaningful to back away from, and dividing
// by that zero horizontal distance must not produce NaN/Inf.
func TestRepathRecoveryStart_DegenerateZeroDistanceGoalFallsBackToCurrentPosition(t *testing.T) {
	exec := createTestPhysicsExecutor()
	target := models.V3{X: 501, Y: -4, Z: -84}
	stuckPos := models.V3{X: 503.3, Y: -5, Z: -83.7}
	goalPos := models.V3{X: stuckPos.X, Y: -4, Z: stuckPos.Z} // same X/Z, different Y only

	exec.repathRecoveryStart(target, stuckPos, goalPos)
	second := exec.repathRecoveryStart(target, stuckPos, goalPos)

	if second != stuckPos {
		t.Errorf("repathRecoveryStart = %v with a zero-horizontal-distance goal, want the plain current position %v (no NaN/Inf from dividing by ~0)", second, stuckPos)
	}
}

// TestPhysicsExecutor_AttemptRepathRecovery_WithRepathRecoveryStart_BacksAwayOnRepeat
// exercises attemptRepathRecovery and repathRecoveryStart together the
// same way the two real call sites in generateNavigationInputs do,
// confirming the stuck-recovery callback itself actually receives a
// different currentPos argument on the second consecutive call for the
// same step - not just that the helper function returns the right value
// in isolation.
func TestPhysicsExecutor_AttemptRepathRecovery_WithRepathRecoveryStart_BacksAwayOnRepeat(t *testing.T) {
	exec := createTestPhysicsExecutor()
	target := models.V3{X: 501, Y: -4, Z: -84}
	stuckPos := models.V3{X: 503.3, Y: -5, Z: -83.7}
	goalPos := models.V3{X: 501, Y: -4, Z: -86}

	var receivedStarts []models.V3
	exec.SetStuckRecoveryCallback(func(currentPos, goalPos models.V3, _ string) *pathfinding.Path {
		receivedStarts = append(receivedStarts, currentPos)
		return &pathfinding.Path{Found: false} // a real failure: A* found the identical path again
	})

	exec.attemptRepathRecovery(exec.repathRecoveryStart(target, stuckPos, goalPos), goalPos)
	exec.attemptRepathRecovery(exec.repathRecoveryStart(target, stuckPos, goalPos), goalPos)

	if len(receivedStarts) != 2 {
		t.Fatalf("stuck-recovery callback invoked %d times, want 2", len(receivedStarts))
	}
	if receivedStarts[0] != stuckPos {
		t.Errorf("first call's currentPos = %v, want the stuck position %v", receivedStarts[0], stuckPos)
	}
	if receivedStarts[1] == stuckPos {
		t.Errorf("second call's currentPos = %v, want it backed away from the stuck position %v - repathing from the same block twice is exactly the bug this fixes", receivedStarts[1], stuckPos)
	}
}

// TestPhysicsExecutor_SetTickRate_UpdatesTheLiveRate covers SetTickRate
// (added so a ClientboundSetTickingState packet — the vanilla /tick
// command, added 1.20.5 — can keep this executor's own physics loop
// synchronized with a server that changed its tick rate away from the
// 20 TPS default): the atomic value continuousTickLoop actually reads
// must reflect the new rate, converted correctly (2x rate -> half the
// nanoseconds-per-tick).
func TestPhysicsExecutor_SetTickRate_UpdatesTheLiveRate(t *testing.T) {
	exec := createTestPhysicsExecutor()
	baselineNanos := int64(exec.tickRate) // 50ms/20TPS, per createTestPhysicsExecutor's own construction.

	exec.SetTickRate(40) // 2x the 20 TPS default.

	got := exec.tickRateNanos.Load()
	want := baselineNanos / 2
	if got != want {
		t.Errorf("SetTickRate(40) stored %d ns/tick, want %d (half of the 20 TPS baseline %d)", got, want, baselineNanos)
	}
}

// TestPhysicsExecutor_SetTickRate_IgnoresNonPositiveRates covers the
// guard against a malformed or not-yet-meaningful report (e.g. 0 before
// any real SetTickingState packet has ever arrived) dividing by zero or
// leaving the live rate at an unusable value.
func TestPhysicsExecutor_SetTickRate_IgnoresNonPositiveRates(t *testing.T) {
	exec := createTestPhysicsExecutor()
	exec.SetTickRate(40)
	before := exec.tickRateNanos.Load()

	exec.SetTickRate(0)
	exec.SetTickRate(-5)

	after := exec.tickRateNanos.Load()
	if after != before {
		t.Errorf("SetTickRate with a non-positive rate must be a no-op, got %d ns/tick (was %d)", after, before)
	}
}

// BenchmarkPhysicsExecutor_SyncWithServer benchmarks server correction handling
func BenchmarkPhysicsExecutor_SyncWithServer(b *testing.B) {
	exec := createTestPhysicsExecutor()

	for i := 0; b.Loop(); i++ {
		exec.SyncWithServer(
			float64(i%10),
			64.0,
			float64(i%10),
			0, 0, true,
		)
	}
}

// TestTraceAirborneStreak_CountsAndResetsOnGrounding guards
// airborneTraceThreshold's own diagnostic (movement/physics_executor.go)
// added 2026-11-20 to chase a live, intermittent flying-kick: the streak
// must count consecutive airborne ticks, remember the Y it started at,
// and reset cleanly the instant the bot is grounded again - regardless
// of whether it ever crossed the logging threshold.
func TestTraceAirborneStreak_CountsAndResetsOnGrounding(t *testing.T) {
	exec := createTestPhysicsExecutor()
	pos, yaw, pitch, _ := exec.physicsState.GetPosition()

	// Three airborne ticks, well under the threshold - must still count
	// and remember the starting Y, just without ever logging.
	exec.physicsState.SetPosition(pos, yaw, pitch, false)
	exec.traceAirborneStreak(PhysicsModeIdle, physics.Inputs{})
	exec.traceAirborneStreak(PhysicsModeIdle, physics.Inputs{})
	exec.traceAirborneStreak(PhysicsModeIdle, physics.Inputs{})
	if exec.airborneStreak != 3 {
		t.Fatalf("airborneStreak = %d after 3 airborne ticks, want 3", exec.airborneStreak)
	}
	if exec.airborneStreakStartY != pos.Y {
		t.Fatalf("airborneStreakStartY = %.4f, want the Y when the streak started (%.4f)", exec.airborneStreakStartY, pos.Y)
	}

	// Grounded again - must reset to 0 regardless of never having
	// crossed airborneTraceThreshold.
	exec.physicsState.SetPosition(pos, yaw, pitch, true)
	exec.traceAirborneStreak(PhysicsModeIdle, physics.Inputs{})
	if exec.airborneStreak != 0 {
		t.Fatalf("airborneStreak = %d after grounding, want 0", exec.airborneStreak)
	}
}

// TestTraceAirborneStreak_CrossesThresholdWithoutPanicking exercises the
// path past airborneTraceThreshold itself (the per-tick logging branch)
// - this run's actual kicks built a streak well past 20 ticks before
// landing, so that path must run cleanly, not just the under-threshold
// one above.
func TestTraceAirborneStreak_CrossesThresholdWithoutPanicking(t *testing.T) {
	exec := createTestPhysicsExecutor()
	pos, yaw, pitch, _ := exec.physicsState.GetPosition()
	exec.physicsState.SetPosition(pos, yaw, pitch, false)

	for i := 0; i < airborneTraceThreshold+10; i++ {
		exec.traceAirborneStreak(PhysicsModeNavigating, physics.Inputs{Jump: true})
	}
	if exec.airborneStreak != airborneTraceThreshold+10 {
		t.Fatalf("airborneStreak = %d after %d airborne ticks, want %d", exec.airborneStreak, airborneTraceThreshold+10, airborneTraceThreshold+10)
	}

	exec.physicsState.SetPosition(pos, yaw, pitch, true)
	exec.traceAirborneStreak(PhysicsModeNavigating, physics.Inputs{})
	if exec.airborneStreak != 0 {
		t.Fatalf("airborneStreak = %d after grounding past the threshold, want 0", exec.airborneStreak)
	}
}

// TestPhysicsExecutor_AttemptRepathRecovery_PassesTheStuckStepsMovementType
// guards StuckRecoveryFn's diagnostic parameter (added 2026-11-20 to break
// down which movement types actually trigger stuck-recovery, chasing why
// mine_buried epochs ran so long/variably): the callback must receive the
// exact movement type of whatever step the agent was stuck on when the
// path is actively navigating one, not an empty/placeholder value.
func TestPhysicsExecutor_AttemptRepathRecovery_PassesTheStuckStepsMovementType(t *testing.T) {
	exec := createTestPhysicsExecutor()

	var gotMovement string
	exec.SetStuckRecoveryCallback(func(currentPos, goalPos models.V3, movement string) *pathfinding.Path {
		gotMovement = movement
		return &pathfinding.Path{Found: false}
	})

	exec.pathMu.Lock()
	exec.currentPath = &pathfinding.Path{Steps: []pathfinding.PathStep{
		{Movement: pathfinding.MineNeighborFloor, Position: models.V3{X: 1, Y: -2, Z: 1}},
	}}
	exec.currentStep = 0
	exec.pathMu.Unlock()

	pos := models.V3{X: 0, Y: -1, Z: 0}
	exec.attemptRepathRecovery(pos, pos)

	if gotMovement != pathfinding.MineNeighborFloor.String() {
		t.Fatalf("stuck-recovery callback received movement=%q, want %q", gotMovement, pathfinding.MineNeighborFloor.String())
	}
}

// TestMineThroughCornerTargets_NoCornerWhenAlignedOnOneAxis covers the
// common case: a cardinal approach (aligned with the step's target on at
// least one axis) never has a corner to clip, so this must do no extra
// work and return nothing.
func TestMineThroughCornerTargets_NoCornerWhenAlignedOnOneAxis(t *testing.T) {
	exec := createTestPhysicsExecutor()
	// Y=64+: above createTestPhysicsExecutor's own prebuilt Y<=63 floor, so
	// every cell here defaults to air unless a test explicitly sets it.
	step := pathfinding.PathStep{Movement: pathfinding.MineThrough, Position: models.V3{X: 9, Y: 64, Z: 10}}

	// Same Z as the target (10), only X differs - a straight cardinal walk.
	got := exec.mineThroughCornerTargets(step, models.V3{X: 10, Y: 64, Z: 10})
	if len(got) != 0 {
		t.Fatalf("mineThroughCornerTargets = %v for a cardinal approach, want none", got)
	}
}

// TestMineThroughCornerTargets_FindsASolidDiggableCorner is the regression
// test for the live-confirmed bug (2026-11-22): two consecutive MineThrough
// steps that were both pure cardinal moves at the same Y still left the bot
// physically drifted off both axes by the time the second one started
// (IsComplete's own tolerance let the first finish short) - so the walk
// toward the second step's target cut diagonally and clipped a corner cell
// neither step's own MineTargets had ever named. This must find and return
// that corner.
func TestMineThroughCornerTargets_FindsASolidDiggableCorner(t *testing.T) {
	exec := createTestPhysicsExecutor()
	step := pathfinding.PathStep{Movement: pathfinding.MineThrough, Position: models.V3{X: 9, Y: 64, Z: 11}}

	// Drifted off both axes from the target: current (10,*,10) vs target
	// (9,*,11) - the two candidate corners are (9,*,10) and (10,*,11).
	// Only the first is solid here.
	exec.world.(*MockWorld).SetBlock(9, 64, 10, 1)
	exec.world.(*MockWorld).SetBlock(9, 65, 10, 1)

	got := exec.mineThroughCornerTargets(step, models.V3{X: 10, Y: 64, Z: 10})
	want := []models.V3{{X: 9, Y: 64, Z: 10}, {X: 9, Y: 65, Z: 10}}
	if len(got) != len(want) {
		t.Fatalf("mineThroughCornerTargets = %v, want %v", got, want)
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("mineThroughCornerTargets[%d] = %v, want %v (full: %v)", i, got[i], w, got)
		}
	}
}

// TestMineThroughCornerTargets_SkipsAnUndiggableCorner covers the case
// this was raised for: if the corner happens to be obsidian or bedrock,
// it must never be added as a mine target (allTargetsCleared would then
// wait on it forever) - generateSidewaysRecoveryInputs is the intended
// fallback for an obstruction that can't be mined away, not this.
func TestMineThroughCornerTargets_SkipsAnUndiggableCorner(t *testing.T) {
	exec := createTestPhysicsExecutor()
	step := pathfinding.PathStep{Movement: pathfinding.MineThrough, Position: models.V3{X: 9, Y: 64, Z: 11}}

	exec.world.(*MockWorld).SetBlock(9, 64, 10, undiggableMockStateID)
	exec.world.(*MockWorld).SetBlock(9, 65, 10, undiggableMockStateID)

	got := exec.mineThroughCornerTargets(step, models.V3{X: 10, Y: 64, Z: 10})
	if len(got) != 0 {
		t.Fatalf("mineThroughCornerTargets = %v for an undiggable corner, want none (left as a real obstruction)", got)
	}
}

// TestMineStepTargets_OnlyExtendsMineThrough guards the scope of this fix:
// MineDown (and the other mine-action movements) must keep exactly their
// own validator-time targets, even with the same drift and a solid corner
// present - this fix is scoped to MineThrough only (see mineStepTargets'
// own doc comment for why).
func TestMineStepTargets_OnlyExtendsMineThrough(t *testing.T) {
	exec := createTestPhysicsExecutor()
	original := []models.V3{{X: 9, Y: 64, Z: 11}}
	step := pathfinding.PathStep{Movement: pathfinding.MineDown, Position: models.V3{X: 9, Y: 64, Z: 11}, MineTargets: original}

	exec.world.(*MockWorld).SetBlock(9, 64, 10, 1)
	exec.world.(*MockWorld).SetBlock(9, 65, 10, 1)

	got := exec.mineStepTargets(step, models.V3{X: 10, Y: 64, Z: 10})
	if len(got) != len(original) || got[0] != original[0] {
		t.Fatalf("mineStepTargets = %v for a MineDown step, want its own unchanged MineTargets %v", got, original)
	}
}

// TestGenerateNavigationInputs_SuppressesAFreshJumpTooSoonAfterLanding is
// the regression test for jumpSettleGap (found live, 2026-11-29/30: two
// otherwise-legitimate jumps fired back to back with no settle gap got a
// bot kicked by the server's own anti-fly check). A bot that just landed
// (groundedSince set to "now") and is starting a brand-new AscendJump step
// must have Jump suppressed (and throttle zeroed) even though the step's
// own geometry would otherwise clearly call for it.
func TestGenerateNavigationInputs_SuppressesAFreshJumpTooSoonAfterLanding(t *testing.T) {
	exec := createTestPhysicsExecutor()
	pos, yaw, pitch, _ := exec.physicsState.GetPosition() // (0, 64, 0)
	exec.physicsState.SetPosition(pos, yaw, pitch, true)  // confirmed grounded

	path := &pathfinding.Path{
		Steps: []pathfinding.PathStep{
			{Position: models.V3{X: 1, Y: 65, Z: 0}, Movement: pathfinding.AscendJump, Cost: 1.0},
		},
		TotalCost: 1.0,
		StartPos:  pos,
		GoalPos:   models.V3{X: 1, Y: 65, Z: 0},
		Found:     true,
	}
	if err := exec.SetPath(path); err != nil {
		t.Fatalf("SetPath: %v", err)
	}

	// Just landed - well inside jumpSettleGap.
	exec.groundedSince = time.Now()

	inputs := exec.generateNavigationInputs()
	if inputs.Jump {
		t.Fatalf("Jump = true, want false (landed %v ago, jumpSettleGap is %v)", time.Since(exec.groundedSince), jumpSettleGap)
	}
	if inputs.ThrottleX != 0 || inputs.ThrottleZ != 0 {
		t.Fatalf("Throttle = (%.2f, %.2f), want (0, 0) while the jump itself is suppressed", inputs.ThrottleX, inputs.ThrottleZ)
	}
}

// TestGenerateNavigationInputs_AllowsAJumpOnceTheSettleGapHasElapsed is
// the companion case: once the bot has been grounded for longer than
// jumpSettleGap, the exact same step must produce a real Jump input -
// this isn't a permanent block on AscendJump, just a brief delay.
func TestGenerateNavigationInputs_AllowsAJumpOnceTheSettleGapHasElapsed(t *testing.T) {
	exec := createTestPhysicsExecutor()
	pos, yaw, pitch, _ := exec.physicsState.GetPosition()
	exec.physicsState.SetPosition(pos, yaw, pitch, true)

	path := &pathfinding.Path{
		Steps: []pathfinding.PathStep{
			{Position: models.V3{X: 1, Y: 65, Z: 0}, Movement: pathfinding.AscendJump, Cost: 1.0},
		},
		TotalCost: 1.0,
		StartPos:  pos,
		GoalPos:   models.V3{X: 1, Y: 65, Z: 0},
		Found:     true,
	}
	if err := exec.SetPath(path); err != nil {
		t.Fatalf("SetPath: %v", err)
	}

	// Landed well before jumpSettleGap's own window.
	exec.groundedSince = time.Now().Add(-jumpSettleGap - 50*time.Millisecond)

	inputs := exec.generateNavigationInputs()
	if !inputs.Jump {
		t.Fatalf("Jump = false, want true (landed %v ago, past jumpSettleGap %v)", time.Since(exec.groundedSince), jumpSettleGap)
	}
}

// TestGenerateNavigationInputs_JumpSettleGapDoesNotAffectNonJumpSteps
// confirms the gate is scoped to isJumpStep's own list (see its doc
// comment) - an ordinary Traverse step must behave identically regardless
// of groundedSince, since it never asserts Jump in the first place.
func TestGenerateNavigationInputs_JumpSettleGapDoesNotAffectNonJumpSteps(t *testing.T) {
	exec := createTestPhysicsExecutor()
	pos, yaw, pitch, _ := exec.physicsState.GetPosition()
	exec.physicsState.SetPosition(pos, yaw, pitch, true)

	path := &pathfinding.Path{
		Steps: []pathfinding.PathStep{
			{Position: models.V3{X: 1, Y: 64, Z: 0}, Movement: pathfinding.Traverse, Cost: 1.0},
		},
		TotalCost: 1.0,
		StartPos:  pos,
		GoalPos:   models.V3{X: 1, Y: 64, Z: 0},
		Found:     true,
	}
	if err := exec.SetPath(path); err != nil {
		t.Fatalf("SetPath: %v", err)
	}

	exec.groundedSince = time.Now() // just landed, well inside jumpSettleGap

	inputs := exec.generateNavigationInputs()
	if inputs.Jump {
		t.Fatalf("Jump = true for a Traverse step, want false regardless of jumpSettleGap")
	}
	if inputs.ThrottleX == 0 && inputs.ThrottleZ == 0 {
		t.Fatalf("Throttle = (0, 0) for a Traverse step, want nonzero - jumpSettleGap must not zero throttle on a non-jump step")
	}
}
