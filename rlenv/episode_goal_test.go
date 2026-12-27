package rlenv_test

import (
	"context"
	"math/rand"
	"testing"

	"github.com/reallyoldfogie/cRL-go/pkg/rl"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// Tests for the episode goal and the split reward
// (docs/plans/37-hierarchical-rl-task-autonomy.md M9, rlenv/episode_goal.go).

// Compile-time: Environment is a cRL-go rl.TaskRewarder.
var _ rl.TaskRewarder = (*rlenv.Environment)(nil)

// Goal block indices in the observation tail (episode_goal.go's order).
const (
	goalGotoIndex   = rlenv.TailObservationIndex + 0
	goalCraftIndex  = rlenv.TailObservationIndex + 4
	goalActiveIndex = rlenv.TailObservationIndex + 6
	goalDxIndex     = rlenv.TailObservationIndex + 7
	goalValidIndex  = rlenv.TailObservationIndex + 10
	goalItemIndex   = rlenv.TailObservationIndex + 11
)

// gotoGoalEnv is a hierarchical-style environment whose every episode's
// goal (Config.TaskSelector) is "go to +5 x".
func gotoGoalEnv(t *testing.T) (*rlenv.Environment, *fakeAgent) {
	t.Helper()
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.TaskSelector = func(int, *rand.Rand) rlenv.TaskOverride {
		return rlenv.TaskOverride{TargetOffset: [3]float64{5, 0, 0}}
	}
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	return env, agent
}

func activateGoal(t *testing.T, env *rlenv.Environment, o rlenv.TaskOverride) rl.Observation {
	t.Helper()
	obs, err := env.BeginSubgoalActivation(context.Background(), o)
	if err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
	return obs
}

var helperGoto = rlenv.TaskOverride{TargetOffset: [3]float64{0, 0, 7}, SubgoalControlled: true}

func TestTaskRewardIsTheStepRewardWithoutSubgoalControl(t *testing.T) {
	env := newTestEnvironment(t, newFakeAgent(0, 0, 0), testConfig())
	resetEnv(t, env)
	r := step(t, env, rlenv.ActionGoToTarget)
	if got := env.TaskReward(); got != r.Reward {
		t.Fatalf("TaskReward = %v, want the step reward %v", got, r.Reward)
	}
	if _, ok := env.GoalOverride(); ok {
		t.Fatal("GoalOverride ok without a TaskSelector")
	}
}

// A helper subgoal's arrival bonus pays the sub-policy (step reward) but
// not the meta-controller (TaskReward), and doesn't end the episode.
func TestHelperSubgoalBonusIsNotTaskReward(t *testing.T) {
	env, _ := gotoGoalEnv(t)
	activateGoal(t, env, helperGoto)
	r := step(t, env, rlenv.ActionGoToTarget)
	if r.Done {
		t.Fatal("a helper subgoal's arrival ended the episode")
	}
	if got := env.SubgoalTermination(); got != "goto" {
		t.Fatalf("SubgoalTermination = %q, want goto", got)
	}
	if r.Reward <= 0 {
		t.Fatalf("step reward %v, want the arrival bonus", r.Reward)
	}
	if got := env.TaskReward(); got >= 0 || got < -1 {
		t.Fatalf("TaskReward = %v, want only the (negative) time penalty of the %v step reward", got, r.Reward)
	}
}

// Activating the goal reuses Reset's target, pays the meta-controller the
// whole step reward, and its success ends the episode.
func TestGoalActivationEndsTheEpisodeAtResetsTarget(t *testing.T) {
	env, _ := gotoGoalEnv(t)
	resetX, resetY, resetZ := env.GoToTargetForTest()
	activateGoal(t, env, helperGoto)
	step(t, env, rlenv.ActionGoToTarget) // now at the helper's target

	goal, ok := env.GoalOverride()
	if !ok || !goal.EpisodeGoal || !goal.SubgoalControlled {
		t.Fatalf("GoalOverride = %+v, %v; want the goal with EpisodeGoal and SubgoalControlled", goal, ok)
	}
	activateGoal(t, env, goal)
	if x, y, z := env.GoToTargetForTest(); x != resetX || y != resetY || z != resetZ {
		t.Fatalf("goal activation target (%v,%v,%v), want Reset's (%v,%v,%v)", x, y, z, resetX, resetY, resetZ)
	}
	r := step(t, env, rlenv.ActionGoToTarget)
	if !r.Done {
		t.Fatal("reaching the goal didn't end the episode")
	}
	if got := env.DoneReason(); got != "goto" {
		t.Fatalf("DoneReason = %q, want goto", got)
	}
	if got := env.TaskReward(); got != r.Reward {
		t.Fatalf("TaskReward = %v, want the whole step reward %v", got, r.Reward)
	}
}

// The goal block shows the goal's Kind, whether the goal is active, and
// where its target is; flat episodes leave it at zero.
func TestGoalObservationBlock(t *testing.T) {
	env, _ := gotoGoalEnv(t)
	obs := activateGoal(t, env, helperGoto)
	v := obs.Values
	if len(v) != env.ObservationSize() {
		t.Fatalf("observation has %d features, ObservationSize %d", len(v), env.ObservationSize())
	}
	if v[goalGotoIndex] != 1 || v[goalCraftIndex] != 0 {
		t.Fatalf("goal Kind one-hot goto=%v craft=%v, want 1, 0", v[goalGotoIndex], v[goalCraftIndex])
	}
	if v[goalActiveIndex] != 0 {
		t.Fatal("goal-active flag set during a helper activation")
	}
	if v[goalValidIndex] != 1 || v[goalDxIndex] <= 0 {
		t.Fatalf("goal offset dx=%v valid=%v, want the +x goal ahead", v[goalDxIndex], v[goalValidIndex])
	}

	goal, _ := env.GoalOverride()
	if v := activateGoal(t, env, goal).Values; v[goalActiveIndex] != 1 {
		t.Fatal("goal-active flag unset during the goal's activation")
	}

	flat := newTestEnvironment(t, newFakeAgent(0, 0, 0), testConfig())
	obs, err := flat.Reset(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for i := rlenv.TailObservationIndex; i < len(obs.Values); i++ {
		if obs.Values[i] != 0 {
			t.Fatalf("flat episode goal feature %d = %v, want 0", i, obs.Values[i])
		}
	}
}

// A craft goal shows its item's held count.
func TestGoalObservationCraftItemCount(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setCraftTarget("minecraft:stick", true, 8)
	cfg := testConfig()
	cfg.TaskSelector = func(int, *rand.Rand) rlenv.TaskOverride {
		return rlenv.TaskOverride{GoToTargetDisabled: true, CraftTargetItem: "minecraft:stick"}
	}
	env := newTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	v := activateGoal(t, env, helperGoto).Values
	if v[goalCraftIndex] != 1 || v[goalValidIndex] != 0 {
		t.Fatalf("craft goal: one-hot %v, target valid %v; want 1, 0", v[goalCraftIndex], v[goalValidIndex])
	}
	if want := float32(8) / 64; v[goalItemIndex] != want {
		t.Fatalf("goal item count feature %v, want %v", v[goalItemIndex], want)
	}
}
