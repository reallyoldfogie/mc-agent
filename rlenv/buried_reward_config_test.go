package rlenv_test

import (
	"context"
	"math"
	"testing"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// digStepBonuses runs one buried episode that breaks digs[i] blocks before
// step i and returns each step's reward minus a no-dig step's reward, i.e.
// the dig bonus alone. A warm-up step first takes any one-off bonus (the
// anchor quadrant) out of the baseline.
func digStepBonuses(t *testing.T, cfg rlenv.Config, episodes ...[]int64) [][]float32 {
	t.Helper()
	inner := newFakeAgent(0, 0, 0)
	inner.setMineBlockHidden(true)
	agent := &fakeBlocksMinedAgent{fakeAgent: inner}
	env, err := rlenv.New(agent, actions.NewRegistry(), cfg)
	if err != nil {
		t.Fatalf("rlenv.New: %v", err)
	}
	step := func() float32 {
		t.Helper()
		result, err := env.Step(context.Background(), rlenv.ActionWait)
		if err != nil {
			t.Fatalf("Step: %v", err)
		}
		return result.Reward
	}
	var out [][]float32
	for _, digs := range episodes {
		if _, err := env.Reset(context.Background()); err != nil {
			t.Fatalf("Reset: %v", err)
		}
		step()
		base := step()
		var bonuses []float32
		for _, n := range digs {
			agent.mu.Lock()
			agent.count += n
			agent.mu.Unlock()
			bonuses = append(bonuses, step()-base)
		}
		out = append(out, bonuses)
	}
	return out
}

func assertBonuses(t *testing.T, what string, got, want []float32) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %d steps, want %d", what, len(got), len(want))
	}
	for i := range want {
		if math.Abs(float64(got[i]-want[i])) > 1e-4 {
			t.Fatalf("%s: step %d dig bonus = %v, want %v (all: %v)", what, i, got[i], want[i], got)
		}
	}
}

func TestBuriedDigBonusDefaultsToBuiltInRateUncapped(t *testing.T) {
	got := digStepBonuses(t, buriedTestConfig(), []int64{3, 100})
	assertBonuses(t, "default", got[0], []float32{4.5, 150})
}

func TestBuriedDigBonusUsesConfiguredRate(t *testing.T) {
	cfg := buriedTestConfig()
	cfg.BuriedDigBonus = 0.75
	got := digStepBonuses(t, cfg, []int64{4})
	assertBonuses(t, "rate 0.75", got[0], []float32{3})
}

// TestBuriedDigBonusCapStopsPayingPartWayThroughAStep confirms the cap is
// per episode, counted in blocks, and pays the part of a step's breaks
// that still fits under it.
func TestBuriedDigBonusCapStopsPayingPartWayThroughAStep(t *testing.T) {
	cfg := buriedTestConfig()
	cfg.BuriedDigBonus = 0.75
	cfg.BuriedDigBonusCap = 10
	got := digStepBonuses(t, cfg, []int64{6, 6, 6})
	assertBonuses(t, "cap 10", got[0], []float32{4.5, 3, 0})
}

func TestBuriedDigBonusCapRefillsAtReset(t *testing.T) {
	cfg := buriedTestConfig()
	cfg.BuriedDigBonusCap = 2
	got := digStepBonuses(t, cfg, []int64{5}, []int64{5})
	assertBonuses(t, "first episode", got[0], []float32{3})
	assertBonuses(t, "second episode", got[1], []float32{3})
}

// TestBuriedDigBonusCapSurvivesSubgoalActivation confirms re-activating a
// buried-mining subgoal mid-episode doesn't hand out a fresh cap.
func TestBuriedDigBonusCapSurvivesSubgoalActivation(t *testing.T) {
	inner := newFakeAgent(0, 0, 0)
	inner.setMineBlockHidden(true)
	agent := &fakeBlocksMinedAgent{fakeAgent: inner}
	cfg := buriedTestConfig()
	cfg.BuriedDigBonusCap = 2
	env, err := rlenv.New(agent, actions.NewRegistry(), cfg)
	if err != nil {
		t.Fatalf("rlenv.New: %v", err)
	}
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	step := func(dig int64) float32 {
		t.Helper()
		agent.mu.Lock()
		agent.count += dig
		agent.mu.Unlock()
		result, err := env.Step(context.Background(), rlenv.ActionWait)
		if err != nil {
			t.Fatalf("Step: %v", err)
		}
		return result.Reward
	}
	step(0)
	base := step(0)
	if got := step(5) - base; math.Abs(float64(got-3)) > 1e-4 {
		t.Fatalf("first dig bonus = %v, want 3 (2 blocks at 1.5)", got)
	}
	if _, err := env.BeginSubgoalActivation(context.Background(), rlenv.TaskOverride{MineTargetBlock: "minecraft:coal_ore", MineTargetBuried: true, GoToTargetDisabled: true, MineSearchRadius: 10}); err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
	if got := step(5) - base; got > 1e-4 {
		t.Fatalf("dig bonus after re-activation = %v, want 0 (cap already used this episode)", got)
	}
}

