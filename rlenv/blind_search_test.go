package rlenv_test

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/cRL-go/pkg/rl"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// vaultSearchTestConfig mirrors buriedTestConfig()'s own shape
// (unknown_direction_test.go) for unlock_vault: GoToTargetDisabled since
// unlock_vault has no separate goto component of its own
// (pkg/curriculum/rlenvadapter/adapter.go, mc-rsi-trainer), and
// UnlockVaultSearchRadius so blindSearchActive() (and therefore the
// generalized exploration-signal block, docs/plans/32-cross-task-
// exploration-and-search.md, mc-rsi-trainer, local/untracked) is active.
func vaultSearchTestConfig() rlenv.Config {
	cfg := testConfig()
	cfg.GoToTargetDisabled = true
	cfg.UnlockVaultSearchRadius = 10
	return cfg
}

// trialSpawnerSearchTestConfig mirrors vaultSearchTestConfig()'s exact
// shape for trial_spawner_clear[_ominous].
func trialSpawnerSearchTestConfig() rlenv.Config {
	cfg := testConfig()
	cfg.GoToTargetDisabled = true
	cfg.TrialSpawnerSearchRadius = 10
	return cfg
}

// TestBlindSearchUnknownValidWhileVaultUnseen confirms the generalized
// exploration signal (indices 21-24) fires for an unlock_vault episode
// the same way it already does for mine_buried - before this
// generalization, blindSearchActive() didn't exist and this episode shape
// got no signal and no way to move at all (see
// TestBlindSearchGoToLegalAndTargetsExplorationPointForUnlockVault below
// for the actionLegal() half of that same historical gap).
func TestBlindSearchUnknownValidWhileVaultUnseen(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.heldItem = "minecraft:trial_key"
	env := newTestEnvironment(t, agent, vaultSearchTestConfig()) // vaultBlockFound unset (false)

	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if valid := obs.Values[24]; valid != 1 {
		t.Fatalf("unknownValid = %v, want 1 (vault never seen, quadrants remain to explore)", valid)
	}
	dx, dy, dz := obs.Values[21], obs.Values[22], obs.Values[23]
	if dx == 0 && dy == 0 && dz == 0 {
		t.Fatalf("unknownDx/Dy/Dz = (0,0,0) while unknownValid=1 — must point somewhere")
	}
	if visible := obs.Values[117]; visible != 0 {
		t.Fatalf("vaultVisible = %v, want 0 (not placed yet)", visible)
	}
}

// TestBlindSearchUnknownValidZeroOnceVaultVisible confirms the escape
// hatch (blindSearchTargetFound(), generalizing mineEverSeen) fires once
// vaultVisible is true: vaultDx/Dy/Dz is a strictly better signal from
// then on, mirroring TestUnknownDirectionZeroOnceTargetSeen's mine_buried
// case exactly.
func TestBlindSearchUnknownValidZeroOnceVaultVisible(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.vaultBlockFound, agent.vaultBlockX, agent.vaultBlockY, agent.vaultBlockZ = true, 3, 0, 4
	env := newTestEnvironment(t, agent, vaultSearchTestConfig())

	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if visible := obs.Values[117]; visible != 1 {
		t.Fatalf("vaultVisible = %v, want 1 (placed within search radius from the start)", visible)
	}
	if valid := obs.Values[24]; valid != 0 {
		t.Fatalf("unknownValid = %v, want 0 (vaultVisible=1 — vaultDx/Dy/Dz is the better signal now)", valid)
	}
}

