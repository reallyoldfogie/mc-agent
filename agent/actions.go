package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/reallyoldfogie/mc-agent/agent/mining"
	"github.com/reallyoldfogie/mc-agent/combat"
	"github.com/reallyoldfogie/mc-agent/handler_versions/common"
	"github.com/reallyoldfogie/mc-agent/items"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/physics"
	"github.com/reallyoldfogie/mc-agent/utils"

	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"
)

// MoveForward moves the bot forward based on current yaw using manual input control.
// Uses frame-by-frame control with the physics executor to move the specified distance.
// When sneaking, respects edge prevention naturally through physics constraints.
// Returns success when the movement completes or limited progress indicates edge prevention.
func (a *agent) MoveForward(ctx context.Context, dist float64) error {
	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}

	// MoveForward requires an executor with manual movement control support
	manual, ok := a.moveExec.(models.ManualMovementExecutor)
	if !ok {
		return fmt.Errorf("movement executor doesn't support manual mode (required for MoveForward)")
	}

	pos, yaw, _, ok := a.GetPosition()
	if !ok {
		return errors.New("position not initialized")
	}
	x, y, z := pos.X, pos.Y, pos.Z

	// Calculate throttle as world-space direction vector based on current yaw
	// Throttle represents absolute world direction, not player-relative WASD
	// Forward movement in world coordinates at current yaw angle
	// Negative distance means backward movement
	yawRad := float64(yaw) * math.Pi / 180
	direction := 1.0
	if dist < 0 {
		direction = -1.0
	}
	throttleX := direction * (-math.Sin(yawRad))
	throttleZ := direction * math.Cos(yawRad)

	// Store starting position for progress detection
	startPos := models.V3{X: x, Y: y, Z: z}

	// Calculate movement time based on speed and distance
	// Walk speed: ~0.215 blocks/tick at max
	// Sneak speed: 30% of walk speed = ~0.065 blocks/tick
	speedFactor := 1.0
	if a.moveExec.IsSneaking() {
		speedFactor = physics.SneakMultiplier // 0.3
	}
	baseSpeed := 0.215 // blocks per tick
	actualSpeed := baseSpeed * speedFactor
	tickCount := math.Abs(dist) / actualSpeed
	// Add 50% buffer for acceleration ramp-up
	tickCount *= 1.5

	// Enter manual mode for direct control
	if err := manual.EnterManualMode(); err != nil {
		return fmt.Errorf("failed to enter manual mode: %w", err)
	}
	defer manual.ExitManualMode()
	a.logf("[MoveForward] Entered manual mode, currentYaw=%.2f, targetDist=%.2f", yaw, dist)

	// Set up movement with calculated throttle direction
	if err := manual.SetManualThrottle(throttleX, throttleZ); err != nil {
		return fmt.Errorf("failed to set throttle: %w", err)
	}
	a.logf("[MoveForward] Throttle set to X=%.4f, Z=%.4f (forward direction at yaw=%.2f)", throttleX, throttleZ, yaw)

	// Keep current yaw (we're moving forward, not turning)
	if err := manual.SetManualRotation(math.NaN(), math.NaN()); err != nil {
		return fmt.Errorf("failed to set rotation: %w", err)
	}
	a.logf("[MoveForward] Yaw maintained at current direction (%.2f)", yaw)

	// Execute movement for the calculated duration with context awareness
	tickInterval := 50 * time.Millisecond
	targetDuration := time.Duration(int64(tickCount*50)) * time.Millisecond
	startTime := time.Now()
	lastProgressTime := startTime
	lastProgressPos := startPos

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		elapsed := time.Since(startTime)

		// Check if we've reached the target distance
		pos, _, _, ok := a.GetPosition()
		if ok {
			currentPos := models.V3{X: pos.X, Y: 0, Z: pos.Z}
			distMoved := math.Sqrt((pos.X-startPos.X)*(pos.X-startPos.X) +
				(pos.Z-startPos.Z)*(pos.Z-startPos.Z))

			// Check for progress
			progress := currentPos.DistanceTo(lastProgressPos)

			if progress > 0.05 {
				lastProgressPos = currentPos
				lastProgressTime = time.Now()
			}

			// Success: we've moved the requested distance (within tolerance)
			if distMoved >= math.Abs(dist)*0.95 {
				a.logf("[MoveForward] Movement complete: %.2f/%.2f blocks", distMoved, dist)
				return nil
			}

			// Edge prevention: very limited movement despite time elapsed
			if elapsed > time.Duration(int64(tickCount*25))*time.Millisecond && distMoved < 0.2 {
				a.logf("[MoveForward] Movement blocked by edge prevention after %.2f blocks", distMoved)
				return nil // Return success - edge prevention is working
			}

			// Stuck detection: no progress for extended time
			if time.Since(lastProgressTime) > 5*time.Second {
				a.logf("[MoveForward] No progress for 5 seconds, stopping after %.2f/%.2f blocks", distMoved, dist)
				return fmt.Errorf("movement stalled: only moved %.2f of %.2f blocks", distMoved, dist)
			}
		}

		// Timeout: exceeded reasonable movement time
		if elapsed > targetDuration+10*time.Second {
			if ok {
				pos, _, _, _ := a.GetPosition()
				distMoved := math.Sqrt((pos.X-startPos.X)*(pos.X-startPos.X) +
					(pos.Z-startPos.Z)*(pos.Z-startPos.Z))
				a.logf("[MoveForward] Movement timeout after %.2f/%.2f blocks", distMoved, dist)
			}
			return errors.New("movement timed out")
		}

		// Sleep before next tick check
		if err := sleepWithContext(ctx, tickInterval); err != nil {
			return err
		}
	}
}

// MoveUp moves the bot vertically by distance.
func (a *agent) MoveUp(ctx context.Context, dist float64) error {
	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return errors.New("position not initialized")
	}
	x, y, z := pos.X, pos.Y, pos.Z
	const stepSize = 0.2
	const stepDelay = 50 * time.Millisecond
	steps := int(math.Ceil(math.Abs(dist) / stepSize))
	for i := 0; i < steps; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		prog := float64(i+1) / float64(steps)
		if prog > 1 {
			prog = 1
		}
		ny := y + dist*prog
		if err := a.moveExec.SendPosition(x, ny, z, true); err != nil {
			return err
		}
		if err := sleepWithContext(ctx, stepDelay); err != nil {
			return err
		}
	}
	return nil
}

// stabilizeSneaking
// This prevents the server from applying gravity before the sneak takes effect.
func (a *agent) stabilizeSneaking(ctx context.Context) error {
	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}

	// Start sneaking
	if err := a.moveExec.StartSneaking(); err != nil {
		return err
	}

	// Get current position
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return nil // Position not available, but sneak is started
	}
	x, y, z := pos.X, pos.Y, pos.Z

	// Continue sending position updates while sneaking to stabilize
	const stepDelay = 50 * time.Millisecond
	const stabilizationTicks = 10
	for i := 0; i < stabilizationTicks; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := a.moveExec.SendPosition(x, y, z, true); err != nil {
			return err
		}
		if err := sleepWithContext(ctx, stepDelay); err != nil {
			return err
		}
	}

	return nil
}

// MoveToAndSneak navigates to a position using pathfinding and then starts sneaking.
// This is useful for ending movement on ladders or edges where sneaking holds position.
func (a *agent) MoveToAndSneak(ctx context.Context, tx, ty, tz float64) error {
	if err := a.MoveTo(ctx, tx, ty, tz, false); err != nil {
		return err
	}
	return a.stabilizeSneaking(ctx)
}

// LineToAndSneak moves in a straight line to a position and then starts sneaking.
// This is useful for ending movement on ladders or edges where sneaking holds position.
func (a *agent) LineToAndSneak(ctx context.Context, tx, ty, tz float64) error {
	if err := a.LineTo(ctx, tx, ty, tz, false); err != nil {
		return err
	}
	return a.stabilizeSneaking(ctx)
}

// MoveUpAndSneak moves the bot vertically and then starts sneaking to hold position.
// This is useful for climbing ladders where the agent needs to stay at the destination.
// The sneak is started before the final position update and maintained with continued
// position packets to prevent falling.
func (a *agent) MoveUpAndSneak(ctx context.Context, dist float64) error {
	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return errors.New("position not initialized")
	}
	x, y, z := pos.X, pos.Y, pos.Z

	const stepSize = 0.2
	const stepDelay = 50 * time.Millisecond
	steps := int(math.Ceil(math.Abs(dist) / stepSize))
	targetY := y + dist

	// Move up to the destination
	for i := range steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		prog := float64(i+1) / float64(steps)
		if prog > 1 {
			prog = 1
		}
		ny := y + dist*prog

		// Start sneaking a few steps before the end to ensure we're sneaking
		// when we reach the destination
		if i >= steps-3 && !a.moveExec.IsSneaking() {
			if err := a.moveExec.StartSneaking(); err != nil {
				return err
			}
		}

		if err := a.moveExec.SendPosition(x, ny, z, true); err != nil {
			return err
		}
		if err := sleepWithContext(ctx, stepDelay); err != nil {
			return err
		}
	}

	// Continue sending position updates while sneaking to stabilize
	// This prevents the server from applying gravity before the sneak takes effect
	// The executor automatically sends sneak packets with each position update when sneaking
	const stabilizationTicks = 20
	for i := 0; i < stabilizationTicks; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := a.moveExec.SendPosition(x, targetY, z, true); err != nil {
			return err
		}
		if err := sleepWithContext(ctx, stepDelay); err != nil {
			return err
		}
	}

	return nil
}

// StopSneaking stops the sneaking state.
func (a *agent) StopSneaking() error {
	if a.moveExec != nil {
		return a.moveExec.StopSneaking()
	}
	return nil
}

// SetStandingSneak records a durable standing-sneak intent - see
// models.MovementExecutor.SetStandingSneak's own doc comment. A no-op if
// no movement executor is active.
func (a *agent) SetStandingSneak(enabled bool) {
	if a.moveExec != nil {
		a.moveExec.SetStandingSneak(enabled)
	}
}

// StartSneaking starts sneaking.
func (a *agent) StartSneaking() error {
	if a.moveExec != nil {
		return a.moveExec.StartSneaking()
	}
	return nil
}

// FindPath computes a path without moving.
func (a *agent) FindPath(ctx context.Context, tx, ty, tz float64) (*models.Path, error) {
	if a.pathfind == nil {
		return nil, errors.New("pathfinding not available")
	}
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return nil, errors.New("position not initialized")
	}
	start := models.V3{X: pos.X, Y: pos.Y, Z: pos.Z}
	goal := models.V3{X: tx, Y: ty, Z: tz}
	maxSteps := max(int(start.DistanceTo(goal)*150), 10000)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	path, err := a.pathfind.FindPath(ctx, start, goal, maxSteps)
	if err != nil {
		return nil, err
	}
	if !path.Found {
		return nil, errors.New("no path found")
	}
	return path, nil
}

// ExecutePath executes a precomputed path.
func (a *agent) ExecutePath(ctx context.Context, path *models.Path) error {
	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}
	if path == nil || !path.Found {
		return errors.New("no valid path to execute")
	}
	return a.followPath(ctx, path)
}

