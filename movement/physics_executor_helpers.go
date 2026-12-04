package movement

import (
	"context"
	"fmt"
	"github.com/reallyoldfogie/mc-agent/utils"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	"github.com/reallyoldfogie/mc-agent/physics"
)

// applyMovementState applies sprint/sneak state changes based on inputs.
func (pe *PhysicsMovementExecutor) applyMovementState(inputs physics.Inputs) {
	// Apply sprint state. canSprint gates both starting a new sprint and
	// continuing one already in progress (Phase 4: Blindness, §4.9) —
	// mirrors Java's canStartSprinting()/shouldStopSprinting(), both of
	// which key off the same canSprint() check.
	canSprint := true
	if pe.entityPositionGetter != nil {
		_, hasBlindness := pe.entityPositionGetter.GetOwnActiveEffect("minecraft:blindness")
		canSprint = physics.CanSprint(hasBlindness)
	}

	if inputs.Sprint && canSprint && !pe.IsSprinting() {
		if err := pe.StartSprinting(); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to start sprinting: %v", err))
		}
	} else if (!inputs.Sprint || !canSprint) && pe.IsSprinting() {
		if err := pe.StopSprinting(); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to stop sprinting: %v", err))
		}
	}

	// Apply sneak state
	if inputs.Sneak && !pe.IsSneaking() {
		if err := pe.StartSneaking(); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to start sneaking: %v", err))
		}
	} else if !inputs.Sneak && pe.IsSneaking() {
		if err := pe.StopSneaking(); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to stop sneaking: %v", err))
		}
	}
}

// syncActiveEffects reads the agent's own currently-active status effects
// (Phase 4a: Slow Falling, Levitation) via entityPositionGetter and pushes
// them into physicsState before Tick() runs, mirroring how other
// externally-sourced per-tick state (e.g. mounted-entity position) is synced
// in rather than pulled by physics.State itself, which has no agent/registry
// access.
func (pe *PhysicsMovementExecutor) syncActiveEffects() {
	if pe.entityPositionGetter == nil {
		return
	}

	var effects models.ActiveEffects
	if _, found := pe.entityPositionGetter.GetOwnActiveEffect("minecraft:slow_falling"); found {
		effects.HasSlowFalling = true
	}
	if amplifier, found := pe.entityPositionGetter.GetOwnActiveEffect("minecraft:levitation"); found {
		effects.HasLevitation = true
		effects.LevitationAmplifier = amplifier
	}
	if amplifier, found := pe.entityPositionGetter.GetOwnActiveEffect("minecraft:speed"); found {
		effects.HasSpeed = true
		effects.SpeedAmplifier = amplifier
	}
	if amplifier, found := pe.entityPositionGetter.GetOwnActiveEffect("minecraft:slowness"); found {
		effects.HasSlowness = true
		effects.SlownessAmplifier = amplifier
	}
	if amplifier, found := pe.entityPositionGetter.GetOwnActiveEffect("minecraft:jump_boost"); found {
		effects.HasJumpBoost = true
		effects.JumpBoostAmplifier = amplifier
	}
	if _, found := pe.entityPositionGetter.GetOwnActiveEffect("minecraft:dolphins_grace"); found {
		effects.HasDolphinsGrace = true
	}
	if _, found := pe.entityPositionGetter.GetOwnActiveEffect("minecraft:weaving"); found {
		effects.HasWeaving = true
	}

	pe.physicsState.SetActiveEffects(effects)
}

// syncEquipment reads the agent's own currently-equipped chest and feet
// items via entityPositionGetter and pushes elytra-equipped/leather-boots
// state into physicsState before Tick() runs, mirroring syncActiveEffects's
// pattern — physics.State has no inventory access of its own.
func (pe *PhysicsMovementExecutor) syncEquipment() {
	if pe.entityPositionGetter == nil {
		return
	}

	chestItemName, _ := pe.entityPositionGetter.GetOwnEquippedChestItem()
	pe.physicsState.SetElytraEquipped(chestItemName == "elytra")

	feetItemName, _ := pe.entityPositionGetter.GetOwnEquippedFeetItem()
	pe.physicsState.SetLeatherBootsEquipped(feetItemName == "leather_boots")
}

// syncFireworkBoost reads whether a firework rocket is currently attached
// to (boosting) the agent's own entity via entityPositionGetter and pushes
// that into physicsState before Tick() runs, mirroring syncEquipment's
// pattern — physics.State has no entity-tracking access of its own.
func (pe *PhysicsMovementExecutor) syncFireworkBoost() {
	if pe.entityPositionGetter == nil {
		return
	}

	pe.physicsState.SetFireworkBoosting(pe.entityPositionGetter.HasActiveFireworkBoost())
}

