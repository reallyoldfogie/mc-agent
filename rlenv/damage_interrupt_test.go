package rlenv_test

import (
	"context"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// justTookDamage's observation indices (observation.go's own doc comment
// on observationSize - docs/plans/34-sudden-damage-interrupt.md, local to
// mc-rsi-trainer and untracked).
const (
	justTookDamageDxIdx          = 129
	justTookDamageDzIdx          = 130
	justTookDamageHasPositionIdx = 131
	justTookDamageHostileIdx     = 132
	justTookDamageAgeIdx         = 133
	justTookDamageKnownIdx       = 134
)

// TestJustTookDamageObservationZeroValueBeforeAnyDamage checks the
// ambient signal's zero-value shape (no damage ever recorded), the same
// "disabled/unknown reads as all-zero" contract heardWarden/creeperIgnited
// already have.
func TestJustTookDamageObservationZeroValueBeforeAnyDamage(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	env := newTestEnvironment(t, agent, cfg)
	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	for _, idx := range []int{justTookDamageDxIdx, justTookDamageDzIdx, justTookDamageHasPositionIdx, justTookDamageHostileIdx, justTookDamageAgeIdx, justTookDamageKnownIdx} {
		if obs.Values[idx] != 0 {
			t.Errorf("justTookDamage feature %d = %v before any damage, want 0", idx, obs.Values[idx])
		}
	}
}

// TestJustTookDamageObservationReflectsRecordedEventOnReset checks the
// ambient signal reads correctly from a settable fake-agent field - known,
// a resolved position (delta from the bot's own position), hostile, and
// age all reflected, mirroring heardWarden's own test shape.
func TestJustTookDamageObservationReflectsRecordedEventOnReset(t *testing.T) {
	agent := newFakeAgent(10, 0, 10)
	agent.setLastDamageEvent(7, 13, true, true, 2.5) // hostile, 2.5s ago, position (7,_,13)
	cfg := testConfig()
	env := newTestEnvironment(t, agent, cfg)
	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if obs.Values[justTookDamageKnownIdx] != 1 {
		t.Fatalf("justTookDamageKnown = %v, want 1", obs.Values[justTookDamageKnownIdx])
	}
	if obs.Values[justTookDamageHasPositionIdx] != 1 {
		t.Fatalf("justTookDamageHasPosition = %v, want 1", obs.Values[justTookDamageHasPositionIdx])
	}
	if obs.Values[justTookDamageHostileIdx] != 1 {
		t.Fatalf("justTookDamageHostile = %v, want 1", obs.Values[justTookDamageHostileIdx])
	}
	if dx, dz := obs.Values[justTookDamageDxIdx], obs.Values[justTookDamageDzIdx]; dx != -3 || dz != 3 {
		t.Fatalf("justTookDamage delta = (%v,%v), want (-3,3) (attacker at (7,13), bot at (10,10))", dx, dz)
	}
	if obs.Values[justTookDamageAgeIdx] != 2.5 {
		t.Fatalf("justTookDamageAge = %v, want 2.5", obs.Values[justTookDamageAgeIdx])
	}
}

// TestJustTookDamageObservationHasPositionFalseZeroesDelta checks that a
// known-but-positionless damage event (e.g. starvation) reports
// known=1, hasPosition=0, and a zeroed delta - distinct from "no damage
// at all," matching observation.go's own doc comment on why
// justTookDamageHasPosition is a separate flag from justTookDamageKnown.
func TestJustTookDamageObservationHasPositionFalseZeroesDelta(t *testing.T) {
	agent := newFakeAgent(10, 0, 10)
	agent.setLastDamageEvent(999, 999, false, false, 1) // no position resolved, routine
	cfg := testConfig()
	env := newTestEnvironment(t, agent, cfg)
	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if obs.Values[justTookDamageKnownIdx] != 1 {
		t.Fatalf("justTookDamageKnown = %v, want 1", obs.Values[justTookDamageKnownIdx])
	}
	if obs.Values[justTookDamageHasPositionIdx] != 0 {
		t.Fatalf("justTookDamageHasPosition = %v, want 0", obs.Values[justTookDamageHasPositionIdx])
	}
	if obs.Values[justTookDamageHostileIdx] != 0 {
		t.Fatalf("justTookDamageHostile = %v, want 0", obs.Values[justTookDamageHostileIdx])
	}
	if dx, dz := obs.Values[justTookDamageDxIdx], obs.Values[justTookDamageDzIdx]; dx != 0 || dz != 0 {
		t.Fatalf("justTookDamage delta = (%v,%v), want (0,0) when hasPosition is false", dx, dz)
	}
}

// TestMoveAwayFromDamageFleesTowardAwayFromKnownAttacker checks the
// operator-confirmed redirect: moveAwayFromDamage flees away from the
// resolved attacker position (docs/plans/34-sudden-damage-interrupt.md,
// local to mc-rsi-trainer and untracked) instead of the fixed +X/+Z pair,
// when a position is known.
func TestMoveAwayFromDamageFleesTowardAwayFromKnownAttacker(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setHealth(20, 20, 20)
	cfg := testConfig()
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	// Health drop since Reset triggers moveAwayFromDamage at the top of
	// the next Step; the attacker is due south (+Z) of the bot, so a
	// correct redirect flees north (-Z), not the fixed +X/+Z pair.
	agent.setLastDamageEvent(0, 10, true, true, 0.1)
	agent.setHealth(10, 20, 20)

	if _, err := env.Step(context.Background(), rlenv.ActionWait); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if agent.moveToWithChatCalls == 0 {
		t.Fatal("moveAwayFromDamage should have attempted a flee MoveTo")
	}
	if agent.lastMoveToX != 0 || agent.lastMoveToZ >= 0 {
		t.Fatalf("flee target = (%v,_,%v), want x=0 and a negative z (away from the attacker at z=10)", agent.lastMoveToX, agent.lastMoveToZ)
	}
}

// TestAwaitStepInterruptedByDamageReturnsWellBeforeStepTimeout is the
// interrupt mechanism's core claim (docs/plans/
// 34-sudden-damage-interrupt.md Part 2, local to mc-rsi-trainer and
// untracked): a damage event mid-dispatch must make Step() return almost
// immediately, not wait out the rest of Config.StepTimeout, and must NOT
// count toward consecutiveStepTimeouts (proven here via
// Config.MaxConsecutiveStepTimeouts - if the interrupt were
// mis-attributed as a genuine timeout, this would end the episode after
// just the one Step, which it must not).
func TestAwaitStepInterruptedByDamageReturnsWellBeforeStepTimeout(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.moveToWithChatDelay = 2 * time.Second // never resolves within StepTimeout on its own
	cfg := testConfig()
	cfg.StepTimeout = 300 * time.Millisecond
	cfg.MaxConsecutiveStepTimeouts = 1 // any mis-attributed increment would end the episode immediately
	env := newTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	agent.armDamageSignal()
	go func() {
		time.Sleep(30 * time.Millisecond)
		agent.fireDamageSignal()
	}()

	start := time.Now()
	result, err := env.Step(ctx, rlenv.ActionGoToTarget)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if elapsed >= cfg.StepTimeout {
		t.Fatalf("Step took %v, want well under StepTimeout (%v) - the damage interrupt should have cut the wait short", elapsed, cfg.StepTimeout)
	}
	if result.Done {
		t.Fatal("a damage-interrupted step must not count toward MaxConsecutiveStepTimeouts, so the episode must not end here")
	}
	if agent.moveToWithChatCalls != 1 {
		t.Fatalf("MoveTo calls = %d, want 1 (dispatched once, still running in the background)", agent.moveToWithChatCalls)
	}

	// The still-running dispatch stays tracked as inflight: a follow-up
	// Step that dispatches nothing new (ActionWait) must hit the
	// "dispatched nothing while an earlier action is still inflight"
	// path, which only fires when e.inflight is non-nil - proving the
	// interrupted action is still being tracked, not forgotten.
	result2, err := env.Step(ctx, rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step 2: %v", err)
	}
	if !result2.Done {
		t.Fatal("Step 2 (ActionWait while the interrupted action is still inflight) should hit the orphaned-inflight path and end the episode (MaxConsecutiveStepTimeouts=1), proving the action was still tracked as inflight after the interrupt")
	}
}