// LookAt rotates the bot's head to face a target position (head only, body stays in place).
func (a *agent) LookAt(ctx context.Context, x, y, z float64) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}
	return a.moveExec.LookAt(x, y, z, true)
}

// TurnTowards rotates the bot's body to face a target position (entire body turns).
func (a *agent) TurnTowards(ctx context.Context, x, y, z float64) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}

	// Get current position
	pos, _, _, initialized := a.GetPosition()
	if !initialized {
		return errors.New("bot position not initialized")
	}
	botX, botY, botZ := pos.X, pos.Y, pos.Z

	// Use physics package to calculate yaw consistently with arrow firing
	// CRITICAL: Use arrow spawn height (1.52), not eye height (1.62)
	// This ensures pitch calculation matches physics system expectations
	botOrigin := models.V3{X: botX, Y: botY + a.getEyeHeight() - .1, Z: botZ}
	targetPos := models.V3{X: x, Y: y, Z: z}

	// Calculate yaw using physics formula: atan2(dZ, dX) - 90
	// This matches YawForStartTarget and ensures consistency
	yaw := physics.YawForStartTarget(botOrigin, targetPos)

	// Calculate pitch based on arrow spawn height (1.52, not 1.62)
	// Arrow spawns at: eye - 0.1 = (standing height 1.62) - 0.1 = 1.52
	dy := y - (botY + a.getEyeHeight() - .1)
	dx := x - botX
	dz := z - botZ
	horizontalDist := math.Sqrt(dx*dx + dz*dz)
	pitch := -math.Atan2(dy, horizontalDist) * 180 / math.Pi

	// Send position and rotation to update body orientation
	return a.moveExec.SendPositionAndRotation(botX, botY, botZ, yaw, pitch, true)
}

// Follow starts following a target player by name.
func (a *agent) Follow(ctx context.Context, target string) error {
	_ = ctx
	a.followingMu.RLock()
	fm := a.followMgr
	a.followingMu.RUnlock()
	if fm == nil {
		return errors.New("follow system not available")
	}
	return fm.Start(target)
}

// StopFollow stops any active follow behavior.
func (a *agent) StopFollow(ctx context.Context) error {
	_ = ctx
	a.followingMu.RLock()
	fm := a.followMgr
	a.followingMu.RUnlock()
	if fm == nil {
		return errors.New("follow system not available")
	}
	if !fm.IsActive() {
		return nil
	}
	return fm.Stop()
}

// FollowStatus returns the follow manager status string.
func (a *agent) FollowStatus(ctx context.Context) string {
	select {
	case <-ctx.Done():
		return "Context cancelled"
	default:
	}
	a.followingMu.RLock()
	fm := a.followMgr
	a.followingMu.RUnlock()
	if fm == nil {
		return "Follow system not available"
	}
	return fm.GetStatus()
}

// ChatEvents exposes chat message events.
func (a *agent) ChatEvents(ctx context.Context) <-chan string {
	// Context parameter allows caller to respect cancellation
	// ChatEvents itself returns a channel; the caller is responsible for
	// listening on both the channel and ctx.Done()
	return a.chatEvents
}

// MoveTo performs pathfinding-based movement to the target.
func (a *agent) MoveTo(ctx context.Context, tx, ty, tz float64, notifyChat bool) error {
	if a.pathfind == nil {
		return errors.New("pathfinding not available")
	}

	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}

	pos, ok := a.GetPositionSimple()
	if !ok {
		return errors.New("position not initialized")
	}
	x, y, z := pos.X, pos.Y, pos.Z

	finalGoal := models.V3{
		X: math.Floor(tx),
		Y: math.Floor(ty),
		Z: math.Floor(tz),
	}
	currentPos := models.V3{
		X: math.Floor(x),
		Y: math.Floor(y),
		Z: math.Floor(z),
	}

	if currentPos == finalGoal {
		if notifyChat {
			_ = a.SendChat("Already at target position")
		}
		a.logf("[MoveTo] Already at target position")
		return nil
	}

	if notifyChat {
		_ = a.SendChat(fmt.Sprintf("Navigating from (%.0f, %.0f, %.0f) to (%.0f, %.0f, %.0f)", x, y, z, finalGoal.X, finalGoal.Y, finalGoal.Z))
	}

	a.logf("[MoveTo] Pathfinding from (%.0f, %.0f, %.0f) to (%.0f, %.0f, %.0f)",
		currentPos.X, currentPos.Y, currentPos.Z, finalGoal.X, finalGoal.Y, finalGoal.Z)

	// Use HPA* to find and follow the full path directly - the error
	// return below is unconditional (fixed 2026-11-07): it used to live
	// inside the `if notifyChat` block above it, so a pathfinding failure
	// for the RL path (MoveToQuiet, notifyChat=false - see that type's own
	// doc comment) silently returned nil instead, reporting success for a
	// move that never happened. Found live: a dispatched goto to a
	// genuinely unreachable target (seen with -clone-area-jitter widening
	// which window of a seeded template gets cloned) resolved instantly,
	// "succeeding" every single time, so the policy kept redispatching the
	// identical impossible move forever - nothing downstream of this ever
	// saw an error to act on. notifyChat only ever controlled the chat
	// narration; it was never meant to gate whether the caller learns the
	// move failed at all.
	if err := a.pathfindAndFollow(ctx, currentPos, finalGoal); err != nil {
		if notifyChat {
			_ = a.SendChat(fmt.Sprintf("pathfindAndFollow - Pathfinding failed: %v", err.Error()))
		}
		return fmt.Errorf("pathfinding failed: %w", err)
	}

	if notifyChat {
		_ = a.SendChat(fmt.Sprintf("Arrived at (%.0f, %.0f, %.0f)", finalGoal.X, finalGoal.Y, finalGoal.Z))
	}
	return nil

}

// LineTo performs straight-line movement (for flat worlds only).
func (a *agent) LineTo(ctx context.Context, tx, ty, tz float64, notifyChat bool) error {
	if a.moveExec == nil {
		return errors.New("movement executor not available")
	}

	pos, _, _, ok := a.GetPosition()
	if !ok {
		return errors.New("position not initialized")
	}
	x, y, z := pos.X, pos.Y, pos.Z
	dx, dy, dz := tx-x, ty-y, tz-z
	total := math.Sqrt(dx*dx + dy*dy + dz*dz)
	if total == 0 {
		return nil
	}

	if err := a.moveExec.LookAt(tx, ty, tz, true); err != nil {
		return err
	}

	const stepSize = 0.2
	const stepDelay = 50 * time.Millisecond
	steps := int(math.Ceil(total / stepSize))
	if steps == 0 {
		return nil
	}
	for i := range steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		prog := float64(i+1) / float64(steps)
		if prog > 1 {
			prog = 1
		}
		nx, ny, nz := x+dx*prog, y+dy*prog, z+dz*prog
		if err := a.moveExec.SendPosition(nx, ny, nz, true); err != nil {
			return err
		}
		if err := sleepWithContext(ctx, stepDelay); err != nil {
			return err
		}
	}

	if notifyChat {
		_ = a.SendChat(fmt.Sprintf("Arrived at (%.2f, %.2f, %.2f)", tx, ty, tz))
	}
	return nil
}

// blockInteractionSetup performs the common setup for block interactions.
// Returns the hit point, block coordinates, and cursor coordinates relative to the block.
// Returns an error if the context is cancelled or line of sight cannot be established.
func (a *agent) blockInteractionSetup(ctx context.Context, x, y, z float64) (hitX, hitY, hitZ, blockX, blockY, blockZ, cursorX, cursorY, cursorZ float32, err error) {
	if ctx.Err() != nil {
		err = ctx.Err()
		return
	}

	canAccess, hitPtX, hitPtY, hitPtZ, err := a.hasLineOfSightForAccess(ctx, x, y, z)
	if err != nil {
		return
	}
	if !canAccess {
		err = errors.New("no line of sight to block")
		return
	}

	// Calculate block coordinates (floored from world position)
	blkX := math.Floor(x)
	blkY := math.Floor(y)
	blkZ := math.Floor(z)

	// Calculate cursor coordinates relative to block (0-1 within the block)
	crsX := float32(clampFloat64(hitPtX-blkX, 0, 1))
	crsY := float32(clampFloat64(hitPtY-blkY, 0, 1))
	crsZ := float32(clampFloat64(hitPtZ-blkZ, 0, 1))

	return float32(hitPtX), float32(hitPtY), float32(hitPtZ),
		float32(blkX), float32(blkY), float32(blkZ),
		crsX, crsY, crsZ, nil
}

// OpenContainerAt opens a container at the specified position.
//
// The face, cursor and look direction all come from the same visible point
// on a face turned toward the bot (lineOfSightFaceFrom), so the click is
// one a real client could make. face is ignored when such a point is found;
// it is only the fallback for OpenContainer's own face choice otherwise.
func (a *agent) OpenContainerAt(ctx context.Context, x, y, z float64, face models.BlockFace, timeout time.Duration) (byte, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return 0, errors.New("position not initialized")
	}
	visible, hit, hitFace, err := a.lineOfSightFaceFrom(ctx, pos.X, pos.Y+a.getEyeHeight(), pos.Z, x, y, z)
	if err != nil {
		return 0, err
	}
	if !visible {
		return 0, errors.New("no line of sight to block")
	}
	bx, by, bz := math.Floor(x), math.Floor(y), math.Floor(z)
	cursorX := float32(clampFloat64(hit.X-bx, 0, 1))
	cursorY := float32(clampFloat64(hit.Y-by, 0, 1))
	cursorZ := float32(clampFloat64(hit.Z-bz, 0, 1))
	return a.openContainerAimed(models.V3{X: x, Y: y, Z: z}, hitFace, hit, timeout, cursorX, cursorY, cursorZ)
}

// UseItemOnBlock uses the held item on a block.
func (a *agent) UseItemOnBlock(ctx context.Context, x, y, z float64, face models.BlockFace, hand models.Hand) error {
	_, _, _, _, _, _, cursorX, cursorY, cursorZ, err := a.blockInteractionSetup(ctx, x, y, z)
	if err != nil {
		return err
	}
	usage, err := a.itemUsageOrCreate()
	if err != nil {
		return err
	}
	return usage.UseItemOnBlockWithCursor(models.V3{X: x, Y: y, Z: z}, face, hand, cursorX, cursorY, cursorZ)
}

// UseItemOnEntity uses the held item on an entity.
func (a *agent) UseItemOnEntity(ctx context.Context, entityID int32, hand models.Hand, sneaking bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	usage, err := a.itemUsageOrCreate()
	if err != nil {
		return err
	}
	return usage.UseItemOnEntity(entityID, hand, sneaking)
}

// AttackEntity sends a left-click attack against an entity. This is the
// transport-level combat primitive; it deliberately does not choose targets,
// weapons, spacing, or attack timing. Those decisions belong to the combat
// controller built on top of AgentActions.
func (a *agent) AttackEntity(ctx context.Context, entityID int32, sneaking bool) error {
	return a.attackEntityAtRange(ctx, entityID, sneaking, models.InteractReachDistance)
}

