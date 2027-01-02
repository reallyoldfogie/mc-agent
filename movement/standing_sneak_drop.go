package movement

import (
	"math"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	"github.com/reallyoldfogie/mc-agent/physics"
)

// standingSneakDropScan is how far below a lower step's target cell
// safeDropInto looks for the block the bot would land on. Anything deeper
// is well past a damage-free fall, so the drop is unsafe either way.
const standingSneakDropScan = 8

// applyStandingSneak reports whether path following should hold the
// standing sneak (SetStandingSneak) on step from currentPos.
//
// Sneaking stops a player walking off the edge of the block they stand on.
// That is the stance's purpose, but it also holds the bot at the ledge on
// any step whose target is lower than its current block (Descend, Drop2*,
// DescendStairs, MineDownDiagonal and similar): found live 2027-01-01,
// buried_patrol gotos stalled for the whole StepTimeout at a 1-block hole,
// hitbox edge on the block edge, while stuck recovery re-planned the same
// Descend (movement TestPatrolStallExecutesWhileStandingSneak). So a lower
// step lifts the sneak only when the drop is safe (safeDropInto); an unsafe
// or unknown drop keeps the sneak and the edge clamp keeps the bot up top.
//
// Climb steps never take the standing sneak (isClimbStepKind).
func (pe *PhysicsMovementExecutor) applyStandingSneak(step pathfinding.PathStep, currentPos models.V3) bool {
	if !pe.standingSneakRequested() || isClimbStepKind(step.Movement) {
		return false
	}
	if math.Floor(step.Position.Y) >= math.Floor(currentPos.Y+1e-6) {
		return true
	}
	return !pe.safeDropInto(step.Position, currentPos.Y)
}

// safeDropInto reports whether the bot, with feet at fromY, can walk off its
// ledge into target's column and fall without harm, judged from the
// executor's own view of the world:
//   - every cell of the column from head height at fromY down to target's
//     feet cell is loaded, open (passable or water) and not dangerous;
//   - the first solid block or water below target is loaded and not
//     dangerous (magma), within standingSneakDropScan blocks;
//   - landing there deals no fall damage (water always qualifies).
//
// A cell still to be mined reads as solid, so a mining step keeps the sneak
// until its blocks are gone.
func (pe *PhysicsMovementExecutor) safeDropInto(target models.V3, fromY float64) bool {
	world, shapes := pe.world, pe.shapeProvider
	if world == nil || shapes == nil {
		return false
	}
	x, z := int(math.Floor(target.X)), int(math.Floor(target.Z))
	targetY := int(math.Floor(target.Y))
	headY := int(math.Floor(fromY+1e-6)) + 1

	for y := headY; y >= targetY; y-- {
		block, loaded := world.GetBlockAt(float64(x), float64(y), float64(z))
		if !loaded || shapes.IsDangerous(block) || !(shapes.IsPassable(block) || shapes.IsWater(block)) {
			return false
		}
	}

	for y := targetY - 1; y >= targetY-standingSneakDropScan; y-- {
		block, loaded := world.GetBlockAt(float64(x), float64(y), float64(z))
		if !loaded || shapes.IsDangerous(block) {
			return false
		}
		if shapes.IsWater(block) {
			return true
		}
		if shapes.IsPassable(block) {
			continue
		}
		return physics.CalculateFallDamage(fromY-float64(y+1), block, shapes) == 0
	}
	return false
}
