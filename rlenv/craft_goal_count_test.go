package rlenv_test

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// Config.CraftGoalCount (added 2026-12-28): a crafting task can ask for
// several of its item, and a buried-mining search keeps the episode's
// anchor across subgoal activations.

// newChainEnvWithCount is newChainEnv asking for count goal items.
func newChainEnvWithCount(t *testing.T, stage int, goal string, count int) (*fakeAgent, *rlenv.Environment) {
	t.Helper()
	agent := newFakeAgent(0, -60, 0)
	agent.chainInv = map[string]int{}
	agent.chainBlocks = map[[3]int]string{}
	cfg := testConfig()
	cfg.TargetOffset = [3]float64{12, 0, 0}
	cfg.ArrivalThreshold = 1.5
	cfg.MineTargetBlock = "minecraft:oak_log"
	cfg.MineSearchRadius = 8
	cfg.CraftTargetItem = goal
	cfg.CraftGoalCount = count
	cfg.ChainStage = stage
	cfg.CollectDrops = true
	cfg.SeedAtGoal = true
	cfg.Seeder = rlenv.DefaultEpisodeSeeder
	return agent, newTestEnvironment(t, agent, cfg)
}

func TestChainTreeGrowsWithTheGoalCountInReachableColumns(t *testing.T) {
	const pickaxe = "minecraft:wooden_pickaxe"
	if got := rlenv.ChainTreeHeight(rlenv.ChainMine, pickaxe); got != 4 {
		t.Fatalf("one pickaxe: tree of %d logs, want 4 (unchanged)", got)
	}
	if got, want := rlenv.ChainTreeLogs(rlenv.ChainMine, pickaxe, 1), rlenv.ChainTreeHeight(rlenv.ChainMine, pickaxe); got != want {
		t.Fatalf("ChainTreeLogs(count 1) = %d, want ChainTreeHeight's %d", got, want)
	}
	// Five pickaxes: 4 (table) + 15 + 6 (12 sticks) = 25 planks = 7 logs, plus a spare.
	if got := rlenv.ChainTreeLogs(rlenv.ChainMine, pickaxe, 5); got != 8 {
		t.Fatalf("five pickaxes: tree of %d logs, want 8", got)
	}
	cols := rlenv.ChainTreeColumns(8)
	if len(cols) != 2 || cols[0] != 4 || cols[1] != 4 {
		t.Fatalf("ChainTreeColumns(8) = %v, want [4 4]", cols)
	}
	if cols := rlenv.ChainTreeColumns(9); len(cols) != 3 || cols[2] != 1 {
		t.Fatalf("ChainTreeColumns(9) = %v, want [4 4 1]", cols)
	}
}

func TestChainSeedsATreeForEveryGoalItem(t *testing.T) {
	agent, env := newChainEnvWithCount(t, rlenv.ChainMine, "minecraft:wooden_pickaxe", 5)
	resetEnv(t, env)
	columns := map[[2]int]int{}
	for _, c := range agent.seedBlockAtCalls {
		if c.name == "minecraft:oak_log" {
			columns[[2]int{c.x, c.z}]++
		}
	}
	if len(columns) != 2 {
		t.Fatalf("logs seeded in %d columns (%v), want 2", len(columns), columns)
	}
	for at, n := range columns {
		if n != 4 {
			t.Errorf("column %v has %d logs, want 4 (reachable from the ground)", at, n)
		}
	}
}

// Two bowls: the first one crafted is progress, only the second completes
// the chain.
func TestChainUseWithAGoalCountNeedsEveryItem(t *testing.T) {
	agent, env := newChainEnvWithCount(t, rlenv.ChainUse, "minecraft:bowl", 2)
	resetEnv(t, env)

	bowlsBefore := 0
	for i := 0; i < 60; i++ {
		var a = rlenv.ActionGoToTarget
		switch {
		case legal(env, rlenv.ActionCraft):
			a = rlenv.ActionCraft
		case legal(env, rlenv.ActionPlace):
			a = rlenv.ActionPlace
		case legal(env, rlenv.ActionMine):
			a = rlenv.ActionMine
		}
		r := step(t, env, a)
		bowls := agent.chainInv["minecraft:bowl"]
		if bowls > bowlsBefore && bowls < 2 {
			if r.Done {
				t.Fatalf("the first bowl ended the episode")
			}
			if r.Reward <= 0 || r.Reward >= 5 {
				t.Errorf("first bowl reward %v, want a small progress bonus", r.Reward)
			}
		}
		bowlsBefore = bowls
		if r.Done {
			if bowls != 2 {
				t.Fatalf("done holding %d bowls, want 2", bowls)
			}
			if r.Reward < 9 {
				t.Errorf("second bowl reward %v, want the completion bonus", r.Reward)
			}
			return
		}
	}
	t.Fatalf("never finished: inventory %v", agent.chainInv)
}