func (a *agent) attackEntityAtRange(ctx context.Context, entityID int32, sneaking bool, maxReach float64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entities := a.GetTrackedEntities()
	target, ok := entities[entityID]
	if !ok || target.Removed {
		return fmt.Errorf("cannot attack entity %d: target is not tracked", entityID)
	}
	position, _, _, initialized := a.GetPosition()
	if !initialized {
		return errors.New("cannot attack entity: position not initialized")
	}
	targetPosition := models.V3{X: target.X, Y: target.Y, Z: target.Z}
	if position.DistanceTo(targetPosition) > maxReach {
		return fmt.Errorf("cannot attack entity %d: target is beyond reach", entityID)
	}
	visible, err := a.HasLineOfSight(ctx, target.X, target.Y, target.Z)
	if err != nil {
		return fmt.Errorf("check attack line of sight: %w", err)
	}
	if !visible {
		return fmt.Errorf("cannot attack entity %d: target is not visible", entityID)
	}
	usage, err := a.itemUsageOrCreate()
	if err != nil {
		return err
	}
	a.combatMu.Lock()
	defer a.combatMu.Unlock()
	now := time.Now()
	if !combat.ReadyToAttack(now, a.lastCombatAttack, combat.MeleeWeapon) {
		return fmt.Errorf("cannot attack entity %d: melee attack is on cooldown", entityID)
	}
	if err := usage.AttackEntity(entityID, sneaking); err != nil {
		return err
	}
	a.lastCombatAttack = now
	return nil
}

// HasLineOfSight checks if the agent can see the target position.
func (a *agent) HasLineOfSight(ctx context.Context, tx, ty, tz float64) (bool, error) {
	world := a.GetWorld()
	if world == nil {
		return false, errors.New("world not available")
	}
	if a.blockMgr == nil {
		return false, errors.New("block manager not available")
	}
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return false, errors.New("position not initialized")
	}
	x, y, z := pos.X, pos.Y, pos.Z
	ox := x
	oy := y + a.getEyeHeight()
	oz := z
	dx := tx - ox
	dy := ty - oy
	dz := tz - oz
	dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
	if dist == 0 {
		return true, nil
	}
	dirX := dx / dist
	dirY := dy / dist
	dirZ := dz / dist

	walker := newVoxelRayWalker(ox, oy, oz, dirX, dirY, dirZ)

	maxSteps := int(dist*3) + 8
	for stepCount := 0; stepCount < maxSteps; stepCount++ {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if stepCount > 0 {
			ix, iy, iz := walker.cell()
			blocked, err := a.blockOccludesRay(ctx, ix, iy, iz, ox, oy, oz, dirX, dirY, dirZ, dist)
			if err != nil {
				return false, err
			}
			if blocked {
				return false, nil
			}
		}

		// Compare with a small epsilon, not a strict >: when the target sits
		// exactly on an integer voxel boundary (e.g. a dropped item summoned
		// at Y=0.0, resting exactly on the floor block's top face), nextT can
		// equal dist to within floating-point error. Without the epsilon,
		// the strict "nextT > dist" comparison lets the walk take one more
		// step past the destination, into the solid block just below/beside
		// it, and the following iteration's occlusion check on that
		// overshoot voxel falsely reports the target as not visible — found
		// live via testing/lookaround_test.go summoning an item at integer
		// coordinates right next to the bot.
		if walker.nextT() > dist-1e-6 {
			break
		}
		walker.advance()
	}

	return true, nil
}

// FindVisibleEntity returns the nearest visible entity of the given type.
func (a *agent) FindVisibleEntity(ctx context.Context, entityTypeID int32, maxDistance float64) (int32, float64, float64, float64, bool, error) {
	entities := a.GetTrackedEntities()
	if len(entities) == 0 {
		return 0, 0, 0, 0, false, nil
	}
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return 0, 0, 0, 0, false, errors.New("position not initialized")
	}
	bestDist := math.MaxFloat64
	var bestID int32
	var bestX, bestY, bestZ float64
	for _, ent := range entities {
		if ent.Removed || ent.EntityType != entityTypeID {
			continue
		}
		d := pos.DistanceTo(models.V3{X: ent.X, Y: ent.Y, Z: ent.Z})
		if maxDistance > 0 && d > maxDistance {
			continue
		}
		visible, err := a.HasLineOfSight(ctx, ent.X, ent.Y, ent.Z)
		if err != nil {
			return 0, 0, 0, 0, false, err
		}
		if !visible {
			continue
		}
		if d < bestDist {
			bestDist = d
			bestID = ent.EntityID
			bestX, bestY, bestZ = ent.X, ent.Y, ent.Z
		}
	}
	if bestDist == math.MaxFloat64 {
		return 0, 0, 0, 0, false, nil
	}
	return bestID, bestX, bestY, bestZ, true, nil
}

// FindAllVisibleEntitiesInSphere returns every tracked entity within radius
// blocks that the agent has a clear line of sight to, sorted by distance —
// the entity analogue of FindAllVisibleBlocksInSphere. Unlike
// FindVisibleEntity/FindNearestVisibleItem, this isn't filtered to one
// entity type: it's the general "look around" primitive.
func (a *agent) FindAllVisibleEntitiesInSphere(ctx context.Context, radius float64) ([]models.VisibleEntityInfo, error) {
	entities := a.GetTrackedEntities()
	if len(entities) == 0 {
		return []models.VisibleEntityInfo{}, nil
	}
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return nil, errors.New("position not initialized")
	}
	results := make([]models.VisibleEntityInfo, 0, len(entities))
	for _, ent := range entities {
		if ent.Removed {
			continue
		}
		d := pos.DistanceTo(models.V3{X: ent.X, Y: ent.Y, Z: ent.Z})
		if radius > 0 && d > radius {
			continue
		}
		visible, err := a.HasLineOfSight(ctx, ent.X, ent.Y, ent.Z)
		if err != nil {
			return nil, err
		}
		if !visible {
			continue
		}
		typeName := "unknown"
		if a.entityRegistry != nil {
			typeName = string(a.entityRegistry.GetEntityType(ent.EntityID))
		}
		results = append(results, models.VisibleEntityInfo{
			EntityID:   ent.EntityID,
			EntityType: ent.EntityType,
			TypeName:   typeName,
			X:          ent.X,
			Y:          ent.Y,
			Z:          ent.Z,
			Distance:   d,
		})
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Distance < results[j].Distance
	})
	return results, nil
}

// FindNearestVisibleItem searches for the nearest visible dropped-item
// entity (minecraft:item) within maxDistance blocks — a thin wrapper around
// FindVisibleEntity that resolves the "minecraft:item" entity type ID
// itself, so callers (chat actions in particular) don't need registry
// access of their own.
func (a *agent) FindNearestVisibleItem(ctx context.Context, maxDistance float64) (int32, float64, float64, float64, bool, error) {
	itemTypeID, ok := a.GetEntityTypeID("minecraft:item")
	if !ok {
		return 0, 0, 0, 0, false, errors.New("minecraft:item entity type not found in registry")
	}
	return a.FindVisibleEntity(ctx, itemTypeID, maxDistance)
}

// FindNearestVisibleItemOfType is FindNearestVisibleItem filtered to
// dropped-item entities actually carrying itemName — see
// models.CommandAgent's own doc comment for why FindNearestVisibleItem
// alone can't do this (it only filters by entity type, not stack content).
// A dropped item's stack contents (ItemID/HasItem, trackedEntity,
// tracking.go) arrive via ClientboundSetEntityMetadata the same way health
// does for a mob — already parsed and stored for every other purpose
// (GetTrackedEntities' own TrackedEntityInfo already carries them), just
// never filtered on before this existed. found is false (not an error) if
// itemName's stack content hasn't been resolved yet for any candidate
// entity (metadata simply hasn't arrived), the same "not ready yet, not
// broken" treatment FindVisibleBlock gives an unloaded chunk.
func (a *agent) FindNearestVisibleItemOfType(ctx context.Context, itemName string, maxDistance float64) (entityID int32, x, y, z float64, found bool, err error) {
	itemTypeID, ok := a.GetEntityTypeID("minecraft:item")
	if !ok {
		return 0, 0, 0, 0, false, errors.New("minecraft:item entity type not found in registry")
	}
	a.itemMgrMu.RLock()
	itemMgr := a.itemMgr
	a.itemMgrMu.RUnlock()
	if itemMgr == nil {
		return 0, 0, 0, 0, false, errors.New("item manager not ready")
	}
	normalized := normalizeItemName(itemName)

	entities := a.GetTrackedEntities()
	pos, _, _, posOK := a.GetPosition()
	if !posOK {
		return 0, 0, 0, 0, false, errors.New("position not initialized")
	}

	bestDist := math.MaxFloat64
	var bestID int32
	var bestX, bestY, bestZ float64
	for _, ent := range entities {
		if ent.Removed || ent.EntityType != itemTypeID || !ent.HasItem {
			continue
		}
		if normalizeItemName(itemMgr.GetItemNameByID(ent.ItemID)) != normalized {
			continue
		}
		d := pos.DistanceTo(models.V3{X: ent.X, Y: ent.Y, Z: ent.Z})
		if maxDistance > 0 && d > maxDistance {
			continue
		}
		visible, visErr := a.HasLineOfSight(ctx, ent.X, ent.Y, ent.Z)
		if visErr != nil {
			return 0, 0, 0, 0, false, visErr
		}
		if !visible {
			continue
		}
		if d < bestDist {
			bestDist = d
			bestID = ent.EntityID
			bestX, bestY, bestZ = ent.X, ent.Y, ent.Z
		}
	}
	if bestDist == math.MaxFloat64 {
		return 0, 0, 0, 0, false, nil
	}
	return bestID, bestX, bestY, bestZ, true, nil
}

// FindNearestVisibleEntityOfType searches for the nearest visible entity
// of entityTypeName (e.g. "minecraft:horse", "minecraft:zombie") within
// maxDistance blocks — a thin wrapper around FindVisibleEntity that
// resolves the entity type ID itself, mirroring FindNearestVisibleItem's
// own shape exactly (the item-content-aware FindNearestVisibleItemOfType
// above needed real filtering logic because dropped items all share one
// entity type; a mob/vehicle type IS the entity type, so this is a
// straight pass-through once the name is resolved). Needed for rlenv's
// Mob Riding (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 4) and
// Combat (that plan's Phase 5) tasks, to resolve/observe a SPECIFIC
// entity type rather than "whatever's nearest" the way
// FindAllVisibleEntitiesInSphere reports everything unfiltered.
func (a *agent) FindNearestVisibleEntityOfType(ctx context.Context, entityTypeName string, maxDistance float64) (entityID int32, x, y, z float64, found bool, err error) {
	typeID, ok := a.GetEntityTypeID(normalizeItemName(entityTypeName))
	if !ok {
		return 0, 0, 0, 0, false, fmt.Errorf("%s entity type not found in registry", entityTypeName)
	}
	return a.FindVisibleEntity(ctx, typeID, maxDistance)
}

// shellOffsetsCache memoizes computeShellOffsets by radius - see
// shellOffsets' own doc comment on why this is safe and worth doing.
var (
	shellOffsetsCacheMu sync.RWMutex
	shellOffsetsCache   = map[int][][3]int{}
)

