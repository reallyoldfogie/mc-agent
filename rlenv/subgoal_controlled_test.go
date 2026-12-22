package rlenv_test

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/cRL-go/pkg/rl"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// TestStepSubgoalControlledSurvivesGotoArrival confirms
// Config.SubgoalControlled suppresses a plain goto episode's own
// arrival-ends-the-episode behavior - docs/plans/
// 37-hierarchical-rl-task-autonomy.md (local to mc-rsi-trainer,
// untracked), generalizing Config.CombatSecondary's own suppression
// shape (docs/plans/31-cross-task-mob-reactivity.md Part 2) to the goto
// Kind. Reward (the arrival bonus) still pays; only Done is suppressed.
func TestStepSubgoalControlledSurvivesGotoArrival(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig() // TargetOffset={5,0,0}, ArrivalThreshold=0.5
	cfg.SubgoalControlled = true
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionGoToTarget)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if result.Done {
		t.Fatalf("Done = true, want false (SubgoalControlled suppresses goto's own episode-ending arrival)")
	}
	if result.Reward <= 0 {
		t.Fatalf("Reward = %v, want positive (the arrival bonus still pays)", result.Reward)
	}
}

// TestStepGoToArrivalDefaultFalseStillEndsTheEpisode confirms the new
// field's zero value changes nothing for a plain goto episode - same
// contract TestStepCombatSecondaryDefaultFalseStillEndsOnFirstKill
// already covers for CombatSecondary, now for goto/SubgoalControlled.
func TestStepGoToArrivalDefaultFalseStillEndsTheEpisode(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig() // SubgoalControlled left at false
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionGoToTarget)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !result.Done {
		t.Fatalf("Done = false, want true (plain goto episode, SubgoalControlled unset, ends on arrival)")
	}
}

// TestStepSubgoalControlledSurvivesMine mirrors the goto test above for
// the mine Kind (shared by mine/mine_buried/mine_far - see
// Environment.Step's own "mined" block, gated by !e.chainActive(), not a
// separate branch per Kind).
func TestStepSubgoalControlledSurvivesMine(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setMineBlock("minecraft:stone", 5, 0, 0)
	cfg := testConfig()
	cfg.MineTargetBlock = "minecraft:stone"
	cfg.SubgoalControlled = true
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionMine)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if result.Done {
		t.Fatalf("Done = true, want false (SubgoalControlled suppresses mine's own episode-ending bonus)")
	}
	if result.Reward <= 0 {
		t.Fatalf("Reward = %v, want positive (mineRewardBonus still pays)", result.Reward)
	}
}

// TestStepSubgoalControlledSurvivesCraft mirrors the goto test above for
// the craft Kind.
func TestStepSubgoalControlledSurvivesCraft(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setCraftTarget("minecraft:stick", true, 0)
	cfg := testConfig()
	cfg.CraftTargetItem = "minecraft:stick"
	cfg.SubgoalControlled = true
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionCraft)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if result.Done {
		t.Fatalf("Done = true, want false (SubgoalControlled suppresses craft's own episode-ending bonus)")
	}
	if result.Reward <= 0 {
		t.Fatalf("Reward = %v, want positive (craftRewardBonus still pays)", result.Reward)
	}
}

// TestStepSubgoalControlledSurvivesChainMineCompletion mirrors
// TestChainMineEpisodeRunsTheWholeChain (chain_env_test.go) exactly, up
// through the final mine that finishes the chain, but with
// SubgoalControlled set: the completion bonus must still pay, but the
// episode must not end, for the chain_mine Kind specifically (the
// chainDone branch in Environment.Step).
func TestStepSubgoalControlledSurvivesChainMineCompletion(t *testing.T) {
	agent := newFakeAgent(0, -60, 0)
	agent.chainInv = map[string]int{}
	agent.chainBlocks = map[[3]int]string{}
	const oreX, oreY, oreZ = 12, -60, 5
	agent.chainBlocks[[3]int{oreX, oreY, oreZ}] = "minecraft:coal_ore"

	cfg := testConfig()
	cfg.TargetOffset = [3]float64{12, 0, 0}
	cfg.ArrivalThreshold = 1.5
	cfg.MineTargetBlock = "minecraft:oak_log"
	cfg.MineSearchRadius = 8
	cfg.CraftTargetItem = "minecraft:wooden_pickaxe"
	cfg.ChainStage = rlenv.ChainMine
	cfg.ChainMineTargetBlock = "minecraft:coal_ore"
	cfg.CollectDrops = true
	cfg.SeedAtGoal = true
	cfg.Seeder = rlenv.DefaultEpisodeSeeder
	cfg.SubgoalControlled = true
	env := newTestEnvironment(t, agent, cfg)

	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	// step is the shared helper already defined in chain_env_test.go
	// (same package, rlenv_test).
	step(t, env, rlenv.ActionGoToTarget)
	for i := 0; i < 4; i++ {
		r := step(t, env, rlenv.ActionMine)
		if r.Done {
			t.Fatalf("gathering log %d ended the episode", i+1)
		}
	}

	step(t, env, rlenv.ActionCraft)
	step(t, env, rlenv.ActionCraft)
	if r := step(t, env, rlenv.ActionPlace); r.Done {
		t.Fatal("placing the table ended a ChainMine episode")
	}

	craftedPickaxe := false
	var r rl.StepResult
	for i := 0; i < 10 && !craftedPickaxe; i++ {
		r = step(t, env, rlenv.ActionCraft)
		if r.Done {
			t.Fatalf("crafting the goal item ended a ChainMine episode (craft #%d)", i+1)
		}
		craftedPickaxe = agent.chainInv["minecraft:wooden_pickaxe"] >= 1
	}
	if !craftedPickaxe {
		t.Fatalf("never crafted the pickaxe: %v", agent.chainInv)
	}

	// Mining the buried block is what finishes the chain - with
	// SubgoalControlled set, this must pay the completion bonus without
	// ending the episode.
	r = step(t, env, rlenv.ActionMine)
	if r.Done {
		t.Fatalf("Done = true, want false (SubgoalControlled suppresses chain_mine's own completion)")
	}
	if r.Reward <= 0 {
		t.Fatalf("Reward = %v, want positive (the chain completion bonus still pays)", r.Reward)
	}
}