// syncFlying reads the agent's own tracked flying ability state via
// entityPositionGetter and pushes it into physicsState before Tick() runs,
// mirroring syncEquipment's pattern — physics.State has no ability-tracking
// access of its own.
func (pe *PhysicsMovementExecutor) syncFlying() {
	if pe.entityPositionGetter == nil {
		return
	}

	flying, flySpeed := pe.entityPositionGetter.GetOwnFlying()
	pe.physicsState.SetFlying(flying, flySpeed)
}

// syncNoClip reads the agent's own tracked game mode via
// entityPositionGetter and pushes spectator-noclip state into physicsState
// before Tick() runs, mirroring syncEquipment's pattern — physics.State
// has no game-mode access of its own.
func (pe *PhysicsMovementExecutor) syncNoClip() {
	if pe.entityPositionGetter == nil {
		return
	}

	pe.physicsState.SetNoClip(pe.entityPositionGetter.IsSpectator())
}

// recordTelemetry records telemetry data if a recorder is set.
func (pe *PhysicsMovementExecutor) recordTelemetry(inputs physics.Inputs) {
	if pe.telemetryRecorder == nil {
		return
	}

	pos, _, _, onGround := pe.physicsState.GetPosition()

	// Record jump if jumping
	if inputs.Jump && onGround {
		pe.telemetryRecorder.RecordJump()
	}

	// Check if on climbable block
	blockAtPlayer, _ := pe.world.GetBlockStatus(
		int(pos.X),
		int(pos.Y),
		int(pos.Z),
	)
	climbing := pe.shapeProvider.IsClimbable(blockAtPlayer)

	// Record tick
	pe.telemetryRecorder.RecordTick(
		pos.X, pos.Y, pos.Z,
		onGround,
		climbing,
		inputs.Sneak,
	)
}

// checkClutch checks for clutch opportunities if enabled.
func (pe *PhysicsMovementExecutor) checkClutch() {
	if pe.clutchCallback == nil {
		return
	}

	if time.Since(pe.lastClutchTime) < pe.clutchCooldown {
		return
	}

	if plan, ok := physics.PlanClutch(pe.physicsState, pe.world, pe.shapeProvider); ok {
		pe.lastClutchTime = time.Now()
		pe.clutchCallback(plan)
	}
}

// SetPositionUpdateCallback sets an optional callback invoked after every
// position update is sent to the server.
func (pe *PhysicsMovementExecutor) SetPositionUpdateCallback(callback func(x, y, z float64, yaw, pitch float64)) {
	pe.onPositionUpdate = callback
}

// sendPositionUpdate sends the current physics state position to the server.
func (pe *PhysicsMovementExecutor) sendPositionUpdate() {
	if pe.isDead.Load() {
		return
	}
	pos, yaw, pitch, onGround := pe.physicsState.GetPosition()

	if err := pe.movementPacketSender.SendPositionAndRotation(pos.X, pos.Y, pos.Z, yaw, pitch, onGround); err != nil {
		// Don't spam logs on errors
	}

	if pe.onPositionUpdate != nil {
		pe.onPositionUpdate(pos.X, pos.Y, pos.Z, yaw, pitch)
	}
}

// SetPath sets a new navigation path for the physics executor to follow.
func (pe *PhysicsMovementExecutor) SetPath(path *pathfinding.Path) error {
	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	return pe.setPathLocked(path)
}

