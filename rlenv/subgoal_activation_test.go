package rlenv_test

import (
	"context"
	"math"
	"math/rand"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// Tests for docs/plans/37-hierarchical-rl-task-autonomy.md's addendum
// changes M1-M4 (mc-rsi-trainer, untracked): SubgoalTermination,
// one-shot goto arrival, BeginSubgoalActivation, and
// Config.SubgoalSeedSelector. M5's chain latch is covered by
// TestChainStateFinalLatchIsPerActivation (chain_test.go).

func resetEnv(t *testing.T, env *rlenv.Environment) {
	t.Helper()
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
}

func TestSubgoalTerminationGotoIsOneShotPerActivation(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig() // TargetOffset={5,0,0}
	cfg.SubgoalControlled = true
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	if got := env.SubgoalTermination(); got != "" {
		t.Fatalf("after Reset: SubgoalTermination = %q, want \"\"", got)
	}

	first := step(t, env, rlenv.ActionGoToTarget)
	if got := env.SubgoalTermination(); got != "goto" {
		t.Fatalf("arriving step: SubgoalTermination = %q, want \"goto\"", got)
	}
	for i := 0; i < 3; i++ {
		r := step(t, env, rlenv.ActionGoToTarget)
		if got := env.SubgoalTermination(); got != "" {
			t.Fatalf("step %d at the target: SubgoalTermination = %q, want \"\" (latched)", i+1, got)
		}
		if r.Reward >= first.Reward {
			t.Fatalf("step %d at the target: reward %v, want less than the arriving step's %v (arrival bonus must pay once)", i+1, r.Reward, first.Reward)
		}
		if r.Done {
			t.Fatalf("step %d at the target ended the episode", i+1)
		}
	}

	// A new activation re-arms the latch, with a target resolved from
	// where the bot now is.
	if _, err := env.BeginSubgoalActivation(context.Background(), rlenv.TaskOverride{TargetOffset: [3]float64{0, 0, 7}, SubgoalControlled: true}); err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
	step(t, env, rlenv.ActionGoToTarget)
	if got := env.SubgoalTermination(); got != "goto" {
		t.Fatalf("arriving at the new activation's target: SubgoalTermination = %q, want \"goto\"", got)
	}
}

func TestSubgoalTerminationMineAndCraft(t *testing.T) {
	t.Run("mine", func(t *testing.T) {
		agent := newFakeAgent(0, 0, 0)
		agent.setMineBlock("minecraft:stone", 5, 0, 0)
		cfg := testConfig()
		cfg.MineTargetBlock = "minecraft:stone"
		cfg.SubgoalControlled = true
		env := newTestEnvironment(t, agent, cfg)
		resetEnv(t, env)
		step(t, env, rlenv.ActionMine)
		if got := env.SubgoalTermination(); got != "mine" {
			t.Fatalf("SubgoalTermination = %q, want \"mine\"", got)
		}
	})
	t.Run("craft", func(t *testing.T) {
		agent := newFakeAgent(0, 0, 0)
		agent.setCraftTarget("minecraft:stick", true, 0)
		cfg := testConfig()
		cfg.CraftTargetItem = "minecraft:stick"
		cfg.SubgoalControlled = true
		env := newTestEnvironment(t, agent, cfg)
		resetEnv(t, env)
		step(t, env, rlenv.ActionCraft)
		if got := env.SubgoalTermination(); got != "craft" {
			t.Fatalf("SubgoalTermination = %q, want \"craft\"", got)
		}
	})
}

func TestSubgoalTerminationEmptyWithoutSubgoalControl(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	env := newTestEnvironment(t, agent, testConfig())
	resetEnv(t, env)
	r := step(t, env, rlenv.ActionGoToTarget)
	if !r.Done {
		t.Fatalf("Done = false, want true")
	}
	if got := env.SubgoalTermination(); got != "" {
		t.Fatalf("SubgoalTermination = %q on a Done step, want \"\"", got)
	}
}

func TestSubgoalTerminationNotReportedForCompositeArrival(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setMineBlock("minecraft:stone", 20, 0, 0)
	agent.setMineBlockHidden(true)
	cfg := testConfig()
	cfg.MineTargetBlock = "minecraft:stone"
	cfg.SubgoalControlled = true
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	step(t, env, rlenv.ActionGoToTarget)
	if got := env.SubgoalTermination(); got != "" {
		t.Fatalf("composite goto arrival: SubgoalTermination = %q, want \"\" (the mine is the task)", got)
	}
}

func TestBeginSubgoalActivationResolvesTargetFromCurrentPosition(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.SubgoalControlled = true
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	if x, _, _ := env.GoToTargetForTest(); x != 5 {
		t.Fatalf("Reset target x = %v, want 5", x)
	}

	agent.setPosition(20, 0, 0)
	override := rlenv.TaskOverride{TargetOffset: [3]float64{0, 0, 7}, SubgoalControlled: true}

	// Regression guard: ApplyTaskOverride stays a pure config copy.
	env.ApplyTaskOverride(override)
	if x, _, z := env.GoToTargetForTest(); x != 5 || z != 0 {
		t.Fatalf("ApplyTaskOverride moved the target to (%v,_,%v); it must not", x, z)
	}

	if _, err := env.BeginSubgoalActivation(context.Background(), override); err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
	if x, y, z := env.GoToTargetForTest(); x != 20 || y != 0 || z != 7 {
		t.Fatalf("activation target = (%v,%v,%v), want (20,0,7)", x, y, z)
	}
	// Distance shaping is re-baselined: stepping toward the new target
	// must not be scored against the old one. The arriving step pays the
	// arrival bonus and reports completion.
	step(t, env, rlenv.ActionGoToTarget)
	if got := env.SubgoalTermination(); got != "goto" {
		t.Fatalf("SubgoalTermination = %q, want \"goto\"", got)
	}
}

func TestBeginSubgoalActivationBeforeResetErrors(t *testing.T) {
	env := newTestEnvironment(t, newFakeAgent(0, 0, 0), testConfig())
	if _, err := env.BeginSubgoalActivation(context.Background(), rlenv.TaskOverride{}); err == nil {
		t.Fatal("BeginSubgoalActivation before Reset: want error, got nil")
	}
}

// chainSubgoalOverride is a chain_mine task whose features (the tree)
// are seeded at its goal.
func chainSubgoalOverride(offsetX float64) rlenv.TaskOverride {
	return rlenv.TaskOverride{
		TargetOffset:         [3]float64{offsetX, 0, 0},
		MineTargetBlock:      "minecraft:oak_log",
		MineSearchRadius:     8,
		CraftTargetItem:      "minecraft:wooden_pickaxe",
		ChainStage:           rlenv.ChainMine,
		ChainMineTargetBlock: "minecraft:coal_ore",
		CollectDrops:         true,
		SeedAtGoal:           true,
		SubgoalControlled:    true,
	}
}

func oakLogCalls(agent *fakeAgent) []farSeedCall {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	var out []farSeedCall
	for _, c := range agent.seedBlockAtCalls {
		if c.name == "minecraft:oak_log" {
			out = append(out, c)
		}
	}
	return out
}

func TestSubgoalSeedSelectorSeedsAtResetAndActivationTargetsIt(t *testing.T) {
	agent := newFakeAgent(0, -60, 0)
	agent.chainInv = map[string]int{}
	agent.chainBlocks = map[[3]int]string{}
	cfg := testConfig() // base task: plain goto, no Seeder
	cfg.SubgoalControlled = true
	cfg.SubgoalSeedSelector = func(int, *rand.Rand) []rlenv.TaskOverride {
		return []rlenv.TaskOverride{chainSubgoalOverride(30)}
	}
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)

	logs := oakLogCalls(agent)
	if want := rlenv.ChainTreeHeight(rlenv.ChainMine, "minecraft:wooden_pickaxe"); len(logs) != want {
		t.Fatalf("Reset seeded %d oak logs, want a %d-tall tree for the chain subgoal: %v", len(logs), want, logs)
	}
	// The base task is still plain goto: its target is unaffected.
	if x, _, _ := env.GoToTargetForTest(); x != 5 {
		t.Fatalf("base target x = %v, want 5 (seeding must restore the base task)", x)
	}

	// Activate chain_mine from somewhere else: it must target the tree
	// Reset seeded, not a fresh draw from the current position.
	agent.setPosition(10, -60, 0)
	if _, err := env.BeginSubgoalActivation(context.Background(), chainSubgoalOverride(30)); err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
	tx, _, tz := env.GoToTargetForTest()
	if int(math.Floor(tx))+2 != logs[0].x || int(math.Floor(tz)) != logs[0].z {
		t.Fatalf("activation target (%v,_,%v), want the seeded tree's goal (tree at x=%d z=%d)", tx, tz, logs[0].x, logs[0].z)
	}
	if n := len(oakLogCalls(agent)); n != len(logs) {
		t.Fatalf("activation seeded more logs (%d -> %d); seeding is Reset-only", len(logs), n)
	}
}

