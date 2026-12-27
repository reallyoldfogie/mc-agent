package rlenv

// The episode goal (docs/plans/37-hierarchical-rl-task-autonomy.md M9,
// mc-rsi-trainer, untracked).
//
// Under subgoal control, each activation applies its own TaskOverride, so
// the task Reset drew for the episode (Config.TaskSelector's override)
// used to be forgotten at the first activation. The meta-controller was
// paid every subgoal's bonus and learned to farm the quickest one: found
// live 2026-12-27, a 1-3 step goto re-picked about 44 times an episode
// made up most of the return.
//
// The episode goal keeps that task for the whole episode:
//   - Reset records the TaskSelector override as the goal.
//   - An activation whose override has EpisodeGoal set pursues the goal:
//     it reuses Reset's target, and its task's success ends the episode
//     (done reason "goto", "mine", "craft" or "chain", as a flat episode).
//   - TaskReward (cRL-go's rl.TaskRewarder) is the share of each step's
//     reward that counts toward the goal: the whole reward while the goal
//     is active, and only the time, damage and death terms while a helper
//     subgoal is. The meta-controller is trained on it; sub-policies keep
//     the full reward.
//   - The observation tail carries a goal block (goalObservation) so the
//     meta-controller can see what the episode is for.
//
// With no TaskSelector there is no goal, and with SubgoalControlled unset
// TaskReward is exactly the step reward, so flat training is unchanged.

import "math"

// episodeGoal is Environment's record of the episode goal.
type episodeGoal struct {
	// override is the TaskSelector override Reset applied; have is false
	// when there was none.
	override TaskOverride
	have     bool
	// active is true while the applied task is the goal itself: from
	// Reset until the first activation, then for activations whose
	// override has EpisodeGoal set.
	active bool
	// target is Reset's resolved goto target, reused by goal
	// activations so a goto goal stays one fixed place.
	targetX, targetY, targetZ float64
	targetKnown               bool
	// lastTaskReward is TaskReward's value for the most recent Step.
	lastTaskReward float32
}

// Goal Kinds, the goal block's one-hot order. Append only: indices are
// observation features.
const (
	goalKindGoto = iota
	goalKindMine
	goalKindMineBuried
	goalKindMineFar
	goalKindCraft
	goalKindChain
	numGoalKinds
)

// goalObservationSize is the goal block's width: the Kind one-hot, the
// goal-active flag, the goal target's offset (x, y, z, valid) and the
// goal item's held count.
const goalObservationSize = numGoalKinds + 1 + 4 + 1

// goalItemCountScale normalizes the goal item's held count (a full stack).
const goalItemCountScale = 64

// goalKind classifies a TaskOverride into the goal block's Kinds. ok is
// false for a Kind the block doesn't cover yet (it is then all zeros).
func goalKind(o TaskOverride) (kind int, ok bool) {
	switch {
	case o.ChainStage > 0:
		return goalKindChain, true
	case o.CraftTargetItem != "":
		return goalKindCraft, true
	case o.MineTargetBlock != "" && o.MineTargetBuried:
		return goalKindMineBuried, true
	case o.MineTargetBlock != "" && !o.GoToTargetDisabled:
		return goalKindMineFar, true
	case o.MineTargetBlock != "":
		return goalKindMine, true
	case !o.GoToTargetDisabled:
		return goalKindGoto, true
	}
	return 0, false
}

// recordEpisodeGoal starts a new episode's goal from Reset's override.
func (e *Environment) recordEpisodeGoal(override TaskOverride, have bool) {
	e.goal = episodeGoal{override: override, have: have, active: true}
}

// recordGoalTarget keeps Reset's resolved goto target for the goal.
func (e *Environment) recordGoalTarget() {
	e.goal.targetX, e.goal.targetY, e.goal.targetZ = e.targetX, e.targetY, e.targetZ
	e.goal.targetKnown = true
}

// goalPursued reports whether the applied task is the episode goal under
// subgoal control: its success ends the episode.
func (e *Environment) goalPursued() bool {
	return e.cfg.SubgoalControlled && e.goal.have && e.goal.active
}

// helperActive reports whether a subgoal other than the goal is active:
// its bonuses and shaping don't count toward TaskReward.
func (e *Environment) helperActive() bool {
	return e.cfg.SubgoalControlled && e.goal.have && !e.goal.active
}

// TaskReward implements cRL-go's rl.TaskRewarder: the share of the most
// recent Step's reward that counts toward the episode goal. See this
// file's header comment.
func (e *Environment) TaskReward() float32 {
	return e.goal.lastTaskReward
}

// GoalOverride returns the episode goal as an activation override
// (SubgoalControlled and EpisodeGoal set), for a meta-controller
// activating the subgoal the goal belongs to. ok is false before Reset or
// when the episode has no goal (no Config.TaskSelector).
func (e *Environment) GoalOverride() (TaskOverride, bool) {
	if !e.goal.have {
		return TaskOverride{}, false
	}
	o := e.goal.override
	o.SubgoalControlled = true
	o.EpisodeGoal = true
	return o, true
}

// goalObservation is the goal block: all zeros unless the episode is
// subgoal-controlled with a goal, so flat runs see constant features.
func (e *Environment) goalObservation() []float32 {
	values := make([]float32, goalObservationSize)
	if !e.cfg.SubgoalControlled || !e.goal.have {
		return values
	}
	if kind, ok := goalKind(e.goal.override); ok {
		values[kind] = 1
	}
	if e.goal.active {
		values[numGoalKinds] = 1
	}
	if e.goal.targetKnown && !e.goal.override.GoToTargetDisabled {
		if pos, _, _, ok := e.agent.GetPosition(); ok {
			values[numGoalKinds+1] = goalOffsetFeature(e.goal.targetX - pos.X)
			values[numGoalKinds+2] = goalOffsetFeature(e.goal.targetY - pos.Y)
			values[numGoalKinds+3] = goalOffsetFeature(e.goal.targetZ - pos.Z)
			values[numGoalKinds+4] = 1
		}
	}
	if item := e.goal.override.CraftTargetItem; item != "" {
		values[numGoalKinds+5] = float32(e.agent.InventoryCount(item)) / goalItemCountScale
	}
	return values
}

// goalOffsetFeature scales a goal offset in blocks like the head's
// normalized distances (obsDistanceScale).
func goalOffsetFeature(blocks float64) float32 {
	if math.IsNaN(blocks) || math.IsInf(blocks, 0) {
		return 0
	}
	return float32(blocks / obsDistanceScale)
}