func (pe *PhysicsMovementExecutor) setPathLocked(path *pathfinding.Path) error {
	if path == nil {
		return fmt.Errorf("path cannot be nil")
	}

	if !path.Found {
		return fmt.Errorf("path not found")
	}

	pe.pathMu.Lock()
	defer pe.pathMu.Unlock()

	pe.invalidateSegmentLocked(models.ErrNavigationStale)
	pe.pathEpoch++
	pe.currentPath = path
	pe.currentStep = 0
	pe.isRecovering = false

	pos, _, _, _ := pe.physicsState.GetPosition()
	pe.stepStartTime = time.Now()
	pe.stepStartPos = models.V3{X: pos.X, Y: pos.Y, Z: pos.Z}
	pe.pathStartPos = pe.stepStartPos
	pe.lastProgressPos = pe.stepStartPos
	pe.lastProgressTime = time.Now()

	if pe.pathDone != nil {
		// The old path is being replaced, not completed - tell its waiter
		// so a superseded dispatch can't be mistaken for a successful one.
		select {
		case pe.pathDone <- models.ErrNavigationStale:
		default:
		}
		close(pe.pathDone)
	}
	pe.pathDone = make(chan error, 1)

	pe.modeMu.Lock()
	oldMode := pe.mode
	pe.mode = PhysicsModeNavigating
	pe.modeMu.Unlock()

	agentName := "<unknown>"
	if pe.movementPacketSender != nil && pe.movementPacketSender.client != nil {
		agentName = pe.movementPacketSender.client.Name()
	}

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s] Mode changed: %s → Navigating", agentName, oldMode))
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s] Path set: %d steps, cost=%.2f", agentName, len(path.Steps), path.TotalCost))

	if len(path.Steps) <= 5 {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s] Path steps:", agentName))
		for i, step := range path.Steps {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s]   Step %d: %s to (%.0f, %.0f, %.0f)",
				agentName, i+1, step.Movement, step.Position.X, step.Position.Y, step.Position.Z))
		}
	} else {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s] First 3 steps:", agentName))
		for i := 0; i < 3 && i < len(path.Steps); i++ {
			step := path.Steps[i]
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s]   Step %d: %s to (%.0f, %.0f, %.0f)",
				agentName, i+1, step.Movement, step.Position.X, step.Position.Y, step.Position.Z))
		}
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s] ... (%d steps omitted)", agentName, len(path.Steps)-6))
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s] Last 3 steps:", agentName))
		for i := len(path.Steps) - 3; i < len(path.Steps); i++ {
			step := path.Steps[i]
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s]   Step %d: %s to (%.0f, %.0f, %.0f)",
				agentName, i+1, step.Movement, step.Position.X, step.Position.Y, step.Position.Z))
		}
	}

	return nil
}

// WaitForPathCompletion blocks until the current path is complete, context is cancelled, or timeout expires.
func (pe *PhysicsMovementExecutor) WaitForPathCompletion(ctx context.Context, timeout time.Duration) (bool, error) {
	pe.pathMu.RLock()
	pathDone := pe.pathDone
	pe.pathMu.RUnlock()

	if pathDone == nil {
		return true, nil
	}

	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	select {
	case outcome := <-pathDone:
		if outcome == nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Path completion signaled"))
			return true, nil
		}
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Path ended without completing: %v", outcome))
		return false, outcome
	case <-ctx.Done():
		if ctx.Err() == context.DeadlineExceeded {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Path completion timeout"))
			return false, nil
		}
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Path completion cancelled by context"))
		return false, ctx.Err()
	}
}

// WaitForPathCompletionLegacy is deprecated. Use WaitForPathCompletion with timeout=0 instead.
func (pe *PhysicsMovementExecutor) WaitForPathCompletionLegacy(ctx context.Context) error {
	completed, err := pe.WaitForPathCompletion(ctx, 0)
	if !completed && err == nil {
		return nil
	}
	return err
}

// ClearPath clears the current path and switches to idle mode.
func (pe *PhysicsMovementExecutor) ClearPath() {
	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	pe.clearPathLocked(context.Canceled)
}

// ClearPathIfEpoch clears the current path only if no SetPath/ClearPath has
// happened since epoch was captured - a caller giving up on a path it set
// itself (e.g. its own context was cancelled) must not clobber a newer path
// some other dispatch has since taken over, which a bare ClearPath() would
// do unconditionally. See startRepathRecovery/recoverOwnedPath for the same
// ownership-check pattern against pathEpoch.
func (pe *PhysicsMovementExecutor) ClearPathIfEpoch(epoch uint64) {
	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	pe.pathMu.Lock()
	stillOwned := pe.pathEpoch == epoch
	pe.pathMu.Unlock()
	if !stillOwned {
		return
	}
	pe.clearPathLocked(context.Canceled)
}

func (pe *PhysicsMovementExecutor) clearPathLocked(failure error) {
	pe.pathMu.Lock()
	defer pe.pathMu.Unlock()

	pe.invalidateSegmentLocked(failure)
	pe.pathEpoch++
	pe.currentPath = nil
	pe.currentStep = 0
	pe.isRecovering = false

	if pe.pathDone != nil {
		// failure is why this path is being cleared (death, an explicit
		// ClearPath() cancellation, a stuck-recovery giveup, ...) - signal
		// it rather than the bare completion signal below's "success".
		select {
		case pe.pathDone <- failure:
		default:
		}
		close(pe.pathDone)
		pe.pathDone = nil
	}

	pe.modeMu.Lock()
	pe.mode = PhysicsModeIdle
	pe.modeMu.Unlock()

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Path cleared, switched to idle mode"))
}