// shellOffsets returns every integer (dx, dy, dz) offset whose Chebyshev
// distance from the origin is exactly r - i.e. max(|dx|,|dy|,|dz|) == r -
// the surface of a (2r+1)^3 cube, each cell visited exactly once (r==0 is
// just the origin itself). Enumerating cells shell-by-shell like this,
// rather than scanning the full (2r+1)^3 cube every time, lets a caller
// search outward from a point and stop as soon as it can prove no closer
// match remains, without ever re-visiting a cell already checked by a
// smaller shell - the union of every shell 0..R is exactly the full cube
// [-R,R]^3, so the total work across a full scan is unchanged; only the
// early-exit behavior changes. See FindVisibleBlock for the caller that
// motivated this (a brute-force full-cube scan at radius 32 - ~274,625
// cells - was measured taking over a minute under `go test -race`, despite
// realistic targets normally sitting within a few blocks).
//
// Memoized per r (see docs/plans/FIND_VISIBLE_BLOCK_PERFORMANCE_PLAN.md
// item 1, local/untracked): the result depends only on r, never on world
// state or caller identity, yet FindVisibleBlock calls this once per shell
// on every invocation - once per rlenv.Step during RL training, typically
// at a small, fixed handful of distinct maxDistance values
// (Config.MineSearchRadius, mineSearchRadius, craftTableSearchRadius).
// Recomputing (and, since this session's nearest-first sort was added,
// re-sorting) the same shell geometry on every call was pure waste. Safe
// to share the cached slice across callers: nothing mutates a returned
// slice in place today (FindVisibleBlock only ranges over it) - if a
// future caller ever needs to reorder or filter its own copy, it must
// copy first rather than mutate what this returns.
func shellOffsets(r int) [][3]int {
	shellOffsetsCacheMu.RLock()
	cached, ok := shellOffsetsCache[r]
	shellOffsetsCacheMu.RUnlock()
	if ok {
		return cached
	}

	shellOffsetsCacheMu.Lock()
	defer shellOffsetsCacheMu.Unlock()
	// Re-check under the write lock: another goroutine may have computed
	// and cached r while this one was waiting for the lock.
	if cached, ok := shellOffsetsCache[r]; ok {
		return cached
	}
	offsets := computeShellOffsets(r)
	shellOffsetsCache[r] = offsets
	return offsets
}

// computeShellOffsets does the actual enumeration shellOffsets memoizes -
// see shellOffsets' own doc comment for the geometry and caching rationale.
func computeShellOffsets(r int) [][3]int {
	if r == 0 {
		return [][3]int{{0, 0, 0}}
	}
	offsets := make([][3]int, 0, 24*r*r)
	// +-X faces: full Y/Z range.
	for _, dx := range [2]int{-r, r} {
		for dy := -r; dy <= r; dy++ {
			for dz := -r; dz <= r; dz++ {
				offsets = append(offsets, [3]int{dx, dy, dz})
			}
		}
	}
	// +-Y faces: X range excludes the +-r edges the X faces already covered.
	for _, dy := range [2]int{-r, r} {
		for dx := -r + 1; dx <= r-1; dx++ {
			for dz := -r; dz <= r; dz++ {
				offsets = append(offsets, [3]int{dx, dy, dz})
			}
		}
	}
	// +-Z faces: X and Y ranges exclude the +-r edges already covered above.
	for _, dz := range [2]int{-r, r} {
		for dx := -r + 1; dx <= r-1; dx++ {
			for dy := -r + 1; dy <= r-1; dy++ {
				offsets = append(offsets, [3]int{dx, dy, dz})
			}
		}
	}

	// A shell's own cells aren't equidistant - face centers sit at Euclidean
	// distance r, corners at r*sqrt(3). Sorting nearest-first lets
	// FindVisibleBlock's within-shell distance pruning (skip the LOS
	// raycast once a cell can no longer beat the best match found so far)
	// start paying off as early as possible within the shell, instead of
	// only once the whole shell has been scanned.
	sort.Slice(offsets, func(i, j int) bool {
		return offsetDistSq(offsets[i]) < offsetDistSq(offsets[j])
	})
	return offsets
}

// offsetDistSq is the squared Euclidean length of a shellOffsets cell,
// used only to order cells within a shell nearest-first - see shellOffsets.
func offsetDistSq(off [3]int) int {
	return off[0]*off[0] + off[1]*off[1] + off[2]*off[2]
}

// findVisibleBlockTimeout bounds one FindVisibleBlock call's own search,
// regardless of maxDistance or whatever deadline ctx itself already
// carries (context.WithTimeout only ever tightens a deadline, never loosens
// one, so a caller with a shorter bound of its own — e.g. Environment.
// Step's StepTimeout-derived context — is unaffected).
//
// Found necessary, not merely tidy: this used to have no bound of its own
// at all, relying entirely on whatever maxDistance a caller happened to
// pass. shellOffsets(r)'s per-shell cost grows roughly with r², so a large
// maxDistance searching for a block that's genuinely absent (or only
// present much farther away) could — and did, live, 2026-09-10 — take
// minutes: an untrained rlenv policy dispatching "mine" by block name
// (rather than Environment's own already-resolved coordinates — see
// rlenv/action.go's ActionMine) triggered a search out to actions/
// commands.go's own default radius, unrelated to and much larger than
// Environment's own MineSearchRadius, that ran for 9m43s and 1m12s+ before
// being killed only by the whole process's own shutdown. This constant is
// the backstop that makes "genuinely absent" fail fast (a real "not found"
// result) instead of grinding for however long the search space takes to
// exhaust, no matter what a future caller's own maxDistance turns out to
// be.
// var, not const, so a test can temporarily shrink it rather than waiting
// out the real 5 seconds to exercise the timeout path.
var findVisibleBlockTimeout = 5 * time.Second

// findVisibleBlockTimedOut reports whether ctx's own error is due to
// findVisibleBlockTimeout having elapsed, rather than the original
// caller-supplied context (callerCtx) itself being cancelled or expired —
// see findVisibleBlockTimeout's own doc comment for why this distinction
// matters: our own internal timeout firing should read as an ordinary
// "nothing found within the time we're willing to spend" (found=false,
// err=nil), not an error the caller has to handle, while the caller's own
// context actually dying is still a real error to propagate.
func findVisibleBlockTimedOut(ctx, callerCtx context.Context) bool {
	return ctx.Err() != nil && callerCtx.Err() == nil
}

// FindVisibleBlock searches for the nearest visible block by name, scanning
// outward shell-by-shell (see shellOffsets) so a nearby match - the common
// case - short-circuits the search instead of always paying for the full
// maxDistance cube. Bounded by findVisibleBlockTimeout regardless of
// maxDistance — see its own doc comment.
func (a *agent) FindVisibleBlock(ctx context.Context, blockName string, maxDistance int) (float64, float64, float64, bool, error) {
	callerCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, findVisibleBlockTimeout)
	defer cancel()
	world := a.GetWorld()
	if world == nil {
		return 0, 0, 0, false, errors.New("world not available")
	}
	if a.blockMgr == nil {
		return 0, 0, 0, false, errors.New("block manager not available")
	}
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return 0, 0, 0, false, errors.New("position not initialized")
	}

	if maxDistance <= 0 {
		maxDistance = 8
	}
	targetName := strings.ToLower(blockName)
	baseX, baseY, baseZ := math.Floor(pos.X), math.Floor(pos.Y), math.Floor(pos.Z)
	// Tracked squared, not as an actual distance: every use below is a
	// comparison (">", ">="), never an output value - FindVisibleBlock
	// returns coordinates, not a distance - and a > b iff a*a > b*b for
	// non-negative a, b, so comparing squared values gives the identical
	// answer without ever calling math.Sqrt on the per-candidate hot path
	// (see docs/plans/FIND_VISIBLE_BLOCK_PERFORMANCE_PLAN.md item 3,
	// local/untracked).
	bestDistSq := math.MaxFloat64
	var bestX, bestY, bestZ float64
	// Memoizes blockStateMatchesName per state ID for this call only - see
	// that method's own doc comment (docs/plans/FIND_VISIBLE_BLOCK_PERFORMANCE_PLAN.md
	// item 2, local/untracked).
	nameMatchCache := make(map[uint32]bool)
	// candidatesConsidered/candidatesUnloaded feed findVisibleBlockUnloadedWarning
	// below - see its own doc comment for why this counts rather than logs
	// inline.
	var candidatesConsidered, candidatesUnloaded int

	for r := 0; r <= maxDistance; r++ {
		// Once a match is found, no cell in a farther shell can possibly be
		// closer than it - see shellOffsets' doc comment. rr compares
		// against bestDistSq the same way r would against bestDist.
		rr := float64(r) * float64(r)
		if bestDistSq != math.MaxFloat64 && rr > bestDistSq {
			break
		}
		for _, off := range shellOffsets(r) {
			if ctx.Err() != nil {
				if findVisibleBlockTimedOut(ctx, callerCtx) {
					return 0, 0, 0, false, nil
				}
				return 0, 0, 0, false, ctx.Err()
			}
			cx := baseX + float64(off[0])
			cy := baseY + float64(off[1])
			cz := baseZ + float64(off[2])
			candidatesConsidered++
			stateID, loaded := world.GetBlockAt(cx, cy, cz)
			if !loaded {
				candidatesUnloaded++
				continue
			}
			if stateID == 0 {
				continue
			}
			matches, cached := nameMatchCache[stateID]
			if !cached {
				matches = a.blockStateMatchesName(stateID, targetName)
				nameMatchCache[stateID] = matches
			}
			if !matches {
				continue
			}
			if a.isReservedPosition(cx, cy, cz) {
				// Skip a block this agent has already claimed by building
				// something there — see Part 4 of
				// docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md. Treated the
				// same as "not a match" so the search keeps looking
				// outward for a non-reserved candidate instead of ever
				// picking a structure's own block as material to mine.
				continue
			}

			ddx := (cx + 0.5) - pos.X
			ddy := (cy + 0.5) - pos.Y
			ddz := (cz + 0.5) - pos.Z
			distSq := ddx*ddx + ddy*ddy + ddz*ddz
			if distSq >= bestDistSq {
				// Already can't beat the best match found so far, in this
				// shell or an earlier one - skip the LOS raycast (the
				// expensive part: up to several surface-point rays) rather
				// than pay for a visibility check whose answer can't
				// change the result either way.
				continue
			}

			visible, _, _, _, err := a.hasLineOfSightForAccess(ctx, cx, cy, cz)
			if err != nil {
				if findVisibleBlockTimedOut(ctx, callerCtx) {
					return 0, 0, 0, false, nil
				}
				return 0, 0, 0, false, err
			}
			if !visible {
				continue
			}

			bestDistSq = distSq
			bestX, bestY, bestZ = cx, cy, cz
		}
	}
	if bestDistSq == math.MaxFloat64 {
		if msg, ok := findVisibleBlockUnloadedWarning(targetName, maxDistance, candidatesConsidered, candidatesUnloaded); ok {
			a.logf("%s", msg)
		}
		return 0, 0, 0, false, nil
	}
	return bestX, bestY, bestZ, true, nil
}