// TestBlindSearchGoToLegalAndTargetsExplorationPointForUnlockVault is the
// unlock_vault counterpart to goto_buried_test.go's
// TestGoToLegalAndTargetsExplorationPointWhenBuriedTargetUnseen, and the
// core regression for this session's audit finding: before
// blindSearchActive(), unlock_vault (GoToTargetDisabled unconditionally
// true, pkg/curriculum/rlenvadapter/adapter.go, mc-rsi-trainer - the exact
// same shape mine_buried had before its own historical fix) had
// ActionGoToTarget illegal for the entire episode whenever the vault
// wasn't already visible from Config.ResetOrigin - the bot simply could
// not move. Confirmed live-relevant, not hypothetical: both unlock_vault
// and trial_spawner_clear[_ominous] carry nonzero curriculum weight
// already (configs/curriculum-full.json, mc-rsi-trainer).
func TestBlindSearchGoToLegalAndTargetsExplorationPointForUnlockVault(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	env := newTestEnvironment(t, agent, vaultSearchTestConfig()) // vaultBlockFound unset (false)

	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if !legal(env, rlenv.ActionGoToTarget) {
		t.Fatal("ActionGoToTarget not legal with the vault unresolved — the bot has no way to move at all")
	}
	unknownDx, unknownDy, unknownDz, unknownValid := obs.Values[21], obs.Values[22], obs.Values[23], obs.Values[24]
	if unknownValid != 1 {
		t.Fatalf("unknownValid = %v, want 1", unknownValid)
	}
	wantX, wantY, wantZ := float64(unknownDx), float64(unknownDy), float64(unknownDz)

	arrived := false
	for i := 0; i < 10 && !arrived; i++ {
		result := step(t, env, rlenv.ActionGoToTarget)
		if result.Done {
			t.Fatal("Done = true dispatching GoToTarget toward the exploration point — nothing should end the episode here")
		}
		pos, _, _, ok := agent.GetPosition()
		if !ok {
			t.Fatal("agent position should be known after Step")
		}
		arrived = arrivedAt(pos.X, pos.Y, pos.Z, wantX, wantY, wantZ)
	}
	if !arrived {
		t.Fatalf("never reached the exploration point (%v,%v,%v) after 10 clamped-hop dispatches", wantX, wantY, wantZ)
	}
}

// TestBlindSearchGoToTargetsExactVaultPositionOnceVaultSeen is the
// unlock_vault counterpart to goto_buried_test.go's
// TestGoToTargetsExactPositionOnceBuriedTargetSeen: once the vault has
// been resolved via FindVisibleBlock, GoToTarget should walk the bot
// precisely to it (blindSearchResolvedPosition(), not just the right
// general quadrant). Distance 5 (farther than the 4-block
// blindExploreStepDistance clamp, which blindSearchActive() now applies
// to this Kind too) takes two hops, not one.
func TestBlindSearchGoToTargetsExactVaultPositionOnceVaultSeen(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.vaultBlockFound, agent.vaultBlockX, agent.vaultBlockY, agent.vaultBlockZ = true, 3, 0, 4 // visible from the start
	env := newTestEnvironment(t, agent, vaultSearchTestConfig())

	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if !legal(env, rlenv.ActionGoToTarget) {
		t.Fatal("ActionGoToTarget not legal with the vault already resolved")
	}

	result := step(t, env, rlenv.ActionGoToTarget)
	if result.Done {
		t.Fatal("Done = true dispatching GoToTarget toward the resolved vault position")
	}
	pos, _, _, ok := agent.GetPosition()
	if !ok {
		t.Fatal("agent position should be known after Step")
	}
	if pos.X == 3 && pos.Y == 0 && pos.Z == 4 {
		t.Fatal("first hop already reached the exact target - expected it clamped short like any other blind-search dispatch")
	}

	result = step(t, env, rlenv.ActionGoToTarget)
	if result.Done {
		t.Fatal("Done = true dispatching GoToTarget toward the resolved vault position")
	}
	pos, _, _, ok = agent.GetPosition()
	if !ok {
		t.Fatal("agent position should be known after Step")
	}
	if pos.X != 3 || pos.Y != 0 || pos.Z != 4 {
		t.Fatalf("agent ended at (%v,%v,%v) after a second hop, want the exact resolved vault position (3,0,4)", pos.X, pos.Y, pos.Z)
	}
}

// TestBlindSearchGoToLegalAndTargetsExplorationPointForTrialSpawner is
// the trial_spawner_clear[_ominous] counterpart, confirming
// blindSearchResolvedPosition()'s second branch (trialSpawnerVisible) and
// the same actionLegal()/currentGoToTarget() wiring apply identically.
func TestBlindSearchGoToLegalAndTargetsExplorationPointForTrialSpawner(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	env := newTestEnvironment(t, agent, trialSpawnerSearchTestConfig()) // trialSpawnerBlockFound unset (false)

	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if !legal(env, rlenv.ActionGoToTarget) {
		t.Fatal("ActionGoToTarget not legal with the trial spawner unresolved — the bot has no way to move at all")
	}
	if valid := obs.Values[24]; valid != 1 {
		t.Fatalf("unknownValid = %v, want 1", valid)
	}
}

