package pathfinding_test

import (
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	mctesting "github.com/reallyoldfogie/mc-agent/testing"
	"github.com/stretchr/testify/require"
)

// All tests below use from = (0, 1, 0) (feet at Y=1). For dx=1, dz=0:
//   - jump headroom above `from` (two above current feet): (0, 3, 0)
//   - destination feet (one up, one over):                 (1, 2, 0)
//   - destination head (two up, one over):                 (1, 3, 0)
//   - destination's ground support (one up, one over, minus one):
//     i.e. the cell directly below destination feet:        (1, 1, 0)

// TestGetPossibleMoves_OffersMineUpDiagonal is MineDownDiagonal's upward
// counterpart (operator design, 2026-11-28): a bot facing solid rock in
// every direction but down has no way back toward the surface at all
// without this - found live, a bot fell into a hole from an earlier
// episode, well below where ore could ever be seeded, and had no route
// back up. Sets up all three cells this move can mine (the jump headroom
// above `from`, and the destination's feet+head one cardinal direction
// over) as solid, diggable stone, with real ground support at the
// destination - the one cell this move must never touch.
func TestGetPossibleMoves_OffersMineUpDiagonal(t *testing.T) {
	registry := mctesting.NewSimpleBlockRegistry()
	stoneID := registry.GetStateID("minecraft:stone", nil)

	world := mctesting.NewWorldBuilder(registry).
		SetBlockDirect(0, 3, 0, stoneID). // jump headroom above `from`
		SetBlockDirect(1, 2, 0, stoneID). // destination feet, east
		SetBlockDirect(1, 3, 0, stoneID). // destination head, east
		SetBlockDirect(1, 1, 0, stoneID). // ground support for the destination - must stay solid
		Build()
	shapeMgr := mctesting.NewMockShapeManager()
	mv := pathfinding.NewMovementValidator(world, shapeMgr, nil)

	from := models.V3{X: 0, Y: 1, Z: 0}
	moves := mv.GetPossibleMoves(from, models.V3{}, nil)

	landing := models.V3{X: 1, Y: 2, Z: 0}
	move := findMove(moves, pathfinding.MineUpDiagonal, landing)
	require.NotNil(t, move, "expected a MineUpDiagonal move to %v, got moves=%v", landing, moves)
	require.ElementsMatch(t, []models.V3{
		{X: 0, Y: 3, Z: 0},
		{X: 1, Y: 3, Z: 0},
		{X: 1, Y: 2, Z: 0},
	}, move.MineTargets, "ground support at (1,1,0) must never be a mine target")
	require.InDelta(t, (8.0+1.5*2.0)*3, move.Cost, 0.001)
}

// TestGetPossibleMoves_OffersMineUpDiagonalWithOptionalCellsAlreadyOpen
// mirrors MineDownDiagonal's own "headroom is open by default" test: only
// the destination's feet+head need mining here, the jump headroom above
// `from` is already open - confirming each of the three cells is
// independently optional, not an all-or-nothing precondition.
func TestGetPossibleMoves_OffersMineUpDiagonalWithOptionalCellsAlreadyOpen(t *testing.T) {
	registry := mctesting.NewSimpleBlockRegistry()
	stoneID := registry.GetStateID("minecraft:stone", nil)

	world := mctesting.NewWorldBuilder(registry).
		// (0,3,0) deliberately left unset: open air, jump headroom already clear.
		SetBlockDirect(1, 2, 0, stoneID). // destination feet, east
		SetBlockDirect(1, 3, 0, stoneID). // destination head, east
		SetBlockDirect(1, 1, 0, stoneID). // ground support for the destination
		Build()
	shapeMgr := mctesting.NewMockShapeManager()
	mv := pathfinding.NewMovementValidator(world, shapeMgr, nil)

	from := models.V3{X: 0, Y: 1, Z: 0}
	moves := mv.GetPossibleMoves(from, models.V3{}, nil)

	landing := models.V3{X: 1, Y: 2, Z: 0}
	move := findMove(moves, pathfinding.MineUpDiagonal, landing)
	require.NotNil(t, move, "expected a MineUpDiagonal move to %v, got moves=%v", landing, moves)
	require.ElementsMatch(t, []models.V3{
		{X: 1, Y: 3, Z: 0},
		{X: 1, Y: 2, Z: 0},
	}, move.MineTargets, "already-open jump headroom must not be mined")
	require.InDelta(t, (8.0+1.5*2.0)*2, move.Cost, 0.001)
}