// findVisibleBlockUnloadedWarning decides whether FindVisibleBlock's failure
// to find blockName is worth flagging as possibly spurious: it found nothing
// to report ("not there") and "some fraction of what it searched was never
// loaded, so it couldn't tell" are indistinguishable to a caller unless this
// says so. Only fires on an outright failure — a successful find or a call
// where everything was loaded (candidatesUnloaded == 0, the overwhelming
// common case for an established bot in its own long-lived working area)
// stays silent, so this costs nothing in the normal case and only speaks up
// when there's something to actually investigate.
//
// Found live (2026-09-27): a freshly-teleported standalone bot
// (mc-rsi-trainer's cmd/rsi-infer, a location it had never visited before)
// searched an entire episode without ever finding a target block that
// genuinely-loaded chunks nearby did contain — TeleportTo's own chunk-sync
// wait (see waitForChunkLoaded) only confirmed the teleport destination's
// own chunk, not the wider area a search radius like this one reaches into,
// so a neighboring chunk simply hadn't arrived on this bot's own connection
// yet. Nothing surfaced that at the time; this is what should have.
func findVisibleBlockUnloadedWarning(targetName string, maxDistance, candidatesConsidered, candidatesUnloaded int) (string, bool) {
	if candidatesUnloaded == 0 {
		return "", false
	}
	return fmt.Sprintf(
		"FindVisibleBlock(%q, radius=%d): found nothing, but %d of %d candidates searched had an unloaded chunk — this may be a false negative, not a real absence",
		targetName, maxDistance, candidatesUnloaded, candidatesConsidered,
	), true
}

// blockStateMatchesName reports whether stateID's block name matches
// targetName (already lowercased) - factored out of FindVisibleBlock so its
// result can be memoized per state ID for the duration of one call
// (nameMatchCache): resolving a name costs two blockMgr lookups plus a
// fresh strings.ToLower allocation, and real terrain repeats very few
// distinct state IDs across huge numbers of cells, so paying this cost once
// per distinct material instead of once per cell is a real, low-risk win
// (docs/plans/FIND_VISIBLE_BLOCK_PERFORMANCE_PLAN.md item 2,
// local/untracked).
//
// Preserves the exact pre-existing behavior of the inline check this
// replaces, not introduced fresh here: a state ID this agent's blockMgr
// can't resolve (BlockIDByStateID or GetByID returning ok=false) is treated
// as matching, not filtered out.
func (a *agent) blockStateMatchesName(stateID uint32, targetName string) bool {
	blockID, ok := a.blockMgr.BlockIDByStateID(stateID)
	if !ok {
		return true
	}
	block, ok := a.blockMgr.GetByID(blockID)
	if !ok {
		return true
	}
	return strings.ToLower(block.Name) == targetName
}

// BlockExistsInRadius reports whether any instance of blockName exists
// within radius blocks of (x, y, z), in loaded chunks, with no
// line-of-sight requirement - see rlenv.BuriedTargetAgent's own doc
// comment for why this needs to be a LOS-free sibling of FindVisibleBlock
// rather than reusing it: existence is all a destruction check needs, and
// skipping the LOS raycast makes this strictly cheaper too. Scans the
// same cubic volume FindVisibleBlock would (shellOffsets, early-exit on
// the first match found - unlike FindVisibleBlock's "keep looking for
// something closer," this only ever needs one), but around an explicit
// center rather than the bot's own current position: the caller is
// usually checking a buried target's Reset-time search anchor, not
// wherever the bot happens to be standing right now.
func (a *agent) BlockExistsInRadius(ctx context.Context, x, y, z float64, blockName string, radius int) (bool, error) {
	world := a.GetWorld()
	if world == nil {
		return false, errors.New("world not available")
	}
	if a.blockMgr == nil {
		return false, errors.New("block manager not available")
	}
	if radius <= 0 {
		radius = 8
	}
	targetName := strings.ToLower(blockName)
	baseX, baseY, baseZ := math.Floor(x), math.Floor(y), math.Floor(z)
	nameMatchCache := make(map[uint32]bool)

	for r := 0; r <= radius; r++ {
		for _, off := range shellOffsets(r) {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			cx := baseX + float64(off[0])
			cy := baseY + float64(off[1])
			cz := baseZ + float64(off[2])
			stateID, loaded := world.GetBlockAt(cx, cy, cz)
			if !loaded || stateID == 0 {
				continue
			}
			matches, cached := nameMatchCache[stateID]
			if !cached {
				matches = a.blockStateMatchesName(stateID, targetName)
				nameMatchCache[stateID] = matches
			}
			if matches {
				return true, nil
			}
		}
	}
	return false, nil
}

// FindAllVisibleBlocksInSphere returns all non-air blocks within the given radius that have line of sight.
// Uses efficient surface-based raycasting: only ~6000 rays for radius=32 instead of 137K block checks.
// Blocks are returned sorted by distance from the agent's eye position.
func (a *agent) FindAllVisibleBlocksInSphere(ctx context.Context, radius int) ([]models.VisibleBlockInfo, error) {
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return nil, errors.New("position not initialized")
	}
	if radius <= 0 {
		return []models.VisibleBlockInfo{}, nil
	}

	// Convert agent position to block coordinates
	blockPos := models.V3{
		X: pos.X,
		Y: pos.Y,
		Z: pos.Z,
	}

	return a.findAllVisibleSurfaceBlocks(ctx, blockPos, radius)
}

// FindLineOfSightAccessPoint returns a visible point on the target block for access interactions.
func (a *agent) FindLineOfSightAccessPoint(ctx context.Context, x, y, z float64) (float64, float64, float64, bool, error) {
	blockX := math.Floor(x)
	blockY := math.Floor(y)
	blockZ := math.Floor(z)
	visible, hitX, hitY, hitZ, err := a.hasLineOfSightForAccess(ctx, blockX, blockY, blockZ)
	if err != nil {
		return 0, 0, 0, false, err
	}
	if !visible {
		return 0, 0, 0, false, nil
	}
	return hitX, hitY, hitZ, true, nil
}

// MineBlockAt mines (breaks) the block at the given position.
// The agent looks at the block, sends a start-digging packet on the best face,
// waits for the calculated break time based on block hardness and held tool,
// then sends a finish-digging packet.
func (a *agent) MineBlockAt(ctx context.Context, blockPos models.V3, _ models.BlockFace) error {
	if a.versionHandler == nil {
		return errors.New("version handler not available")
	}
	actions := a.versionHandler.Play().Actions()
	if actions == nil {
		return errors.New("action handler not available")
	}

	// Block integer coordinates
	blockX := int(math.Floor(blockPos.X))
	blockY := int(math.Floor(blockPos.Y))
	blockZ := int(math.Floor(blockPos.Z))

	// A block that is visible but beyond reach (FindVisibleBlock's radius
	// is much larger than vanilla's ~4.5 blocks) can't be dug from here;
	// the server just ignores the packets. Walk to a spot within reach
	// first - but only if actually out of reach: close enough is good
	// enough, and digging needs reach, not line of sight.
	//
	// SkipUnreachableFallback: the block being mined is by definition a
	// solid cell the bot can never stand inside, so if no walkable,
	// in-sight candidate exists nearby at all (still fully buried - no
	// tunnel dug to it yet), ApproachBlock's own fallback of walking
	// straight at the block's own coordinates is an unsatisfiable
	// pathfinder goal, not a real attempt - see ApproachOptions.
	// SkipUnreachableFallback's own doc comment for the live incident this
	// fixes (mine-remembered dispatches against a buried, undug memory).
	if err := models.ApproachBlock(ctx, a, models.V3{X: float64(blockX), Y: float64(blockY), Z: float64(blockZ)}, models.ApproachOptions{SkipUnreachableFallback: true}); err != nil {
		return fmt.Errorf("approach block to mine: %w", err)
	}

	// Get agent eye position
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return errors.New("position not initialized")
	}
	botX, botY, botZ := pos.X, pos.Y, pos.Z
	eyeY := botY + a.getEyeHeight()

	a.logf("[MineBlockAt] At (%.2f,%.2f,%.2f), attempting to mine block at (%d,%d,%d)", botX, botY, botZ, blockX, blockY, blockZ)

	// Look at the block center
	blockCenterX := float64(blockX) + 0.5
	blockCenterY := float64(blockY) + 0.5
	blockCenterZ := float64(blockZ) + 0.5
	if err := a.LookAt(ctx, blockCenterX, blockCenterY, blockCenterZ); err != nil {
		return fmt.Errorf("look at block: %w", err)
	}
	// Small delay so the server processes the rotation
	if err := sleepWithContext(ctx, 100*time.Millisecond); err != nil {
		return err
	}

	// Determine the best face based on eye position relative to block
	face := bestBlockFace(botX, eyeY, botZ, blockX, blockY, blockZ)

	// Get block state to compute break time
	world := a.GetWorld()
	if world == nil {
		return errors.New("world not available")
	}
	stateID, loaded := world.GetBlockAt(blockCenterX, blockCenterY, blockCenterZ)
	if !loaded {
		return errors.New("chunk not loaded at target block")
	}
	if stateID == 0 {
		return nil // already air
	}

	// Get mining info from shape manager
	var blockInfo mining.BlockMiningInfo
	if a.shapeMgr != nil {
		hardness, material, diggable := a.shapeMgr.GetMiningInfo(stateID)
		blockInfo = mining.NewBlockMiningInfo(hardness, material, diggable)
	} else {
		// Fallback: assume generic breakable block
		blockInfo = mining.NewBlockMiningInfo(1.0, nil, true)
	}

	// Select the best tool from inventory for this block's material.
	// Falls back to bare hand if no matching tool is available.
	toolInfo := a.selectBestToolForBlock(ctx, blockInfo.Material)

	// Calculate break time (on ground, not underwater, no effects for now)
	// TODO: factor in underwater, on ground, potion effects, beacon effects, enchantments, etc.
	// CalcBreakTime converts ticks to seconds at vanilla's 20 TPS; rescale
	// to the server's actual rate so a /tick-accelerated server isn't
	// waited on as if it still ran at 20 TPS.
	breakTime := mining.CalcBreakTime(blockInfo, toolInfo, 0, 0, false, true) * a.breakTimeScale()

	conn, err := a.getPacketWriter()
	if err != nil {
		return fmt.Errorf("get packet writer: %w", err)
	}

	blockName := "unknown"
	if a.shapeMgr != nil {
		blockName = a.shapeMgr.BlockName(stateID)
	}
	a.logf("[MineBlockAt] Mining %s at (%d,%d,%d) face=%d breakTime=%.2fs",
		blockName, blockX, blockY, blockZ, face, breakTime)

	// Send start digging
	sequence := a.getNextSequence()
	if err := actions.SendPlayerAction(conn, int32(common.PlayerActionStartDigging), blockX, blockY, blockZ, int32(face), sequence); err != nil {
		return fmt.Errorf("send start digging: %w", err)
	}

	// Swing arm for visual feedback
	_ = actions.SendSwing(conn, models.MainHand)

	// Instant break: hardness 0 or break time <= 1 tick. The server's own
	// break-speed validation is authoritative and independent of our
	// client-side estimate - it only completes the dig on an explicit
	// PlayerActionFinishDigging, the same as the timed path below. Omitting
	// it here (found live, 2026-11-02, via raw packet capture: a
	// ServerboundBlockDig status=0 with no matching status=2, followed by
	// the server re-asserting the pre-break state) left the server's own
	// dig session permanently incomplete - the block was never actually
	// destroyed server-side, no matter how many times the client thought it
	// had broken it. There is nothing to wait for first here (that is the
	// whole point of "instant"), so this sends Finish right after Start.
	if breakTime <= 0.05 {
		a.logf("[MineBlockAt] Instant break for %s", blockName)
		sequence = a.getNextSequence()
		if err := actions.SendPlayerAction(conn, int32(common.PlayerActionFinishDigging), blockX, blockY, blockZ, int32(face), sequence); err != nil {
			return fmt.Errorf("send finish digging: %w", err)
		}
		if err := a.awaitBlockChanged(ctx, world, blockCenterX, blockCenterY, blockCenterZ, stateID); err != nil {
			return err
		}
		a.recordBrokenBlock(blockX, blockY, blockZ, blockName)
		a.scanRevealedNeighbors(ctx, blockX, blockY, blockZ)
		return nil
	}

	// Wait for the block to break, sending arm swings periodically
	breakDuration := time.Duration(float64(time.Second) * breakTime)
	swingInterval := 250 * time.Millisecond
	elapsed := time.Duration(0)
	for elapsed < breakDuration {
		sleepTime := swingInterval
		if elapsed+sleepTime > breakDuration {
			sleepTime = breakDuration - elapsed
		}
		if err := sleepWithContext(ctx, sleepTime); err != nil {
			// Cancelled — abort digging
			_ = actions.SendPlayerAction(conn, int32(common.PlayerActionAbortDigging), blockX, blockY, blockZ, int32(face), a.getNextSequence())
			return err
		}
		elapsed += sleepTime
		_ = actions.SendSwing(conn, models.MainHand)
	}

	// Send finish digging
	sequence = a.getNextSequence()
	if err := actions.SendPlayerAction(conn, int32(common.PlayerActionFinishDigging), blockX, blockY, blockZ, int32(face), sequence); err != nil {
		return fmt.Errorf("send finish digging: %w", err)
	}

	if err := a.awaitBlockChanged(ctx, world, blockCenterX, blockCenterY, blockCenterZ, stateID); err != nil {
		return err
	}
	a.recordBrokenBlock(blockX, blockY, blockZ, blockName)
	a.scanRevealedNeighbors(ctx, blockX, blockY, blockZ)
	a.logf("[MineBlockAt] Finished mining %s at (%d,%d,%d)", blockName, blockX, blockY, blockZ)
	return nil
}