// TestBlindSearchGoToTargetsExactTrialSpawnerPositionOnceSeen mirrors
// TestBlindSearchGoToTargetsExactVaultPositionOnceVaultSeen for
// trial_spawner_clear[_ominous].
func TestBlindSearchGoToTargetsExactTrialSpawnerPositionOnceSeen(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.trialSpawnerBlockFound, agent.trialSpawnerBlockX, agent.trialSpawnerBlockY, agent.trialSpawnerBlockZ = true, 3, 0, 4
	env := newTestEnvironment(t, agent, trialSpawnerSearchTestConfig())

	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	step(t, env, rlenv.ActionGoToTarget)
	step(t, env, rlenv.ActionGoToTarget)
	pos, _, _, ok := agent.GetPosition()
	if !ok {
		t.Fatal("agent position should be known after Step")
	}
	if pos.X != 3 || pos.Y != 0 || pos.Z != 4 {
		t.Fatalf("agent ended at (%v,%v,%v) after two hops, want the exact resolved trial spawner position (3,0,4)", pos.X, pos.Y, pos.Z)
	}
}

// TestBlindSearchUsesBuriedExploreRadiusNotSearchRadiusForVault mirrors
// mine_target_memory_test.go's
// TestMineTargetMemory_BuriedTaskUsesBuriedExploreRadiusNotMineSearchRadius:
// confirms buriedExploreRadius()'s MineBuriedExploreRadius override still
// wins over the blindSearchRadius() fallback (here, UnlockVaultSearchRadius)
// when both are set, for the generalized vault case too.
func TestBlindSearchUsesBuriedExploreRadiusNotSearchRadiusForVault(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := vaultSearchTestConfig()
	cfg.UnlockVaultSearchRadius = 100 // would place quadrant corners far away if used directly
	cfg.MineBuriedExploreRadius = 10  // half = 5, the value this test expects instead
	env := newTestEnvironment(t, agent, cfg)

	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	dx, dz := obs.Values[21], obs.Values[23]
	if abs32(dx) > 5.001 || abs32(dz) > 5.001 {
		t.Fatalf("unknownDx/Dz = (%v,%v), want within +/-5 (half of MineBuriedExploreRadius=10, not UnlockVaultSearchRadius=100)", dx, dz)
	}
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// TestBlindSearchQuadrantArrivalPaysBonusExactlyOnceForVault guards
// against a double-pay found live while writing this generalization:
// compositeGotoTask() had to start recognizing UnlockVaultSearchRadius/
// TrialSpawnerSearchRadius too (so arriving doesn't end the episode
// outright), but its own arrivalBonus branch originally only skipped
// paying for buriedTargetActive() (mine_buried/chain_mine) - leaving
// vault/trial_spawner's first quadrant arrival paid twice: once there,
// once more through markExploredQuadrant's own unconditional per-
// quadrant bonus (which already applies to any blindSearchActive()
// episode). Confirms the fix: exactly one arrivalBonus's worth of
// reward, not two, on the step that reaches the first quadrant corner.
func TestBlindSearchQuadrantArrivalPaysBonusExactlyOnceForVault(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	env := newTestEnvironment(t, agent, vaultSearchTestConfig()) // vaultBlockFound unset (false)

	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	unknownDx, unknownDy, unknownDz := obs.Values[21], obs.Values[22], obs.Values[23]
	wantX, wantY, wantZ := float64(unknownDx), float64(unknownDy), float64(unknownDz)

	var result rl.StepResult
	arrived := false
	for i := 0; i < 10 && !arrived; i++ {
		result = step(t, env, rlenv.ActionGoToTarget)
		if result.Done {
			t.Fatal("Done = true dispatching GoToTarget toward the exploration point — nothing should end a composite unlock_vault episode here")
		}
		pos, _, _, ok := agent.GetPosition()
		if !ok {
			t.Fatal("agent position should be known after Step")
		}
		arrived = arrivedAt(pos.X, pos.Y, pos.Z, wantX, wantY, wantZ)
	}
	if !arrived {
		t.Fatalf("never reached the exploration point (%v,%v,%v) after 10 clamped-hop dispatches", wantX, wantY, wantZ)
	}
	// 10.0 (arrivalBonus) + a tiny per-step time penalty; a double-pay
	// would read close to 20.
	if result.Reward < 9 || result.Reward > 11 {
		t.Fatalf("reward on first quadrant arrival = %v, want ~10 (arrivalBonus paid exactly once, not twice)", result.Reward)
	}
}
