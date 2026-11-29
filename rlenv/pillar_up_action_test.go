package rlenv_test

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// --- Config.PillarUpTargetItem (docs/plans/PILLAR_JUMP_PLAN.md's Option B) ---
//
// Mirrors the standalone-place tests (TestStepPlaceStandalone*,
// TestActionMaskPlaceStandaloneLegalOnlyWhenConfiguredAndHeld) in shape,
// with the one deliberate difference Config.PillarUpTargetItem's own doc
// comment calls out: a successful pillar carries no reward bonus and
// never ends the episode (see action.go's actionLegal case and
// reward.go's notes on why) — this isn't a standalone episode goal the
// way Place/Equip/Craft are, just a repeatable recovery move usable
// during another task.

func TestStepPillarUpWithNoConfiguredTargetIsNoOp(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setPillarUpTarget("minecraft:dirt", 1) // held, but Config never asks for it
	env := newTestEnvironment(t, agent, testConfig())
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionPillarUp)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := agent.InventoryCount("minecraft:dirt"); got != 1 {
		t.Fatalf("held count = %d, want 1 (Config.PillarUpTargetItem unset, safe no-op like ActionWait)", got)
	}
	if result.Done {
		t.Fatalf("Done = true, want false")
	}
	if active := result.Observation.Values[95]; active != 0 {
		t.Fatalf("goalPillarUpActive = %v, want 0 (no task configured)", active)
	}
}

func TestStepPillarUpWithNothingHeldDoesNotDispatch(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.PillarUpTargetItem = "minecraft:dirt"
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionPillarUp)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if result.Done {
		t.Fatalf("Done = true, want false (nothing held to pillar with)")
	}
	if ready := result.Observation.Values[94]; ready != 0 {
		t.Fatalf("pillarUpReady = %v, want 0 (nothing held)", ready)
	}
}

func TestStepPillarUpActionRaisesYAndDoesNotEndEpisode(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setPillarUpTarget("minecraft:dirt", 2)
	cfg := testConfig()
	cfg.PillarUpTargetItem = "minecraft:dirt"
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionPillarUp)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if result.Done {
		t.Fatalf("Done = true, want false (a pillar is a repeatable recovery move, not a standalone episode goal)")
	}
	if got := agent.InventoryCount("minecraft:dirt"); got != 1 {
		t.Fatalf("held count after Step = %d, want 1 (one consumed)", got)
	}
	if got := agent.y; got != 1 {
		t.Fatalf("y after Step = %v, want 1 (pillared up one level)", got)
	}
}

func TestStepObservationReflectsPillarUpReadyRegardlessOfAction(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setPillarUpTarget("minecraft:dirt", 1)
	cfg := testConfig()
	cfg.PillarUpTargetItem = "minecraft:dirt"
	env := newTestEnvironment(t, agent, cfg)
	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if ready := obs.Values[94]; ready != 1 {
		t.Fatalf("pillarUpReady at Reset = %v, want 1", ready)
	}
	if active := obs.Values[95]; active != 1 {
		t.Fatalf("goalPillarUpActive at Reset = %v, want 1", active)
	}

	result, err := env.Step(context.Background(), rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := agent.InventoryCount("minecraft:dirt"); got != 1 {
		t.Fatalf("held count after ActionWait = %d, want 1 (nothing pillared)", got)
	}
	if ready := result.Observation.Values[94]; ready != 1 {
		t.Fatalf("pillarUpReady after ActionWait = %v, want 1 (still held)", ready)
	}
}

func TestActionMaskPillarUpLegalOnlyWhenConfiguredAndHeld(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.PillarUpTargetItem = "minecraft:dirt"
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if legal := env.ActionMask()[rlenv.ActionPillarUp]; legal {
		t.Fatalf("ActionPillarUp legal = true, want false (configured but nothing held yet)")
	}

	agent.setPillarUpTarget("minecraft:dirt", 1)
	if legal := env.ActionMask()[rlenv.ActionPillarUp]; !legal {
		t.Fatalf("ActionPillarUp legal = false, want true (item now held)")
	}

	unconfigured := newTestEnvironment(t, agent, testConfig())
	if _, err := unconfigured.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if legal := unconfigured.ActionMask()[rlenv.ActionPillarUp]; legal {
		t.Fatalf("ActionPillarUp legal = true, want false (Config.PillarUpTargetItem unset, even though held)")
	}
}