func TestSubgoalSeedSelectorSkipsTheBaseTask(t *testing.T) {
	agent := newFakeAgent(0, -60, 0)
	agent.chainInv = map[string]int{}
	agent.chainBlocks = map[[3]int]string{}
	cfg := testConfig()
	base := chainSubgoalOverride(12)
	cfg.TargetOffset = base.TargetOffset
	cfg.ArrivalThreshold = 1.5
	cfg.MineTargetBlock = base.MineTargetBlock
	cfg.MineSearchRadius = base.MineSearchRadius
	cfg.CraftTargetItem = base.CraftTargetItem
	cfg.ChainStage = base.ChainStage
	cfg.ChainMineTargetBlock = base.ChainMineTargetBlock
	cfg.CollectDrops = true
	cfg.SeedAtGoal = true
	cfg.Seeder = rlenv.DefaultEpisodeSeeder
	cfg.SubgoalControlled = true
	cfg.SubgoalSeedSelector = func(int, *rand.Rand) []rlenv.TaskOverride {
		return []rlenv.TaskOverride{chainSubgoalOverride(40)}
	}
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)

	if got, want := len(oakLogCalls(agent)), rlenv.ChainTreeHeight(rlenv.ChainMine, "minecraft:wooden_pickaxe"); got != want {
		t.Fatalf("seeded %d oak logs, want exactly one tree (%d): the base task's own seeding covers the matching subgoal", got, want)
	}
}

