package rlenv_test

import (
	"context"
	"math/rand"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// This file tests Config.SeedTrialOmenSeconds —
// docs/plans/28-trial-chamber-readiness.md (local to mc-rsi-trainer and
// untracked), gap 5: the one genuinely new piece that section's "Resolved
// design" calls for, now that detection (agent.GetOwnActiveEffect) and
// application (agent.SeedStatusEffect) both already exist.

// TestSeedTrialOmenSecondsReachesSeeder verifies a positive
// Config.SeedTrialOmenSeconds results in exactly one SeedStatusEffect
// call for minecraft:trial_omen, with that duration and amplifier 0 — the
// effect name the trial spawner itself actually checks for
// (TrialSpawnerData.java's findPlayerWithOmen, source-confirmed in
// rlenv/seed.go's own trialOmenEffectName doc comment), not something
// this test re-derives independently.
func TestSeedTrialOmenSecondsReachesSeeder(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.SeedTrialOmenSeconds = 120
	cfg.Seeder = rlenv.DefaultEpisodeSeeder
	env := newTestEnvironment(t, agent, cfg)

	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if len(agent.seedStatusEffectCalls) != 1 {
		t.Fatalf("seedStatusEffectCalls = %d, want 1", len(agent.seedStatusEffectCalls))
	}
	got := agent.seedStatusEffectCalls[0]
	if got.effectName != "minecraft:trial_omen" || got.durationSeconds != 120 || got.amplifier != 0 {
		t.Fatalf("seedStatusEffectCalls[0] = %+v, want {minecraft:trial_omen 120 0}", got)
	}
}

// TestSeedTrialOmenSecondsZeroSkipsSeeding verifies the default (<= 0)
// never seeds anything — every existing trial_spawner_clear/combat/etc.
// episode that never sets this field must be unaffected, same
// "<= 0 means don't" convention every other optional seed field in this
// package already follows.
func TestSeedTrialOmenSecondsZeroSkipsSeeding(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.Seeder = rlenv.DefaultEpisodeSeeder
	env := newTestEnvironment(t, agent, cfg)

	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if len(agent.seedStatusEffectCalls) != 0 {
		t.Fatalf("seedStatusEffectCalls = %d, want 0 (SeedTrialOmenSeconds unset)", len(agent.seedStatusEffectCalls))
	}
}

// TestTaskSelectorOverrideReachesSeederForTrialOmen verifies
// Config.SeedTrialOmenSeconds survives the TaskOverride round trip the
// same way every other task field does (TestTaskSelectorOverrideReachesSeeder
// covers MineTargetBlock; this is this field's own analogue) — without the
// environment.go copy, a curriculum's chosen ominous episodes would never
// actually seed the effect, silently defeating the whole mechanism.
func TestTaskSelectorOverrideReachesSeederForTrialOmen(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.TaskSelector = func(episode int, _ *rand.Rand) rlenv.TaskOverride {
		return rlenv.TaskOverride{SeedTrialOmenSeconds: 60}
	}
	cfg.Seeder = rlenv.DefaultEpisodeSeeder
	env := newTestEnvironment(t, agent, cfg)

	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if len(agent.seedStatusEffectCalls) != 1 {
		t.Fatalf("seedStatusEffectCalls = %d, want 1", len(agent.seedStatusEffectCalls))
	}
	if got := agent.seedStatusEffectCalls[0]; got.durationSeconds != 60 {
		t.Fatalf("seedStatusEffectCalls[0].durationSeconds = %d, want 60 (the TaskSelector-chosen value)", got.durationSeconds)
	}
}