// TestGetPossibleMoves_DoesNotOfferMineUpDiagonalWhenNormalAscendExists
// confirms MineUpDiagonal, like every other Mine* move, is only offered as
// a fallback - never redundantly alongside an already-available ordinary
// AscendJump.
func TestGetPossibleMoves_DoesNotOfferMineUpDiagonalWhenNormalAscendExists(t *testing.T) {
	registry := mctesting.NewSimpleBlockRegistry()
	grassID := registry.GetStateID("minecraft:grass_block", nil)

	// Real ground support directly below the destination feet cell -
	// nothing else solid anywhere else, so an ordinary AscendJump already
	// covers this.
	world := mctesting.NewWorldBuilder(registry).
		SetBlockDirect(1, 1, 0, grassID).
		Build()
	shapeMgr := mctesting.NewMockShapeManager()
	mv := pathfinding.NewMovementValidator(world, shapeMgr, nil)

	from := models.V3{X: 0, Y: 1, Z: 0}
	moves := mv.GetPossibleMoves(from, models.V3{}, nil)

	for _, m := range moves {
		require.NotEqual(t, pathfinding.MineUpDiagonal, m.Movement, "MineUpDiagonal should never be offered when an ordinary AscendJump already exists: %v", m)
	}
	require.NotNil(t, findMove(moves, pathfinding.AscendJump, models.V3{X: 1, Y: 2, Z: 0}), "the ordinary jump itself should still be offered")
}

// TestGetPossibleMoves_DoesNotOfferMineUpDiagonalWithoutGroundSupport is
// the safety property this move exists for: it clears the path up, it
// never creates its own floor - if the destination's ground-support cell
// isn't already solid, there's nothing to land on, and this move must
// decline rather than send the bot into open air.
func TestGetPossibleMoves_DoesNotOfferMineUpDiagonalWithoutGroundSupport(t *testing.T) {
	registry := mctesting.NewSimpleBlockRegistry()
	stoneID := registry.GetStateID("minecraft:stone", nil)

	world := mctesting.NewWorldBuilder(registry).
		SetBlockDirect(1, 2, 0, stoneID). // destination feet, east
		SetBlockDirect(1, 3, 0, stoneID). // destination head, east
		// (1,1,0) deliberately left unset: open air, no ground support at all.
		Build()
	shapeMgr := mctesting.NewMockShapeManager()
	mv := pathfinding.NewMovementValidator(world, shapeMgr, nil)

	from := models.V3{X: 0, Y: 1, Z: 0}
	moves := mv.GetPossibleMoves(from, models.V3{}, nil)

	for _, m := range moves {
		require.NotEqual(t, pathfinding.MineUpDiagonal, m.Movement, "MineUpDiagonal must not be offered without confirmed ground support at the destination: %v", m)
	}
}

// TestGetPossibleMoves_UndiggableBlockOffersNoMineUpDiagonalRoute is
// MineUpDiagonal's counterpart to MineDownDiagonal's own undiggable-block
// test: a bedrock-like destination cell must block the route entirely,
// not just skip mining it.
func TestGetPossibleMoves_UndiggableBlockOffersNoMineUpDiagonalRoute(t *testing.T) {
	registry := mctesting.NewSimpleBlockRegistry()
	stoneID := registry.GetStateID("minecraft:stone", nil)
	bedrockID := registry.GetStateID("minecraft:bedrock", nil)

	world := mctesting.NewWorldBuilder(registry).
		SetBlockDirect(1, 2, 0, bedrockID). // destination feet, east - undiggable
		SetBlockDirect(1, 1, 0, stoneID).   // ground support for the destination
		Build()
	shapeMgr := &undiggableOverride{MockShapeManager: mctesting.NewMockShapeManager(), undiggableStateID: bedrockID}
	mv := pathfinding.NewMovementValidator(world, shapeMgr, nil)

	from := models.V3{X: 0, Y: 1, Z: 0}
	moves := mv.GetPossibleMoves(from, models.V3{}, nil)

	require.False(t, hasMoveTo(moves, models.V3{X: 1, Y: 2, Z: 0}), "an undiggable destination cell must offer no route at all, got moves=%v", moves)
}