// buriedSuccessReward runs a buried episode whose target is broken on the
// second step (the dense-ore exact-break path) and returns that step's
// reward.
func buriedSuccessReward(t *testing.T, cfg rlenv.Config) float32 {
	t.Helper()
	inner := newFakeAgent(0, 0, 0)
	inner.setMineBlockHidden(true)
	agent := &fakeDenseOreAgent{fakeAgent: inner, exists: true}
	env, err := rlenv.New(agent, actions.NewRegistry(), cfg)
	if err != nil {
		t.Fatalf("rlenv.New: %v", err)
	}
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if _, err := env.Step(context.Background(), rlenv.ActionWait); err != nil {
		t.Fatalf("Step: %v", err)
	}
	agent.pending = []models.BrokenBlock{{X: 5, Y: 0, Z: 0, BlockName: "minecraft:coal_ore"}}
	result, err := env.Step(context.Background(), rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !result.Done {
		t.Fatalf("Done = false, want true (target broken)")
	}
	return result.Reward
}

func TestBuriedMineSuccessBonusReplacesMineBonus(t *testing.T) {
	def := buriedSuccessReward(t, buriedTestConfig())
	cfg := buriedTestConfig()
	cfg.BuriedMineSuccessBonus = 20
	got := buriedSuccessReward(t, cfg)
	if d := got - def; math.Abs(float64(d-10)) > 1e-4 {
		t.Fatalf("success reward with bonus 20 = %v, default = %v; difference %v, want 10", got, def, d)
	}
}

// mineRememberedReward mines a remembered target with ActionMineRemembered
// and returns that step's reward.
func mineRememberedReward(t *testing.T, cfg rlenv.Config) float32 {
	t.Helper()
	agent := newFakeAgent(0, 0, 0)
	agent.setMineBlockHidden(true)
	agent.setMineRemembered(cfg.MineTargetBlock, true)
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	result, err := env.Step(context.Background(), rlenv.ActionMineRemembered)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !result.Done {
		t.Fatalf("Done = false, want true (remembered block mined)")
	}
	return result.Reward
}

func TestBuriedMineSuccessBonusAppliesToMineRemembered(t *testing.T) {
	def := mineRememberedReward(t, buriedTestConfig())
	cfg := buriedTestConfig()
	cfg.BuriedMineSuccessBonus = 20
	got := mineRememberedReward(t, cfg)
	if d := got - def; math.Abs(float64(d-10)) > 1e-4 {
		t.Fatalf("mine_remembered reward with bonus 20 = %v, default = %v; difference %v, want 10", got, def, d)
	}
}

func TestBuriedMineSuccessBonusLeavesOrdinaryMineAlone(t *testing.T) {
	plain := testConfig()
	plain.MineTargetBlock = "minecraft:iron_ore"
	def := mineRememberedReward(t, plain)
	plain.BuriedMineSuccessBonus = 20
	if got := mineRememberedReward(t, plain); got != def {
		t.Fatalf("ordinary mine reward with BuriedMineSuccessBonus set = %v, want unchanged %v", got, def)
	}
}

func TestBuriedRewardSettingsRejectNegative(t *testing.T) {
	for name, mutate := range map[string]func(*rlenv.Config){
		"BuriedDigBonus":         func(c *rlenv.Config) { c.BuriedDigBonus = -1 },
		"BuriedDigBonusCap":      func(c *rlenv.Config) { c.BuriedDigBonusCap = -1 },
		"BuriedMineSuccessBonus": func(c *rlenv.Config) { c.BuriedMineSuccessBonus = -1 },
	} {
		cfg := buriedTestConfig()
		mutate(&cfg)
		if _, err := rlenv.New(newFakeAgent(0, 0, 0), actions.NewRegistry(), cfg); err == nil {
			t.Fatalf("%s = -1 accepted, want a validation error", name)
		}
	}
}
