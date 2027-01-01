package rlenv

import (
	"math"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
)

// Goal approach: crediting a goto episode goal the bot reaches while any
// subgoal is active, at any point during a step.
//
// Step's ordinary arrival check (ArrivalThreshold, 3D) runs only while the
// goto task itself is the applied subgoal, and only against the position
// the step ends at. Found live 2026-12-31 (mc-rsi-trainer, hierarchical
// goto): a mine helper activated at episode start tunnelled along the
// same diagonal as the goal, straight through the goal column and 30
// blocks past it, digging the goal's floor out on the way. The goal was
// never credited (a helper was active, and the helper's steps ended
// elsewhere), and when the goal was activated afterwards every goto
// failed instantly with models.ErrGoalUnreachable - five failures in the
// same second counted as step timeouts and ended the episode.
//
// So, for a goto episode goal under subgoal control:
//   - the bot's position is sampled while each step's action runs
//     (goalApproachSampleInterval), not only when it resolves;
//   - the goal is reached within ArrivalThreshold horizontally and
//     goalApproachVerticalTolerance vertically, so standing in a hole dug
//     into the goal cell, or in a tunnel under it, counts;
//   - reaching it ends the episode with done reason "goto" and pays the
//     arrival bonus as task reward, whichever subgoal was active;
//   - a goto to the goal whose target cell has become unstandable is
//     retargeted once to a standable cell that still counts as reaching
//     the goal, instead of counting toward MaxConsecutiveStepTimeouts.

// goalApproachVerticalTolerance is how far above or below the goal's
// target cell the bot may stand and still have reached it.
const goalApproachVerticalTolerance = 3.0

// goalApproachSampleInterval is how often awaitStep samples the bot's
// position while a step's action runs.
const goalApproachSampleInterval = 50 * time.Millisecond

// goalApproachTracking reports whether this episode's goal is a goto goal
// under subgoal control with a resolved target.
func (e *Environment) goalApproachTracking() bool {
	if !e.cfg.SubgoalControlled || !e.goal.have || !e.goal.targetKnown {
		return false
	}
	kind, ok := goalKind(e.goal.override)
	return ok && kind == goalKindGoto
}

// goalApproachReachedAt reports whether (x, y, z) reaches the goto goal's
// target: within ArrivalThreshold horizontally and
// goalApproachVerticalTolerance vertically.
func (e *Environment) goalApproachReachedAt(x, y, z float64) bool {
	return distanceXZ(x, z, e.goal.targetX, e.goal.targetZ) <= e.cfg.ArrivalThreshold &&
		math.Abs(y-e.goal.targetY) <= goalApproachVerticalTolerance
}

// noteGoalApproach records (x, y, z) if it reaches the goto goal.
func (e *Environment) noteGoalApproach(x, y, z float64) {
	if e.goalApproachTracking() && e.goalApproachReachedAt(x, y, z) {
		e.goalApproached.Store(true)
	}
}

// sampleGoalApproach samples the bot's position every
// goalApproachSampleInterval until stop is closed, recording whether any
// sample reached the goto goal. done is closed when it returns.
func (e *Environment) sampleGoalApproach(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(goalApproachSampleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if pos, _, _, ok := e.agent.GetPosition(); ok {
				e.noteGoalApproach(pos.X, pos.Y, pos.Z)
			}
		}
	}
}

// startGoalApproachSampling starts sampleGoalApproach for one step's
// action if the episode tracks a goto goal; the returned func stops it and
// waits for it to finish.
func (e *Environment) startGoalApproachSampling() (stop func()) {
	if !e.goalApproachTracking() {
		return func() {}
	}
	stopCh, doneCh := make(chan struct{}), make(chan struct{})
	go e.sampleGoalApproach(stopCh, doneCh)
	return func() {
		close(stopCh)
		<-doneCh
	}
}

// goalApproachRetarget, after a goto to the goal failed with
// models.ErrGoalUnreachable, moves the goto target to the nearest standable
// cell that still reaches the goal (goalApproachReachedAt): the goal
// column and its eight neighbours, nearest height first. Only the first
// failure against the goal's own target is retargeted; ok is false
// otherwise, or when the agent has no world access or nothing standable
// qualifies, and the failure then counts as a step timeout as before.
func (e *Environment) goalApproachRetarget() (x, y, z float64, ok bool) {
	if !e.goal.active || !e.goalApproachTracking() {
		return 0, 0, 0, false
	}
	if e.targetX != e.goal.targetX || e.targetY != e.goal.targetY || e.targetZ != e.goal.targetZ {
		return 0, 0, 0, false
	}
	walkAgent, isWalk := e.agent.(WalkabilityAgent)
	if !isWalk {
		return 0, 0, 0, false
	}
	world, shapeMgr := walkAgent.GetWorld(), walkAgent.BlockShapeManager()
	if world == nil || shapeMgr == nil {
		return 0, 0, 0, false
	}
	columns := append([][2]int{{0, 0}}, ringOffsets(1)...)
	for d := 0; d <= int(goalApproachVerticalTolerance); d++ {
		for _, dy := range [2]int{-d, d} {
			for _, c := range columns {
				if d == 0 && dy > 0 {
					continue // dy 0 is covered once, by -0
				}
				if d == 0 && c == [2]int{0, 0} {
					continue // the cell that just failed
				}
				cx, cy, cz := e.goal.targetX+float64(c[0]), e.goal.targetY+float64(dy), e.goal.targetZ+float64(c[1])
				if !e.goalApproachReachedAt(cx, cy, cz) {
					continue
				}
				if models.IsWalkablePosition(world, shapeMgr, models.V3{X: cx, Y: cy, Z: cz}) {
					return cx, cy, cz, true
				}
			}
		}
	}
	return 0, 0, 0, false
}

// resetGoalApproach clears the latch for a new episode.
func (e *Environment) resetGoalApproach() {
	e.goalApproached.Store(false)
}
