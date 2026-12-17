package rlenv_test

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// TestStepCombatSecondarySurvivesKillWithoutTrialSpawner confirms
// Config.CombatSecondary suppresses ActionCombat's own
// one-kill-ends-the-episode behavior on its own, with no
// TrialSpawnerSearchRadius involved at all - docs/plans/
// 31-cross-task-mob-reactivity.md (local to mc-rsi-trainer, untracked)
// Part 2's resolved design, generalizing the suppression
// TestStepTrialSpawnerClearSurvivesKillWithoutCooldown already confirms
// for the TrialSpawnerSearchRadius-specific case.
func TestStepCombatSecondarySurvivesKillWithoutTrialSpawner(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setCombatTarget("minecraft:zombie", 11, 5, 0, 0, 20)
	cfg := testConfig()
	cfg.CombatTargetMobType = "minecraft:zombie"
	cfg.CombatSecondary = true // no TrialSpawnerSearchRadius set at all
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionCombat)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if result.Done {
		t.Fatalf("Done = true on the kill, want false (CombatSecondary suppresses the episode-ending side effect)")
	}
	if result.Reward <= 0 {
		t.Fatalf("Reward = %v, want positive (combatRewardBonus still pays the kill regardless of CombatSecondary)", result.Reward)
	}
}

// TestStepCombatSecondaryDefaultFalseStillEndsOnFirstKill confirms the
// new field's zero value changes nothing for a plain combat episode -
// same contract TestStepCombatWithoutTrialSpawnerTrackingStillEndsOnFirstKill
// (trial_spawner_test.go) already covers for TrialSpawnerSearchRadius,
// now for CombatSecondary too.
func TestStepCombatSecondaryDefaultFalseStillEndsOnFirstKill(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setCombatTarget("minecraft:zombie", 11, 5, 0, 0, 20)
	cfg := testConfig()
	cfg.CombatTargetMobType = "minecraft:zombie" // CombatSecondary left at false
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionCombat)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !result.Done {
		t.Fatalf("Done = false, want true (plain combat task, CombatSecondary unset, ends on first kill)")
	}
}
