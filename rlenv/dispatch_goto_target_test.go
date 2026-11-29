package rlenv_test

import (
	"context"
	"math"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// distanceFromOrigin is a small helper for the tests below - none of them
// care about direction, only how far a single ActionGoToTarget dispatch
// actually moved the (teleport-on-MoveTo) fake agent.
func distanceFromOrigin(x, y, z float64) float64 {
	return math.Sqrt(x*x + y*y + z*z)
}

// TestBlindExplorationGotoClampedToShortHop confirms the fix for the live
// gap found 2026-11-04 (docs/plans/21-buried-mining-success.md): while
// buried-search exploration is still blind (ore never yet seen), a single
// ActionGoToTarget dispatch must travel only a short hop (mirrors
// rlenv's own private blindExploreStepDistance, 4 blocks) toward the
// quadrant point, not the full remaining distance - so the once-per-Step
// refreshMineTarget call gets far more chances to notice something this
// dig exposed before the bot has wandered well past it. buriedTestConfig
// (MineSearchRadius 10, explore depth defaulting to half=5) puts the
// nearest quadrant point roughly sqrt(5^2+5^2+5^2) ≈ 8.7 blocks from the
// origin - comfortably farther than the 4-block clamp, so an unclamped
// dispatch would land far past where this test expects it to stop.
func TestBlindExplorationGotoClampedToShortHop(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := buriedTestConfig()
	env := newTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	if _, err := env.Step(ctx, rlenv.ActionGoToTarget); err != nil {
		t.Fatalf("Step: %v", err)
	}

	got := distanceFromOrigin(agent.x, agent.y, agent.z)
	const wantMax = 4.5 // blindExploreStepDistance (4) plus float slack
	if got > wantMax {
		t.Fatalf("distance traveled = %.2f, want <= %.2f (clamped to a short hop) - landed at (%.2f,%.2f,%.2f)", got, wantMax, agent.x, agent.y, agent.z)
	}
	const wantMin = 3.5 // should use the full clamp budget, not stop short
	if got < wantMin {
		t.Fatalf("distance traveled = %.2f, want >= %.2f - the dispatch should use its full short-hop budget when the quadrant point is much farther away", got, wantMin)
	}
}

// TestOrdinaryGotoNotClamped confirms clamping is scoped to blind buried
// exploration only: an ordinary (non-buried) goto task's single fixed
// TargetOffset point must still be dispatched in full, exactly as before
// this change. testConfig's own TargetOffset is {5,0,0} - farther than
// the 4-block clamp, so a wrongly-applied clamp would be caught here.
func TestOrdinaryGotoNotClamped(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	env := newTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	if _, err := env.Step(ctx, rlenv.ActionGoToTarget); err != nil {
		t.Fatalf("Step: %v", err)
	}

	got := distanceFromOrigin(agent.x, agent.y, agent.z)
	const wantMin = 4.9 // should reach (close to) the full TargetOffset distance (5), not stop at the 4-block clamp
	if got < wantMin {
		t.Fatalf("distance traveled = %.2f, want >= %.2f - an ordinary goto task must not be clamped, landed at (%.2f,%.2f,%.2f)", got, wantMin, agent.x, agent.y, agent.z)
	}
}

// TestKnownBuriedTargetGotoIsClamped confirms the clamp now applies even
// once the target has been seen (mineEverSeen) - widened 2026-11-10 (see
// dispatchGoToTarget's own doc comment): a long, uninterrupted dispatch
// straight to a known target can still tunnel through several blocks
// before refreshMineTarget gets another look, potentially walking past a
// *different*, not-yet-known instance of the target exposed along the
// way - found live, spectating a bot do exactly this. Every buried-
// target hop is now capped at blindExploreStepDistance regardless of
// mineEverSeen; multiple Steps still converge on the full known-target
// distance, just over more than one hop.
func TestKnownBuriedTargetGotoIsClamped(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setMineBlock("minecraft:coal_ore", 8, 0, 0) // 8 blocks away, farther than the clamp
	cfg := buriedTestConfig()
	env := newTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	// First step resolves the target via refreshMineTarget (mineEverSeen
	// becomes true at the END of this step) but dispatches toward the
	// still-blind exploration point, since mineEverSeen was false when
	// THIS step's dispatch was computed.
	if _, err := env.Step(ctx, rlenv.ActionWait); err != nil {
		t.Fatalf("Step 1 (ActionWait, resolves the target): %v", err)
	}

	// Second step: mineEverSeen is now true, but the dispatch should
	// still cover only one clamped hop (~4 blocks), not the full 8.
	if _, err := env.Step(ctx, rlenv.ActionGoToTarget); err != nil {
		t.Fatalf("Step 2 (ActionGoToTarget): %v", err)
	}
	got := distanceFromOrigin(agent.x, agent.y, agent.z)
	const wantMax = 4.1
	if got > wantMax {
		t.Fatalf("distance traveled = %.2f, want <= %.2f - a known buried target dispatch must still be clamped to one hop, landed at (%.2f,%.2f,%.2f)", got, wantMax, agent.x, agent.y, agent.z)
	}

	// Third step: a second clamped hop should close the remaining
	// distance, confirming multiple Steps still converge on the known
	// target rather than getting stuck short of it.
	if _, err := env.Step(ctx, rlenv.ActionGoToTarget); err != nil {
		t.Fatalf("Step 3 (ActionGoToTarget): %v", err)
	}
	got = distanceFromOrigin(agent.x, agent.y, agent.z)
	const wantMin = 7.9 // should reach (close to) the known target's distance (8) after two hops
	if got < wantMin {
		t.Fatalf("distance traveled after 2 hops = %.2f, want >= %.2f, landed at (%.2f,%.2f,%.2f)", got, wantMin, agent.x, agent.y, agent.z)
	}
}

// TestBlindExplorationDoesNotClimbBackToStaleDepth is the fix found live,
// 2026-11-27: the quadrant exploration target's Y is fixed once per
// episode (anchorY - buriedExploreDepth(), 0 - 5 = -5 for buriedTestConfig's
// MineSearchRadius 10) and never adjusted as digging actually progresses.
// Once the bot has JUST dug past that depth by a small amount (here, 2
// blocks - within one hop, blindExploreStepDistance 4), re-dispatching
// straight at the stale Y asks it to climb back up into the shaft it only
// just excavated - open air above, nothing for the pathfinder to stand
// on, a guaranteed "missing ground support" failure every time (72% of
// all movetoquiet failures in one live window). For a SMALL, recent
// overshoot like this, the dispatched Y should instead stay at the bot's
// own current depth, continuing toward the quadrant's X/Z rather than
// climbing - see TestBlindExplorationClimbsBackWhenFarBelowStaleDepth for
// the opposite case (a large overshoot, where climbing back is correct).
func TestBlindExplorationDoesNotClimbBackToStaleDepth(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := buriedTestConfig()
	env := newTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	// Simulate having just dug slightly past the quadrant's fixed
	// exploration depth (-5) before this dispatch - overshoot of 2,
	// within one hop's worth (blindExploreStepDistance 4).
	agent.y = -7

	if _, err := env.Step(ctx, rlenv.ActionGoToTarget); err != nil {
		t.Fatalf("Step: %v", err)
	}

	if agent.y > -6.5 {
		t.Fatalf("agent.y = %.2f after dispatch, want it to stay near -7 (not climb back toward the stale target depth -5) - a bot that only just dug slightly past the exploration depth should keep heading toward the quadrant's X/Z at its own current depth, not be walked back up into the shaft it just excavated", agent.y)
	}
}

// TestBlindExplorationClimbsBackWhenFarBelowStaleDepth is the fix found
// live, 2026-11-28: the stale-depth clamp above must not be unconditional
// - a bot that ends up WAY below the exploration target through no
// digging of its own this episode (e.g. falling into a hole left over
// from a different episode entirely, well past where ore could ever be
// seeded) must still be allowed to climb back toward the depth where its
// actual goal realistically is, or it's stuck wandering horizontally
// forever with no path to ever succeeding - spectated directly: a bot
// visibly moving back and forth but never upward, 8+ blocks below the
// target depth.
func TestBlindExplorationClimbsBackWhenFarBelowStaleDepth(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := buriedTestConfig()
	env := newTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	// Simulate having fallen well below the quadrant's fixed exploration
	// depth (-5) - overshoot of 5, more than one hop's worth
	// (blindExploreStepDistance 4), the signature of a fall rather than
	// deliberate digging toward it.
	agent.y = -10

	if _, err := env.Step(ctx, rlenv.ActionGoToTarget); err != nil {
		t.Fatalf("Step: %v", err)
	}

	if agent.y <= -10 {
		t.Fatalf("agent.y = %.2f after dispatch, want it to climb back up toward the target depth -5 (not stay pinned at -10) - a bot drastically below the exploration depth must still be allowed to climb back toward where its goal realistically is", agent.y)
	}
}
