package rlenv_test

import (
	"errors"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	mctesting "github.com/reallyoldfogie/mc-agent/testing"
)

// Tests for crediting a goto episode goal reached under any subgoal, at
// any point in a step (rlenv/goal_approach.go).

// A helper step that walks through the goto goal on its way somewhere else
// ends the episode as the goal's success, and the arrival counts as task
// reward. Found live 2026-12-31: a mine helper tunnelled straight through
// the goal column and 30 blocks past it, uncredited.
func TestGotoGoalPassedDuringAHelperStepEndsTheEpisode(t *testing.T) {
	env, agent := gotoGoalEnv(t) // goal: (5,0,0)
	activateGoal(t, env, helperGoto)
	agent.mu.Lock()
	agent.moveVia = []models.V3{{X: 3, Y: 0, Z: 0}, {X: 5, Y: 0, Z: 0}, {X: 3, Y: 0, Z: 4}}
	agent.moveViaDwell = 60 * time.Millisecond
	agent.mu.Unlock()

	r := step(t, env, rlenv.ActionGoToTarget) // ends at the helper's (0,0,7)
	if !r.Done {
		t.Fatal("passing through the goto goal during a helper step didn't end the episode")
	}
	if got := env.DoneReason(); got != "goto" {
		t.Fatalf("DoneReason = %q, want goto", got)
	}
	if got := env.TaskReward(); got < 5 {
		t.Fatalf("TaskReward = %v, want the arrival bonus counted for the goal", got)
	}
	if got := env.SubgoalTermination(); got != "" {
		t.Fatalf("SubgoalTermination = %q on the episode's last step, want none", got)
	}
}

// A helper step that never comes near the goal doesn't end the episode.
func TestHelperStepAwayFromTheGotoGoalDoesNotEndTheEpisode(t *testing.T) {
	env, agent := gotoGoalEnv(t)
	activateGoal(t, env, helperGoto)
	agent.mu.Lock()
	agent.moveVia = []models.V3{{X: 0, Y: 0, Z: 3}}
	agent.moveViaDwell = 60 * time.Millisecond
	agent.mu.Unlock()

	if r := step(t, env, rlenv.ActionGoToTarget); r.Done {
		t.Fatalf("episode ended (%q) without reaching the goal", env.DoneReason())
	}
}

// Standing a few blocks under the goal (a tunnel or a hole dug into the
// goal cell) reaches it; further down doesn't.
func TestGotoGoalReachedFromUnderneath(t *testing.T) {
	for _, tc := range []struct {
		dy   float64
		want bool
	}{{-2, true}, {-3, true}, {-4, false}} {
		t.Run(fmt.Sprintf("dy=%v", tc.dy), func(t *testing.T) {
			env, _ := gotoGoalEnv(t)
			activateGoal(t, env, rlenv.TaskOverride{TargetOffset: [3]float64{5, tc.dy, 0}, SubgoalControlled: true})
			r := step(t, env, rlenv.ActionGoToTarget)
			if r.Done != tc.want {
				t.Fatalf("Done = %v (%q) at %v under the goal, want %v", r.Done, env.DoneReason(), -tc.dy, tc.want)
			}
		})
	}
}

// Flat (not subgoal-controlled) goto episodes keep the 3D end-of-step
// arrival check: passing under the target and stopping two blocks below
// it isn't arrival.
func TestFlatGotoKeepsTheEndOfStepArrivalCheck(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	env := newTestEnvironment(t, agent, testConfig())
	resetEnv(t, env)
	agent.mu.Lock()
	agent.moveVia = []models.V3{{X: 5, Y: -2, Z: 0}}
	agent.moveViaDwell = 60 * time.Millisecond
	agent.moveToErrFor = func(float64, float64, float64) error { return errors.New("blocked") }
	agent.mu.Unlock()
	if r := step(t, env, rlenv.ActionGoToTarget); r.Done && env.DoneReason() == "goto" {
		t.Fatal("flat goto credited arrival two blocks under its target")
	}
}

