package rlenv_test

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// --- Trial spawner tracking (docs/plans/28-trial-chamber-readiness.md, local/untracked, gap 1) ---

func TestStepTrialSpawnerWithRadiusZeroIsNoOp(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.trialSpawnerBlockFound, agent.trialSpawnerBlockX, agent.trialSpawnerBlockY, agent.trialSpawnerBlockZ = true, 5, 0, 0
	env := newTestEnvironment(t, agent, testConfig()) // TrialSpawnerSearchRadius unset (0)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if visible := result.Observation.Values[123]; visible != 0 {
		t.Fatalf("trialSpawnerVisible = %v, want 0 (no task configured)", visible)
	}
}

func TestStepTrialSpawnerVisibleAndTracked(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.trialSpawnerBlockFound, agent.trialSpawnerBlockX, agent.trialSpawnerBlockY, agent.trialSpawnerBlockZ = true, 5, 0, 0
	agent.blockProperties = map[[3]int]map[string]string{
		{5, 0, 0}: {"trial_spawner_state": "active"},
	}
	cfg := testConfig()
	cfg.TrialSpawnerSearchRadius = 16
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if visible := result.Observation.Values[123]; visible != 1 {
		t.Fatalf("trialSpawnerVisible = %v, want 1", visible)
	}
	if active := result.Observation.Values[124]; active != 1 {
		t.Fatalf("goalTrialSpawnerActive = %v, want 1", active)
	}
	// trialSpawnerDx/Dy/Dz at indices 120-122: spawner is at (5,0,0), agent at (0,0,0).
	if dx := result.Observation.Values[120]; dx != 5 {
		t.Fatalf("trialSpawnerDx = %v, want 5", dx)
	}
	if result.Done {
		t.Fatalf("Done = true while state is still active, want false")
	}
}

// TestStepTrialSpawnerCooldownPaysBonusAndEndsEpisode mirrors
// TestStepVaultUnlockedPaysBonusAndEndsEpisode's own shape exactly:
// mutate the fake's tracked trial_spawner_state directly between two
// Step calls (simulating the transition being caused by anything - the
// server's own tick, not necessarily this step's own dispatched action)
// and confirm the bonus pays and the episode ends only once the state
// actually reaches "cooldown" - reaching "waiting_for_reward_ejection"
// first, the moment combat itself actually finishes, must NOT pay the
// bonus yet (the plan's own chosen success signal is the full reward-
// ejection ritual completing, not just the fight ending).
func TestStepTrialSpawnerCooldownPaysBonusAndEndsEpisode(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.trialSpawnerBlockFound, agent.trialSpawnerBlockX, agent.trialSpawnerBlockY, agent.trialSpawnerBlockZ = true, 5, 0, 0
	agent.blockProperties = map[[3]int]map[string]string{
		{5, 0, 0}: {"trial_spawner_state": "active"},
	}
	cfg := testConfig()
	cfg.TrialSpawnerSearchRadius = 16
	env := newTestEnvironment(t, agent, cfg)

	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	// All waves spawned and dead: the fight is over, but reward ejection
	// hasn't happened yet. Must not pay the bonus or end the episode.
	agent.blockProperties[[3]int{5, 0, 0}] = map[string]string{"trial_spawner_state": "waiting_for_reward_ejection"}
	result, err := env.Step(context.Background(), rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if result.Done {
		t.Fatalf("Done = true at waiting_for_reward_ejection, want false (the plan's success signal is cooldown, not the fight simply ending)")
	}

	// The reward-ejection ritual finishes: state reaches cooldown.
	agent.blockProperties[[3]int{5, 0, 0}] = map[string]string{"trial_spawner_state": "cooldown"}
	result, err = env.Step(context.Background(), rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !result.Done {
		t.Fatalf("Done = false after an observed trial_spawner_state transition to cooldown, want true")
	}
	// Allow for the per-step time penalty subtracted from every step
	// regardless of outcome - this just needs to clearly be "the bonus
	// fired," not match it to the exact cent.
	if result.Reward < trialSpawnerClearRewardBonusForTest-1 {
		t.Fatalf("reward = %v, want at least trialSpawnerClearRewardBonus (%v) minus a small time penalty", result.Reward, trialSpawnerClearRewardBonusForTest)
	}
}

// trialSpawnerClearRewardBonusForTest mirrors reward.go's own unexported
// trialSpawnerClearRewardBonus constant (10.0) - duplicated here rather
// than exported, matching this package's existing convention (see
// vaultRewardBonusForTest in vault_test.go).
const trialSpawnerClearRewardBonusForTest = 10.0
