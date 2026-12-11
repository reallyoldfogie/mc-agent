package movement

import (
	"math"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
)

// TestActiveLedgeRecoveryInputs_InactiveByDefault confirms a fresh
// executor reports no ledge-recovery window open - the common case,
// exercised every tick by every other existing test in this package.
func TestActiveLedgeRecoveryInputs_InactiveByDefault(t *testing.T) {
	exec := createTestPhysicsExecutor()
	if _, active := exec.activeLedgeRecoveryInputs(); active {
		t.Fatal("a fresh executor must report no active ledge-recovery window")
	}
}

// TestTriggerLedgeRecovery_ActivatesThenExpires confirms
// TriggerLedgeRecovery opens a window reporting the given retreat
// direction (Sneak:true, Yaw unset) and that the window closes on its
// own once ledgeRecoveryDuration elapses - docs/plans/
// 28-trial-chamber-readiness.md (local to mc-rsi-trainer, untracked)
// gap 2's own "Resolved design."
func TestTriggerLedgeRecovery_ActivatesThenExpires(t *testing.T) {
	exec := createTestPhysicsExecutor()
	exec.TriggerLedgeRecovery(-0.8, 0.6)

	inputs, active := exec.activeLedgeRecoveryInputs()
	if !active {
		t.Fatal("TriggerLedgeRecovery must open an active window immediately")
	}
	if inputs.ThrottleX != -0.8 || inputs.ThrottleZ != 0.6 {
		t.Fatalf("ThrottleX/Z = (%.2f, %.2f), want (-0.8, 0.6)", inputs.ThrottleX, inputs.ThrottleZ)
	}
	if !inputs.Sneak {
		t.Fatal("ledge-recovery inputs must sneak during the retreat")
	}
	if !math.IsNaN(inputs.Yaw) {
		t.Fatalf("Yaw = %.2f, want NaN (world-absolute throttle, no yaw change)", inputs.Yaw)
	}

	// Force the window to have already elapsed rather than sleeping real
	// wall-clock time in the test.
	exec.ledgeRecoveryMu.Lock()
	exec.ledgeRecoveryUntil = time.Now().Add(-time.Millisecond)
	exec.ledgeRecoveryMu.Unlock()

	if _, active := exec.activeLedgeRecoveryInputs(); active {
		t.Fatal("the window must close once ledgeRecoveryUntil has passed")
	}
}

// TestTick_LedgeRecoveryOverridesNavigationMode confirms that while a
// ledge-recovery window is open, tick() drives the retreat direction
// instead of generateNavigationInputs, and never advances the active
// path's own currentStep - so the path resumes exactly where it left
// off once the window closes, per TriggerLedgeRecovery's own doc
// comment.
func TestTick_LedgeRecoveryOverridesNavigationMode(t *testing.T) {
	exec := createTestPhysicsExecutor()

	pos, _, _, _ := exec.physicsState.GetPosition()
	path := &pathfinding.Path{
		Steps: []pathfinding.PathStep{
			{Position: models.V3{X: pos.X + 5, Y: pos.Y, Z: pos.Z}, Movement: pathfinding.Traverse, Cost: 1.0},
		},
		TotalCost: 1.0,
		StartPos:  pos,
		GoalPos:   models.V3{X: pos.X + 5, Y: pos.Y, Z: pos.Z},
		Found:     true,
	}
	if err := exec.SetPath(path); err != nil {
		t.Fatalf("SetPath: %v", err)
	}

	// Retreat in -X, directly away from the path's own +X target.
	exec.TriggerLedgeRecovery(-1, 0)

	exec.pathMu.RLock()
	stepBefore := exec.currentStep
	exec.pathMu.RUnlock()

	exec.tick()

	exec.pathMu.RLock()
	stepAfter := exec.currentStep
	exec.pathMu.RUnlock()
	if stepAfter != stepBefore {
		t.Fatalf("currentStep changed from %d to %d during an active ledge-recovery window - navigation must not run", stepBefore, stepAfter)
	}

	vel := exec.physicsState.GetVelocity()
	if vel.X >= 0 {
		t.Fatalf("velocity.X = %.4f after one tick of -X ledge recovery, want negative (retreating), not toward the path's +X target", vel.X)
	}
}