// A goto to the goal whose floor has been dug out retargets to a standable
// cell that still reaches the goal, without counting a step timeout, and
// arriving there ends the episode as the goal's success.
func TestUnreachableGotoGoalRetargetsInsteadOfTimingOut(t *testing.T) {
	registry := mctesting.NewSimpleBlockRegistry()
	world := mctesting.NewWorldBuilder(registry).
		FlatGroundDirect(-5, -5, 10, 5, -1, walkGroundStateID).
		Build()
	world.SetBlockRange(-5, -4, -5, 10, -2, 5, walkGroundStateID) // solid ground four deep
	agent := fakeWalkabilityAgent{fakeAgent: newFakeAgent(0, 0, 0), world: world, shapeMgr: mctesting.NewMockShapeManager()}
	cfg := testConfig()
	cfg.MaxConsecutiveStepTimeouts = 1
	cfg.TaskSelector = func(int, *rand.Rand) rlenv.TaskOverride {
		return rlenv.TaskOverride{TargetOffset: [3]float64{5, 0, 0}}
	}
	env := newWalkabilityTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	gx, gy, gz := env.GoToTargetForTest()

	// Dig the goal's floor out, two blocks deep: the bot can stand at
	// (gx, gy-2, gz) on the block below.
	world.SetBlock(gx, gy-1, gz, 0)
	world.SetBlock(gx, gy-2, gz, 0)
	agent.mu.Lock()
	agent.moveToErrFor = func(x, y, z float64) error {
		if x == gx && y == gy && z == gz {
			return fmt.Errorf("pathfinding failed: known destination: %w", models.ErrGoalUnreachable)
		}
		return nil
	}
	agent.mu.Unlock()

	goal, ok := env.GoalOverride()
	if !ok {
		t.Fatal("no goal")
	}
	activateGoal(t, env, goal)

	r := step(t, env, rlenv.ActionGoToTarget)
	if r.Done {
		t.Fatalf("first goto to the dug-out goal ended the episode (%q), want a retarget", env.DoneReason())
	}
	if x, y, z := env.GoToTargetForTest(); x != gx || y != gy-2 || z != gz {
		t.Fatalf("retargeted to (%v,%v,%v), want the hole's floor (%v,%v,%v)", x, y, z, gx, gy-2, gz)
	}
	r = step(t, env, rlenv.ActionGoToTarget)
	if !r.Done || env.DoneReason() != "goto" {
		t.Fatalf("goto into the hole: Done=%v reason=%q, want goto", r.Done, env.DoneReason())
	}
}

// With nothing standable near the goal the failure still counts as a step
// timeout, so a goal that can't be reached still ends the episode.
func TestUnreachableGotoGoalWithNoStandableCellStillTimesOut(t *testing.T) {
	registry := mctesting.NewSimpleBlockRegistry()
	world := mctesting.NewWorldBuilder(registry).
		FlatGroundDirect(-5, -5, 10, 5, -1, walkGroundStateID).
		Build()
	world.SetBlockRange(-5, -4, -5, 10, -2, 5, walkGroundStateID) // solid ground four deep
	agent := fakeWalkabilityAgent{fakeAgent: newFakeAgent(0, 0, 0), world: world, shapeMgr: mctesting.NewMockShapeManager()}
	cfg := testConfig()
	cfg.MaxConsecutiveStepTimeouts = 1
	cfg.TaskSelector = func(int, *rand.Rand) rlenv.TaskOverride {
		return rlenv.TaskOverride{TargetOffset: [3]float64{5, 0, 0}}
	}
	env := newWalkabilityTestEnvironment(t, agent, cfg)
	resetEnv(t, env)
	gx, gy, gz := env.GoToTargetForTest()

	// A deep shaft under the goal and its neighbours: nothing standable
	// within the vertical tolerance.
	world.SetBlockRange(gx-1, gy-8, gz-1, gx+1, gy-1, gz+1, 0)
	agent.mu.Lock()
	agent.moveToErrFor = func(float64, float64, float64) error {
		return fmt.Errorf("pathfinding failed: known destination: %w", models.ErrGoalUnreachable)
	}
	agent.mu.Unlock()

	goal, _ := env.GoalOverride()
	activateGoal(t, env, goal)
	r := step(t, env, rlenv.ActionGoToTarget)
	if !r.Done || env.DoneReason() != "step_timeout" {
		t.Fatalf("Done=%v reason=%q, want step_timeout", r.Done, env.DoneReason())
	}
}