func TestSubgoalSeedSelectorKeepsSeedsApart(t *testing.T) {
	agent := newFakeAgent(0, -60, 0)
	agent.chainInv = map[string]int{}
	agent.chainBlocks = map[[3]int]string{}
	cfg := testConfig() // base goto target at x=5
	cfg.SubgoalControlled = true
	cfg.SubgoalSeedSelector = func(int, *rand.Rand) []rlenv.TaskOverride {
		return []rlenv.TaskOverride{chainSubgoalOverride(8)} // 3 blocks from the base target
	}
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	if n := len(oakLogCalls(agent)); n != 0 {
		t.Fatalf("seeded %d oak logs on top of the base task's target area, want the seed skipped", n)
	}
}

// TestBeginSubgoalActivationReturnsFreshObservation covers M8: the
// observation returned on activation is built under the new task (its
// goto dx/dy/dz point at the new target, its goal flags are the new
// task's), not the stale one the last Step returned.
func TestBeginSubgoalActivationReturnsFreshObservation(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig() // plain goto, TargetOffset={5,0,0}, not normalized
	cfg.SubgoalControlled = true
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	stale := step(t, env, rlenv.ActionGoToTarget).Observation // arrived at (5,0,0)

	agent.setPosition(20, 0, 0)
	agent.setMineBlock("minecraft:stone", 22, 0, 0)
	obs, err := env.BeginSubgoalActivation(context.Background(), rlenv.TaskOverride{
		TargetOffset:      [3]float64{0, 0, 7},
		MineTargetBlock:   "minecraft:stone",
		SubgoalControlled: true,
	})
	if err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
	if len(obs.Values) != len(stale.Values) {
		t.Fatalf("observation length %d, want %d", len(obs.Values), len(stale.Values))
	}
	if dx, dy, dz := obs.Values[0], obs.Values[1], obs.Values[2]; dx != 0 || dy != 0 || dz != 7 {
		t.Fatalf("goto dx/dy/dz = (%v,%v,%v), want (0,0,7) toward the new target", dx, dy, dz)
	}
	const goalMineActive = 15
	if stale.Values[goalMineActive] != 0 || obs.Values[goalMineActive] != 1 {
		t.Fatalf("goalMineActive: stale %v fresh %v, want 0 then 1", stale.Values[goalMineActive], obs.Values[goalMineActive])
	}
}

// TestBeginSubgoalActivationResetsStuckTimeout covers M8's StuckTimeout
// re-baseline: a new activation must not inherit the previous one's
// idle count.
func TestBeginSubgoalActivationResetsStuckTimeout(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.SubgoalControlled = true
	cfg.StuckTimeout = 100
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	step(t, env, rlenv.ActionGoToTarget) // arrive
	for i := 0; i < 4; i++ {
		step(t, env, rlenv.ActionGoToTarget) // standing still: identical observations
	}
	if n := env.StuckStepsForTest(); n == 0 {
		t.Fatalf("precondition: stuck count is 0 after standing still, want > 0")
	}
	if _, err := env.BeginSubgoalActivation(context.Background(), rlenv.TaskOverride{TargetOffset: [3]float64{0, 0, 7}, SubgoalControlled: true}); err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
	if n := env.StuckStepsForTest(); n != 0 {
		t.Fatalf("stuck count after activation = %d, want 0", n)
	}
}
