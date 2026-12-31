package rlenv_test

import (
	"math/rand"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// Tests for the inventory-based mine check (minedRememberedThisStep) next to
// the position-based one, found live 2026-12-31: a self-dropping block (sand,
// gravel, dirt) collected the same step it broke paid the mine bonus twice and
// ended the episode as "mineremembered", which the trainer scores as a failure.

// sandMineEnv is a flat mine-sand episode with CollectDrops. inventoryRises
// makes InventoryCount("minecraft:sand") go up the step the block breaks, as
// a real pickup does; chaseFails makes CollectNearbyItems report nothing.
func sandMineEnv(t *testing.T, inventoryRises, chaseFails bool) (*rlenv.Environment, *fakeAgent) {
	t.Helper()
	agent := newFakeAgent(0, 0, 0)
	agent.setMineBlock("minecraft:sand", 1, 0, 0)
	agent.collectNearbyItemsFail = chaseFails
	if inventoryRises {
		agent.silentPickupItem = "minecraft:sand"
		agent.silentPickupCount = 1
	}
	cfg := testConfig()
	cfg.GoToTargetDisabled = true
	cfg.MineTargetBlock = "minecraft:sand"
	cfg.CollectDrops = true
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	return env, agent
}

func TestSelfDroppingMinePaysTheBonusOnce(t *testing.T) {
	plain, _ := sandMineEnv(t, false, false)
	want := step(t, plain, rlenv.ActionMine)
	if !want.Done || plain.DoneReason() != "mine" {
		t.Fatalf("baseline: Done %v, DoneReason %q; want true, mine", want.Done, plain.DoneReason())
	}

	env, _ := sandMineEnv(t, true, false)
	got := step(t, env, rlenv.ActionMine)
	if !got.Done {
		t.Fatal("Done = false, want true (the sand was mined and kept)")
	}
	if r := env.DoneReason(); r != "mine" {
		t.Fatalf("DoneReason = %q, want mine (the position-based check already credited this block)", r)
	}
	if got.Reward != want.Reward {
		t.Fatalf("reward %v with the drop picked up the same step, want %v (one mine bonus, not two)", got.Reward, want.Reward)
	}
}

// subgoalMineEnv is a hierarchical episode whose goal is goalOverride, with
// the agent set up so ActionMineRemembered gains one sand.
// When the drop chase finds nothing but the sand arrived anyway, only the
// inventory check credits it; the target block was broken, so it is a mine.
func TestSelfDroppingMineCreditedByInventoryIsAMine(t *testing.T) {
	plain, _ := sandMineEnv(t, false, false)
	want := step(t, plain, rlenv.ActionMine)

	env, _ := sandMineEnv(t, true, true)
	got := step(t, env, rlenv.ActionMine)
	if !got.Done {
		t.Fatal("Done = false, want true (the sand was mined and kept)")
	}
	if r := env.DoneReason(); r != "mine" {
		t.Fatalf("DoneReason = %q, want mine", r)
	}
	if got.Reward != want.Reward {
		t.Fatalf("reward %v, want %v (one mine bonus)", got.Reward, want.Reward)
	}
}

func subgoalMineEnv(t *testing.T, goal rlenv.TaskOverride) (*rlenv.Environment, *fakeAgent) {
	t.Helper()
	agent := newFakeAgent(0, 0, 0)
	agent.setMineBlockHidden(true)
	agent.setMineRemembered("minecraft:sand", true)
	cfg := testConfig()
	cfg.TaskSelector = func(int, *rand.Rand) rlenv.TaskOverride { return goal }
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	return env, agent
}

var mineSandGoal = rlenv.TaskOverride{GoToTargetDisabled: true, MineTargetBlock: "minecraft:sand"}

// The goal's own mine, gained through the inventory check, ends the episode
// as "mine" - a success to the trainer.
func TestMineRememberedGoalEndsTheEpisodeAsMine(t *testing.T) {
	env, _ := subgoalMineEnv(t, mineSandGoal)
	goal, ok := env.GoalOverride()
	if !ok {
		t.Fatal("GoalOverride ok = false")
	}
	activateGoal(t, env, goal)
	r := step(t, env, rlenv.ActionMineRemembered)
	if !r.Done {
		t.Fatal("Done = false, want true (the goal's sand was mined)")
	}
	if got := env.DoneReason(); got != "mine" {
		t.Fatalf("DoneReason = %q, want mine", got)
	}
	if r.Reward <= 0 {
		t.Fatalf("Reward = %v, want the mine bonus", r.Reward)
	}
}

// A helper mine subgoal inside a goto episode ends only the subgoal.
func TestMineRememberedHelperDoesNotEndTheEpisode(t *testing.T) {
	env, _ := subgoalMineEnv(t, rlenv.TaskOverride{TargetOffset: [3]float64{5, 0, 0}})
	activateGoal(t, env, rlenv.TaskOverride{GoToTargetDisabled: true, MineTargetBlock: "minecraft:sand", SubgoalControlled: true})
	r := step(t, env, rlenv.ActionMineRemembered)
	if r.Done {
		t.Fatalf("a helper mine ended the goto episode (DoneReason %q)", env.DoneReason())
	}
	if got := env.SubgoalTermination(); got != "mine" {
		t.Fatalf("SubgoalTermination = %q, want mine", got)
	}
	if r.Reward <= 0 {
		t.Fatalf("step reward %v, want the helper's mine bonus", r.Reward)
	}
	if got := env.TaskReward(); got >= r.Reward {
		t.Fatalf("TaskReward = %v, want less than the step reward %v (a helper's bonus isn't task reward)", got, r.Reward)
	}
}