// revealedNeighborOffsets are the 6 face-adjacent offsets around a
// just-broken block - the only neighbors whose exposure this specific
// break can have caused (a diagonal neighbor's own exposure depends on
// its own separate faces, not this one).
var revealedNeighborOffsets = [6][3]int{
	{1, 0, 0}, {-1, 0, 0},
	{0, 1, 0}, {0, -1, 0},
	{0, 0, 1}, {0, 0, -1},
}

// scanRevealedNeighbors checks each face-adjacent neighbor of a
// just-broken block for one newly exposed by that break, LOS-confirming
// each candidate the same way FindVisibleBlock does
// (hasLineOfSightForAccess) before recording it via recordRevealedBlock -
// see revealedBlocks' own doc comment for why this exists. Best-effort:
// a lookup/LOS failure for one neighbor is skipped, not propagated -
// this is a supplementary signal, not something worth failing the whole
// mine action over.
func (a *agent) scanRevealedNeighbors(ctx context.Context, blockX, blockY, blockZ int) {
	world := a.GetWorld()
	if world == nil || a.shapeMgr == nil {
		return
	}
	for _, off := range revealedNeighborOffsets {
		nx, ny, nz := blockX+off[0], blockY+off[1], blockZ+off[2]
		stateID, loaded := world.GetBlockAt(float64(nx), float64(ny), float64(nz))
		if !loaded || stateID == 0 {
			continue
		}
		visible, _, _, _, err := a.hasLineOfSightForAccess(ctx, float64(nx), float64(ny), float64(nz))
		if err != nil || !visible {
			continue
		}
		a.recordRevealedBlock(nx, ny, nz, a.shapeMgr.BlockName(stateID))
	}
}

// vanillaTickRate is the tick rate mining.CalcBreakTime's seconds assume.
const vanillaTickRate = 20.0

// breakTimeScale is the factor converting a 20-TPS break time to wall-clock
// seconds at the server's current tick rate (see onSetTickingState): 0.25 at
// 80 TPS. 1 when the server has never reported a rate.
func (a *agent) breakTimeScale() float64 {
	rate := float64(math.Float32frombits(a.serverTickRateBits.Load()))
	if rate <= 0 {
		return 1
	}
	return vanillaTickRate / rate
}

// mineConfirmTimeout/mineConfirmPollInterval bound how long awaitBlockChanged
// waits, after MineBlockAt has sent PlayerActionFinishDigging (or, for an
// instant break, PlayerActionStartDigging), for this bot's own client-tracked
// block state to actually reflect the break — the same client-sync race
// SeedNearbyBlock's doc comment describes (agent/rl_seed.go), here for the
// resulting BlockChange packet instead of a placement one. Without this,
// MineBlockAt returned "success" the instant it sent the finishing packet,
// before the server's confirmation had round-tripped back to this bot's own
// world state — found live via testing/rl_train_test.go's mine-equilibrium
// investigation (docs/bugs/mine-task-fifty-percent-equilibrium.md entry 21):
// a caller reading world state immediately after MineBlockAt returned would
// see the pre-break block roughly half the time, with the resulting
// confirmation misattributed to whichever *later* action happened to notice
// it had finally arrived.
//
// 2026-10-02: raised 2s -> 10s, same reasoning and same value as
// craftConfirmTimeout's bump (agent/craft.go) — matching SeedNearbyBlock's
// 10s wait for the same class of client-sync race.
const (
	mineConfirmTimeout      = 10 * time.Second
	mineConfirmPollInterval = 50 * time.Millisecond
)