func TestCraftTaskWithAGoalCountSucceedsOnTheLastItem(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setCraftTarget("minecraft:stick", true, 0)
	cfg := testConfig()
	cfg.GoToTargetDisabled = true
	cfg.CraftTargetItem = "minecraft:stick"
	cfg.CraftGoalCount = 3
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	for i := 1; i <= 2; i++ {
		r := step(t, env, rlenv.ActionCraft)
		if r.Done {
			t.Fatalf("craft %d of 3 ended the episode", i)
		}
		if r.Reward <= 0 || r.Reward >= 5 {
			t.Errorf("craft %d of 3 reward %v, want a small progress bonus", i, r.Reward)
		}
	}
	r := step(t, env, rlenv.ActionCraft)
	if !r.Done || r.Reward < 9 {
		t.Fatalf("craft 3 of 3: done=%v reward=%v, want the craft bonus and done", r.Done, r.Reward)
	}
	if got := env.DoneReason(); got != "craft" {
		t.Errorf("DoneReason = %q, want craft", got)
	}
}

func TestCraftTaskGoalCountDefaultsToOne(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setCraftTarget("minecraft:stick", true, 0)
	cfg := testConfig()
	cfg.GoToTargetDisabled = true
	cfg.CraftTargetItem = "minecraft:stick"
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	if r := step(t, env, rlenv.ActionCraft); !r.Done {
		t.Fatal("one craft did not end a CraftGoalCount 0 episode")
	}
}

// A subgoal activation of a buried search keeps the episode's anchor, so
// its waypoints and target depth don't follow the bot down and outward.
func TestSubgoalActivationKeepsTheBuriedSearchAnchor(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setMineBlockHidden(true)
	cfg := buriedTestConfig()
	cfg.SubgoalControlled = true
	cfg.MineBuriedExploreDepth = 5
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	if x, y, z := env.MineSearchAnchorForTest(); x != 0 || y != 0 || z != 0 {
		t.Fatalf("anchor after Reset = (%v,%v,%v), want the reset position", x, y, z)
	}
	agent.setPosition(30, -6, 30)
	override := rlenv.TaskOverride{GoToTargetDisabled: true, MineTargetBlock: cfg.MineTargetBlock, MineTargetBuried: true, MineSearchRadius: cfg.MineSearchRadius, MineBuriedExploreDepth: 5, SubgoalControlled: true}
	if _, err := env.BeginSubgoalActivation(context.Background(), override); err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
	if x, y, z := env.MineSearchAnchorForTest(); x != 0 || y != 0 || z != 0 {
		t.Fatalf("anchor after a re-activation = (%v,%v,%v), want the episode's (0,0,0)", x, y, z)
	}
	// The next episode anchors afresh.
	resetEnv(t, env)
	if x, y, z := env.MineSearchAnchorForTest(); x != 30 || y != -6 || z != 30 {
		t.Fatalf("anchor after the next Reset = (%v,%v,%v), want (30,-6,30)", x, y, z)
	}
}

func TestBuriedSearchWaypointsStayInsideTheClonedArea(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := buriedTestConfig()
	cfg.MineBuriedExploreRadius = 80
	env := newTestEnvironment(t, agent, cfg)
	if got := env.BuriedExploreRadiusForTest(); got != 40 {
		t.Fatalf("no clone area: %v, want 40 (half the explore radius)", got)
	}
	cfg.CloneAreaFrom = &[3]float64{0, -1, 5000}
	cfg.CloneAreaRadius = 20
	env = newTestEnvironment(t, agent, cfg)
	if got := env.BuriedExploreRadiusForTest(); got != 16 {
		t.Fatalf("clone radius 20: %v, want 16 (4 inside the edge)", got)
	}
	cfg.CloneAreaRadius = 64
	env = newTestEnvironment(t, agent, cfg)
	if got := env.BuriedExploreRadiusForTest(); got != 40 {
		t.Fatalf("clone radius 64: %v, want 40 (already inside)", got)
	}
}