// awaitBlockChanged waits (bounded by mineConfirmTimeout) for world.GetBlockAt
// at the given block-center coordinates to report a state ID other than
// originalStateID — not narrowly "became air," since a break could also
// leave a different block behind (e.g. a falling block landing there),
// mirroring rlenv.Environment.Step's own "mined" judgment
// (rlenv/environment.go). Returns an error if the change never registers
// within the timeout, rather than silently returning success on the
// finishing packet alone and leaving the caller to discover the gap itself —
// same shape as SeedNearbyBlock's own confirmation wait.
func (a *agent) awaitBlockChanged(ctx context.Context, world models.World, blockCenterX, blockCenterY, blockCenterZ float64, originalStateID uint32) error {
	deadline := time.Now().Add(mineConfirmTimeout)
	for {
		stateID, loaded := world.GetBlockAt(blockCenterX, blockCenterY, blockCenterZ)
		if loaded && stateID != originalStateID {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("mine block at (%.1f,%.1f,%.1f): break never confirmed within %s", blockCenterX, blockCenterY, blockCenterZ, mineConfirmTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(mineConfirmPollInterval):
		}
	}
}

// bestBlockFace determines which face of a block the agent is looking at,
// based on the agent's eye position relative to the block center.
func bestBlockFace(eyeX, eyeY, eyeZ float64, blockX, blockY, blockZ int) models.BlockFace {
	centerX := float64(blockX) + 0.5
	centerY := float64(blockY) + 0.5
	centerZ := float64(blockZ) + 0.5

	dx := eyeX - centerX
	dy := eyeY - centerY
	dz := eyeZ - centerZ

	absX := math.Abs(dx)
	absY := math.Abs(dy)
	absZ := math.Abs(dz)

	if absX >= absY && absX >= absZ {
		if dx > 0 {
			return models.FaceEast
		}
		return models.FaceWest
	}
	if absY >= absX && absY >= absZ {
		if dy > 0 {
			return models.FaceUp
		}
		return models.FaceDown
	}
	if dz > 0 {
		return models.FaceSouth
	}
	return models.FaceNorth
}

// selectBestToolForBlock searches the agent's inventory for the best tool
// matching the block's material tags, equips it, and returns its ToolInfo.
// Searches hotbar first, then main inventory (swapping to hotbar if needed).
// Returns HandTool() if no matching tool is found or inventory is unavailable.
func (a *agent) selectBestToolForBlock(ctx context.Context, material []string) mining.ToolInfo {
	if len(material) == 0 {
		return mining.HandTool()
	}

	slots, itemMgr := a.getSlotInfoDeps()
	if slots == nil || itemMgr == nil {
		return mining.HandTool()
	}

	inventory := a.GetInventory()
	if inventory == nil {
		return mining.HandTool()
	}

	// Track the best matching tool found across all slots.
	bestTool := mining.HandTool()
	bestSpeed := 0.0
	bestSlotIndex := int16(-1) // inventory-window slot index (36-44 for hotbar, 9-35 for main)
	inHotbar := false          // whether bestSlotIndex is in the hotbar range

	allSlots := inventory.GetSlots()

	// Scan all inventory slots (hotbar 36-44 and main 9-35) for matching tools.
	for idx, slot := range allSlots {
		if slot.Count <= 0 {
			continue
		}
		itemName := itemMgr.GetItemNameByID(int32(slot.ID))
		if itemName == "" {
			continue
		}

		toolCandidate := mining.NewToolInfoFromItemName(itemName)
		if toolCandidate.Category == mining.ToolCategoryHand {
			continue
		}
		if !mining.MatchesMaterial(toolCandidate, material) {
			continue
		}

		speed := mining.ToolSpeed(toolCandidate.Tier)
		if speed > bestSpeed {
			bestTool = toolCandidate
			bestSpeed = speed
			bestSlotIndex = int16(idx)
			inHotbar = idx >= int(mcscreen.HotbarSlotStart) && idx < int(mcscreen.HotbarSlotEnd)
		}
	}

	if bestSlotIndex < 0 {
		return mining.HandTool()
	}

	// Determine hotbar slot to select.
	var hotbarSlot int16
	if inHotbar {
		hotbarSlot = bestSlotIndex - mcscreen.HotbarSlotStart
	} else {
		// Tool is in main inventory — swap it into a hotbar slot.
		// Use the currently held slot to avoid disrupting other hotbar items.
		a.heldSlotMu.RLock()
		hotbarSlot = a.heldSlot
		a.heldSlotMu.RUnlock()
		if hotbarSlot < minHotbarSlot || hotbarSlot > maxHotbarSlot {
			hotbarSlot = 0
		}

		a.logf("[MineBlockAt] Swapping inventory slot %d to hotbar slot %d", bestSlotIndex, hotbarSlot)
		if err := a.SwapInventoryWithHotbar(ctx, int(bestSlotIndex), int(hotbarSlot)); err != nil {
			a.logf("[MineBlockAt] Failed to swap tool to hotbar: %v", err)
			return mining.HandTool()
		}
	}

	// Select the hotbar slot.
	a.logf("[MineBlockAt] Selecting hotbar slot %d (tool=%s tier=%s speed=%.1f)",
		hotbarSlot, bestTool.Category, bestTool.Tier, bestSpeed)
	if err := a.SelectHotbarSlot(ctx, hotbarSlot); err != nil {
		a.logf("[MineBlockAt] Failed to select hotbar slot: %v", err)
		return mining.HandTool()
	}

	return bestTool
}

func (a *agent) itemUsageOrCreate() (*items.ItemUsage, error) {
	if a.itemUsage != nil {
		return a.itemUsage, nil
	}
	if a.client == nil || a.packetMgr == nil {
		return nil, errors.New("item usage not available")
	}
	a.itemUsage = items.NewItemUsage(a.client.Conn(), a.packetMgr, a.logger)
	// Set version-specific handlers if available
	if a.versionHandler != nil {
		a.itemUsage.SetContainerHandler(a.versionHandler.Play().Containers())
		a.itemUsage.SetActionHandler(a.versionHandler.Play().Actions())
		a.itemUsage.SetEntityHandler(a.versionHandler.Play().Entities())
	}
	return a.itemUsage, nil
}

func isAirBlockName(name string) bool {
	switch strings.ToLower(name) {
	case "minecraft:air", "minecraft:cave_air", "minecraft:void_air":
		return true
	default:
		return false
	}
}

func isSeeThroughBlockName(name string) bool {
	n := strings.ToLower(name)
	if strings.Contains(n, "glass") {
		return true
	}

	if strings.Contains(n, "leaves") || strings.Contains(n, "leaf") {
		return true
	}

	if n == "minecraft:iron_bars" {
		return true
	}

	if strings.Contains(n, "torch") {
		return true
	}

	if strings.Contains(n, "flower") {
		return true
	}

	if strings.Contains(n, "sapling") {
		return true
	}

	if strings.Contains(n, "fence") {
		return true
	}
	return false
}

func isOpenPassThroughBlock(name string, props map[string]string) bool {
	if props == nil {
		return false
	}
	if props["open"] != "true" {
		return false
	}
	n := strings.ToLower(name)
	if strings.Contains(n, "door") {
		return true
	}
	if strings.Contains(n, "trapdoor") {
		return true
	}
	if strings.Contains(n, "gate") {
		return true
	}
	return false
}

func (a *agent) hasLineOfSightForAccess(ctx context.Context, targetX, targetY, targetZ float64) (bool, float64, float64, float64, error) {
	pos, _, _, ok := a.GetPosition()
	if !ok {
		return false, 0, 0, 0, errors.New("position not initialized")
	}
	ox := pos.X
	oy := pos.Y + a.getEyeHeight()
	oz := pos.Z
	return a.hasLineOfSightForAccessFrom(ctx, ox, oy, oz, targetX, targetY, targetZ)
}

// CanInteractFromPosition reports whether a bot standing (feet position) at
// (fromX, fromY, fromZ) would have line-of-sight to interact with the block
// at (targetX, targetY, targetZ) - the same check blockInteractionSetup
// performs live from the agent's actual position, but evaluable for a
// hypothetical position before actually walking there. Used by
// models.FindInteractPosition to rank candidate walk-to positions near a
// block instead of pathfinding straight to the block's own (solid, and
// therefore unreachable) coordinates - see docs/bugs/hpa-star-slowness.
func (a *agent) CanInteractFromPosition(ctx context.Context, fromX, fromY, fromZ, targetX, targetY, targetZ float64) (bool, error) {
	ox := fromX
	oy := fromY + a.getEyeHeight()
	oz := fromZ
	visible, _, _, _, err := a.hasLineOfSightForAccessFrom(ctx, ox, oy, oz, targetX, targetY, targetZ)
	return visible, err
}

// hasLineOfSightForAccessFrom is hasLineOfSightForAccess's origin-agnostic
// core - separated out so CanInteractFromPosition can evaluate LOS from an
// arbitrary hypothetical eye position, not only the agent's current one.
func (a *agent) hasLineOfSightForAccessFrom(ctx context.Context, ox, oy, oz, targetX, targetY, targetZ float64) (bool, float64, float64, float64, error) {
	ok, pt, _, err := a.lineOfSightFaceFrom(ctx, ox, oy, oz, targetX, targetY, targetZ)
	return ok, pt.X, pt.Y, pt.Z, err
}

// lineOfSightFaceFrom is hasLineOfSightForAccessFrom that also returns the
// face the visible point lies on. Only points on faces turned toward the
// eye are considered (see facePoint.facesEye). For an air target the face
// is FaceUp and meaningless.
func (a *agent) lineOfSightFaceFrom(ctx context.Context, ox, oy, oz, targetX, targetY, targetZ float64) (bool, models.V3, models.BlockFace, error) {
	world := a.GetWorld()
	if world == nil {
		return false, models.V3{}, 0, errors.New("world not available")
	}
	if a.blockMgr == nil {
		return false, models.V3{}, 0, errors.New("block manager not available")
	}
	// Convert target position to block coordinates using floor division to handle
	// both integer and float inputs correctly. This ensures that:
	// - Integer block coordinates (5, 3, 7) work correctly
	// - Float center coordinates (5.5, 3.5, 7.5) map to the correct block
	blockX := int(math.Floor(targetX))
	blockY := int(math.Floor(targetY))
	blockZ := int(math.Floor(targetZ))
	stateID, loaded := world.GetBlockAt(float64(blockX)+0.5, float64(blockY)+0.5, float64(blockZ)+0.5)
	if !loaded {
		return false, models.V3{}, 0, fmt.Errorf("chunk not loaded at target position")
	}

	// If target is air (stateID == 0), check LOS directly to the target point
	// This allows firing projectiles at empty space as long as there's line of sight
	if stateID == 0 {
		visible, err := a.hasLineOfSightForAccessToPoint(ctx, targetX, targetY, targetZ, ox, oy, oz, targetX, targetY, targetZ)
		if err != nil {
			return false, models.V3{}, 0, err
		}
		if visible {
			return true, models.V3{X: targetX, Y: targetY, Z: targetZ}, models.FaceUp, nil
		}
		a.logLineOfSightFailure(ctx, ox, oy, oz, blockX, blockY, blockZ)
		return false, models.V3{}, 0, nil
	}

	points := a.blockSurfaceSamplePoints(stateID, blockX, blockY, blockZ)
	if len(points) == 0 {
		a.logLineOfSightFailure(ctx, ox, oy, oz, blockX, blockY, blockZ)
		return false, models.V3{}, 0, nil
	}
	for _, fp := range points {
		if !fp.facesEye(ox, oy, oz) {
			continue
		}
		pt := fp.P
		visible, err := a.hasLineOfSightForAccessToPoint(ctx, targetX, targetY, targetZ, ox, oy, oz, pt.X, pt.Y, pt.Z)
		if err != nil {
			return false, models.V3{}, 0, err
		}
		if visible {
			return true, pt, fp.Face, nil
		}
	}
	a.logLineOfSightFailure(ctx, ox, oy, oz, blockX, blockY, blockZ)
	return false, models.V3{}, 0, nil
}

// logLineOfSightFailure logs a full diagnostic dump of the blocked ray —
// every block collectLineOfSightBlocks walks past, plus the raw line
// points — gated behind slog.LevelDebug (disabled by default; nothing in
// this codebase currently raises a Logger's level above the default
// Info, so this is a no-op today, cheaply). Found necessary, not merely
// tidy: this used to log unconditionally at Info level, and
// FindVisibleBlock calls this once per candidate block that fails line of
// sight — for a target block name common in the surrounding terrain
// (e.g. a mine task whose MineTargetBlock is something as common as
// "minecraft:stone"), re-resolved every Step (see rlenv.Environment.
// refreshMineTarget), that compounded into gigabytes of log output and
// dominated a live RL training run's wall-clock time (2026-09-09). The
// Enabled check below skips collectLineOfSightBlocks's own real
// (non-trivial: a full 3D DDA raycast, one BlockNameAt call per step)
// cost too, not just the log output — slog's own per-call level check
// only guards formatting/writing, not arguments a caller computes before
// the call.
func (a *agent) logLineOfSightFailure(ctx context.Context, ox, oy, oz float64, targetX, targetY, targetZ int) {
	if !a.log().Enabled(ctx, slog.LevelDebug) {
		return
	}
	const extraBlocks = 2
	blocks := a.collectLineOfSightBlocks(ctx, ox, oy, oz, targetX, targetY, targetZ, extraBlocks)
	a.log().Debug(fmt.Sprintf("[LOS] failed from (%.2f, %.2f, %.2f) to block (%d, %d, %d); listing %d blocks (+%d past target)", ox, oy, oz, targetX, targetY, targetZ, len(blocks), extraBlocks))
	for _, block := range blocks {
		a.log().Debug(fmt.Sprintf("[LOS]   (%d, %d, %d) %s", block.x, block.y, block.z, block.name))
	}
	line := utils.Line(models.V3{X: ox, Y: oy, Z: oz}, models.V3{X: float64(targetX) + 0.5, Y: float64(targetY) + 0.5, Z: float64(targetZ) + 0.5})
	a.log().Debug(fmt.Sprintf("[LOS] line points: %v", line))
}

type losBlock struct {
	x    int
	y    int
	z    int
	name string
}

func (a *agent) collectLineOfSightBlocks(ctx context.Context, ox, oy, oz float64, targetX, targetY, targetZ int, extraBlocks int) []losBlock {
	tx := float64(targetX) + 0.5
	ty := float64(targetY) + 0.5
	tz := float64(targetZ) + 0.5
	dx := tx - ox
	dy := ty - oy
	dz := tz - oz
	dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
	if dist == 0 {
		return []losBlock{{x: targetX, y: targetY, z: targetZ, name: a.BlockNameAt(targetX, targetY, targetZ)}}
	}
	dirX := dx / dist
	dirY := dy / dist
	dirZ := dz / dist

	walker := newVoxelRayWalker(ox, oy, oz, dirX, dirY, dirZ)

	blocks := make([]losBlock, 0, int(dist)+extraBlocks+4)
	reachedTarget := false
	remainingExtra := 0
	maxSteps := int(dist*3) + extraBlocks + 16

	for range maxSteps {
		if ctx.Err() != nil {
			break
		}
		ix, iy, iz := walker.cell()
		blocks = append(blocks, losBlock{x: ix, y: iy, z: iz, name: a.BlockNameAt(ix, iy, iz)})
		if ix == targetX && iy == targetY && iz == targetZ && !reachedTarget {
			reachedTarget = true
			remainingExtra = extraBlocks
			if remainingExtra == 0 {
				break
			}
		} else if reachedTarget {
			remainingExtra--
			if remainingExtra <= 0 {
				break
			}
		}

		if walker.nextT() > dist && !reachedTarget {
			break
		}
		walker.advance()
	}

	return blocks
}

func (a *agent) BlockNameAt(ix, iy, iz int) string {
	world := a.GetWorld()
	if world == nil || a.blockMgr == nil {
		return "unknown"
	}
	stateID, loaded := world.GetBlockAt(float64(ix)+0.5, float64(iy)+0.5, float64(iz)+0.5)
	if !loaded {
		return fmt.Sprintf("<chunk not loaded>(%d,%d,%d)", ix, iy, iz)
	}
	if stateID == 0 {
		return "minecraft:air"
	}
	if blockID, ok := a.blockMgr.BlockIDByStateID(stateID); ok {
		if block, ok := a.blockMgr.GetByID(blockID); ok {
			return block.Name
		}
	}
	return fmt.Sprintf("unknown(%d %d %d stateID=%d)", ix, iy, iz, stateID)
}

func (a *agent) hasLineOfSightForAccessToPoint(ctx context.Context, targetX, targetY, targetZ float64, ox, oy, oz, tx, ty, tz float64) (bool, error) {
	dx := tx - ox
	dy := ty - oy
	dz := tz - oz
	dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
	if dist == 0 {
		return true, nil
	}
	// Targets within 1 block are always considered visible
	// This avoids precision issues with raycasting at sub-block distances
	if dist < 1.0 {
		return true, nil
	}
	dirX := dx / dist
	dirY := dy / dist
	dirZ := dz / dist

	// Check if agent and target are in the same block
	agentBlockX := int(math.Floor(ox))
	agentBlockY := int(math.Floor(oy))
	agentBlockZ := int(math.Floor(oz))
	targetBlockX := int(math.Floor(targetX))
	targetBlockY := int(math.Floor(targetY))
	targetBlockZ := int(math.Floor(targetZ))
	if agentBlockX == targetBlockX && agentBlockY == targetBlockY && agentBlockZ == targetBlockZ {
		return true, nil // Same block, always visible
	}

	walker := newVoxelRayWalker(ox, oy, oz, dirX, dirY, dirZ)

	maxSteps := int(dist*3) + 8
	for stepCount := range maxSteps {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		cx, cy, cz := walker.cell()
		if float64(cx) == targetX && float64(cy) == targetY && float64(cz) == targetZ {
			return true, nil
		}
		if stepCount > 0 {
			blocked, err := a.blockOccludesRayAccess(ctx, float64(cx), float64(cy), float64(cz), ox, oy, oz, dirX, dirY, dirZ, dist)
			if err != nil {
				return false, err
			}
			if blocked {
				return false, nil
			}
		}

		if walker.nextT() > dist {
			break
		}
		walker.advance()
	}

	return true, nil
}

func (a *agent) blockSurfaceSamplePoints(stateID uint32, blockX, blockY, blockZ int) []facePoint {
	boxes := []models.AABB{}
	if a.shapeMgr != nil {
		boxes = a.shapeMgr.GetCollisionBoxes(stateID, blockX, blockY, blockZ)
	}
	if len(boxes) == 0 {
		boxes = []models.AABB{
			models.NewAABB(
				float64(blockX),
				float64(blockY),
				float64(blockZ),
				float64(blockX+1),
				float64(blockY+1),
				float64(blockZ+1),
			),
		}
	}
	const samplesPerAxis = 3
	points := make([]facePoint, 0, len(boxes)*samplesPerAxis*samplesPerAxis*6)
	for _, box := range boxes {
		points = append(points, surfacePointsForBox(box, samplesPerAxis)...)
	}
	return points
}

// facePoint is a sample point on one face of a block's shape.
type facePoint struct {
	P    models.V3
	Face models.BlockFace
}

// facesEye reports whether fp's face is turned toward an eye at (ox, oy,
// oz) - the only faces a real client's look ray can hit first. A point on
// a face turned away (the far side of the block) is not reachable by a
// ray that doesn't pass through the block itself; the voxel LOS walk stops
// at the target block, so without this check it accepted far-side points
// (found live 2026-12-25: crafting tables opened via their far face
// intermittently got no reply from the server).
func (fp facePoint) facesEye(ox, oy, oz float64) bool {
	switch fp.Face {
	case models.FaceWest:
		return ox < fp.P.X
	case models.FaceEast:
		return ox > fp.P.X
	case models.FaceDown:
		return oy < fp.P.Y
	case models.FaceUp:
		return oy > fp.P.Y
	case models.FaceNorth:
		return oz < fp.P.Z
	case models.FaceSouth:
		return oz > fp.P.Z
	}
	return false
}

func surfacePointsForBox(box models.AABB, samples int) []facePoint {
	xVals := sampleAxis(box.X.Min, box.X.Max, samples)
	yVals := sampleAxis(box.Y.Min, box.Y.Max, samples)
	zVals := sampleAxis(box.Z.Min, box.Z.Max, samples)

	points := make([]facePoint, 0, samples*samples*6)
	for _, y := range yVals {
		for _, z := range zVals {
			points = append(points, facePoint{models.V3{X: box.X.Min, Y: y, Z: z}, models.FaceWest})
			points = append(points, facePoint{models.V3{X: box.X.Max, Y: y, Z: z}, models.FaceEast})
		}
	}
	for _, x := range xVals {
		for _, z := range zVals {
			points = append(points, facePoint{models.V3{X: x, Y: box.Y.Min, Z: z}, models.FaceDown})
			points = append(points, facePoint{models.V3{X: x, Y: box.Y.Max, Z: z}, models.FaceUp})
		}
	}
	for _, x := range xVals {
		for _, y := range yVals {
			points = append(points, facePoint{models.V3{X: x, Y: y, Z: box.Z.Min}, models.FaceNorth})
			points = append(points, facePoint{models.V3{X: x, Y: y, Z: box.Z.Max}, models.FaceSouth})
		}
	}
	return points
}

func sampleAxis(min, max float64, samples int) []float64 {
	if samples <= 1 || max-min <= 1e-9 {
		return []float64{(min + max) / 2}
	}
	span := max - min
	eps := math.Min(0.001, span/4)
	step := span / float64(samples-1)
	values := make([]float64, samples)
	for i := 0; i < samples; i++ {
		v := min + step*float64(i)
		if v < min+eps {
			v = min + eps
		}
		if v > max-eps {
			v = max - eps
		}
		values[i] = v
	}
	return values
}

// blockNameForStateID resolves stateID's block name, preferring
// a.shapeMgr.BlockName - which memoizes the a.blockMgr.BlockIDByStateID +
// GetByID lookup behind it, in blockShapeManager's own blockInfoCache -
// over calling blockMgr directly every time. Calling blockMgr directly on
// every ray-occlusion check (once per FindVisibleBlock/refreshMineTarget
// check, every environment step, across every parallel bot) made those
// two interface calls responsible for ~374GB of a ~377GB total in a live
// alloc pprof capture (2026-10-07): a concrete-type method call through
// an interface boundary can't be inlined, and the compiler has to assume
// the callee might retain a reference to the returned models.Block value,
// so it escapes to the heap on every single call rather than staying on
// the stack. Routing through the existing per-stateID cache instead means
// only the first ray check against each distinct block type in the world
// (there are only a handful in a typical flat world) ever pays that cost.
// Falls back to the uncached direct lookup only when no shapeMgr is
// configured, matching blockOccludesRayAccess/blockOccludesRay's own
// pre-existing behavior for that case.
func (a *agent) blockNameForStateID(stateID uint32) string {
	if a.shapeMgr != nil {
		return a.shapeMgr.BlockName(stateID)
	}
	blockID, ok := a.blockMgr.BlockIDByStateID(stateID)
	if !ok {
		return ""
	}
	block, ok := a.blockMgr.GetByID(blockID)
	if !ok {
		return ""
	}
	return block.Name
}

func (a *agent) blockOccludesRayAccess(_ context.Context, ix, iy, iz float64, ox, oy, oz, dx, dy, dz, maxDist float64) (bool, error) {
	world := a.GetWorld()
	stateID, loaded := world.GetBlockAt(float64(ix)+0.5, float64(iy)+0.5, float64(iz)+0.5)
	if !loaded {
		return false, fmt.Errorf("chunk not loaded at position (%d, %d, %d)", int(ix), int(iy), int(iz))
	}
	if stateID == 0 {
		return false, nil
	}
	if blockName := a.blockNameForStateID(stateID); blockName != "" {
		if isAirBlockName(blockName) {
			return false, nil
		}

		// props is only ever read by isOpenPassThroughBlock just below,
		// which only runs when a.shapeMgr == nil.
		if a.shapeMgr == nil {
			props := map[string]string{}
			if a.stateProps != nil {
				props = a.stateProps.GetProperties(stateID)
			}
			if isOpenPassThroughBlock(blockName, props) {
				return false, nil
			}
			return true, nil
		}
	}
	boxes := a.shapeMgr.GetCollisionBoxes(stateID, int(ix), int(iy), int(iz))
	if len(boxes) == 0 {
		return false, nil
	}
	for _, box := range boxes {
		if rayIntersectsAABB(ox, oy, oz, dx, dy, dz, maxDist, box) {
			return true, nil
		}
	}
	return false, nil
}

func (a *agent) blockOccludesRay(_ context.Context, ix, iy, iz int, ox, oy, oz, dx, dy, dz, maxDist float64) (bool, error) {
	world := a.GetWorld()
	stateID, loaded := world.GetBlockAt(float64(ix)+0.5, float64(iy)+0.5, float64(iz)+0.5)
	if !loaded {
		return false, fmt.Errorf("chunk not loaded at position (%d, %d, %d)", ix, iy, iz)
	}
	if stateID == 0 {
		return false, nil
	}
	if blockName := a.blockNameForStateID(stateID); blockName != "" {
		if isAirBlockName(blockName) {
			return false, nil
		}
		if isSeeThroughBlockName(blockName) {
			return false, nil
		}

		// See blockOccludesRayAccess's own comment on this same pattern
		// just above - props is unused whenever a.shapeMgr is set, which
		// is the normal case.
		if a.shapeMgr == nil {
			props := map[string]string{}
			if a.stateProps != nil {
				props = a.stateProps.GetProperties(stateID)
			}
			if isOpenPassThroughBlock(blockName, props) {
				return false, nil
			}
			return true, nil
		}
	}

	boxes := a.shapeMgr.GetCollisionBoxes(stateID, ix, iy, iz)
	if len(boxes) == 0 {
		return false, nil
	}
	for _, box := range boxes {
		if rayIntersectsAABB(ox, oy, oz, dx, dy, dz, maxDist, box) {
			return true, nil
		}
	}
	return false, nil
}

func rayIntersectsAABB(ox, oy, oz, dx, dy, dz, maxDist float64, box models.AABB) bool {
	tmin := 0.0
	tmax := maxDist

	if !raySlab(ox, dx, box.X.Min, box.X.Max, &tmin, &tmax) {
		return false
	}
	if !raySlab(oy, dy, box.Y.Min, box.Y.Max, &tmin, &tmax) {
		return false
	}
	if !raySlab(oz, dz, box.Z.Min, box.Z.Max, &tmin, &tmax) {
		return false
	}
	// Check if the intersection is ahead of the ray
	// If tmin <= 0, the ray starts inside or at the block boundary, so it's not blocking
	// If tmin > 0, the block is ahead of the ray starting point and blocks the line of sight
	const epsilon = 0.001
	return tmax >= tmin && tmin > epsilon
}

func raySlab(origin, dir, min, max float64, tmin, tmax *float64) bool {
	if math.Abs(dir) < 1e-9 {
		return origin >= min && origin <= max
	}
	inv := 1.0 / dir
	t1 := (min - origin) * inv
	t2 := (max - origin) * inv
	if t1 > t2 {
		t1, t2 = t2, t1
	}
	if t1 > *tmin {
		*tmin = t1
	}
	if t2 < *tmax {
		*tmax = t2
	}
	return *tmax >= *tmin
}

func clampFloat64(v, min, max float64) float64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
