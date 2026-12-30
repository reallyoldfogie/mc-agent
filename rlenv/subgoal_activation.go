package rlenv

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/reallyoldfogie/cRL-go/pkg/rl"
)

// This file holds the mid-episode subgoal machinery a hierarchical
// meta-controller drives under Config.SubgoalControlled
// (docs/plans/37-hierarchical-rl-task-autonomy.md, mc-rsi-trainer,
// untracked - its "Addendum (2026-12-24)" changes M1-M5):
//
//   - SubgoalTermination (M1): the side channel reporting that the
//     active subgoal's task just succeeded, without ending the episode.
//   - BeginSubgoalActivation (M3): what a genuinely new activation does -
//     apply the task, reset per-activation state, and resolve a goto
//     target from where the bot is now (or point it at features Reset
//     seeded for it, M4).
//   - seedSubgoals (M4): Reset-time seeding for every task in
//     Config.SubgoalSeedSelector, not just the base task.
//
// M2 (one-shot completions) and M5 (chain progress per episode) live in
// Step and chainState.advance respectively.

// errActivationBeforeReset is returned by BeginSubgoalActivation when no
// episode has started yet.
var errActivationBeforeReset = errors.New("rlenv: BeginSubgoalActivation called before Reset")

// subgoalSeedMinSeparation is how far apart (horizontally, in blocks)
// seedSubgoals keeps a subgoal's seeded goto target from the base task's
// target and from every other seeded target. seedChain clears
// chainSeedClearRadius around a point farSeedOffset from its target, so two
// seeded areas closer than twice that would overlap, plus a block of slack.
const subgoalSeedMinSeparation = 2*(chainSeedClearRadius+farSeedOffset) + 2

// subgoalSeed is where Reset seeded one task's world features.
type subgoalSeed struct {
	key     string
	x, y, z float64
}

// subgoalSeedKey identifies the task whose features a seed belongs to, by
// the fields that decide what seedFarTargets places.
func subgoalSeedKey(stage int, mineBlock, chainMineBlock, craftItem string) string {
	return fmt.Sprintf("%d|%s|%s|%s", stage, mineBlock, chainMineBlock, craftItem)
}

// currentSubgoalSeedKey is subgoalSeedKey for the task e.cfg currently
// holds.
func (e *Environment) currentSubgoalSeedKey() string {
	return subgoalSeedKey(e.cfg.ChainStage, e.cfg.MineTargetBlock, e.cfg.ChainMineTargetBlock, e.cfg.CraftTargetItem)
}

// recordSubgoalSeed records that the task e.cfg currently holds has its
// features seeded at goto target (x, y, z) this episode.
func (e *Environment) recordSubgoalSeed(x, y, z float64) {
	e.subgoalSeeds = append(e.subgoalSeeds, subgoalSeed{key: e.currentSubgoalSeedKey(), x: x, y: y, z: z})
}

// lookupSubgoalSeed returns the seeded goto target for the task e.cfg
// currently holds, if Reset seeded one this episode.
func (e *Environment) lookupSubgoalSeed() (x, y, z float64, ok bool) {
	key := e.currentSubgoalSeedKey()
	for _, s := range e.subgoalSeeds {
		if s.key == key {
			return s.x, s.y, s.z, true
		}
	}
	return 0, 0, 0, false
}

// seedSubgoals seeds world features for every Config.SubgoalSeedSelector
// task that seeds at its goal, relative to the reset position (x, y, z).
// Called by resetAttempt after the base task's target is resolved (so a
// seeded area can be kept clear of it) and before the base task's own
// Seeder (seedChain clears the inventory). e.cfg is restored to the base
// task afterwards. A task whose target can't be placed clear of the others
// is logged and skipped rather than failing the Reset: a missing tree only
// makes a later activation of that task uncompletable (the meta-
// controller's safety cap still re-decides), while failing Reset would
// cost the whole episode.
func (e *Environment) seedSubgoals(ctx context.Context, episodeIndex int, x, y, z float64) error {
	if e.cfg.SubgoalSeedSelector == nil {
		return nil
	}
	overrides := e.cfg.SubgoalSeedSelector(episodeIndex, e.rng)
	if len(overrides) == 0 {
		return nil
	}
	baseKey := e.currentSubgoalSeedKey()
	baseSeedsAtGoal := e.seedAtGoal() && e.cfg.Seeder != nil
	baseCfg := e.cfg
	defer func() { e.cfg = baseCfg }()

	for _, o := range overrides {
		e.cfg = baseCfg
		e.ApplyTaskOverride(o)
		if !e.seedAtGoal() {
			continue
		}
		key := e.currentSubgoalSeedKey()
		if baseSeedsAtGoal && key == baseKey {
			continue
		}
		if _, _, _, done := e.lookupSubgoalSeed(); done {
			continue
		}
		// Without Jitter every draw is identical, so one attempt is
		// definitive.
		attempts := 1
		if e.cfg.Jitter != ([3]float64{}) {
			attempts = maxJitterRetries + 1
		}
		tx, ty, tz, placed := 0.0, 0.0, 0.0, false
		for attempt := 0; attempt < attempts && !placed; attempt++ {
			var err error
			tx, ty, tz, err = e.resolveGoToTarget(ctx, x, y, z)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				log.Printf("rlenv: subgoal seed %q: resolving its target: %v", key, err)
				break
			}
			placed = e.subgoalSeedClear(tx, tz)
		}
		if !placed {
			log.Printf("rlenv: subgoal seed %q: no target clear of the base task and other seeds after %d attempt(s), skipping it this episode", key, attempts)
			continue
		}
		if err := e.seedFarTargetsAt(ctx, tx, ty, tz); err != nil {
			return fmt.Errorf("rlenv: subgoal seeding %q: %w", key, err)
		}
		e.recordSubgoalSeed(tx, ty, tz)
	}
	return nil
}

// subgoalSeedClear reports whether a candidate seeded goto target at
// (tx, tz) is at least subgoalSeedMinSeparation from the base task's
// target and from every target already seeded this episode.
func (e *Environment) subgoalSeedClear(tx, tz float64) bool {
	if distanceXZ(tx, tz, e.targetX, e.targetZ) < subgoalSeedMinSeparation {
		return false
	}
	for _, s := range e.subgoalSeeds {
		if distanceXZ(tx, tz, s.x, s.z) < subgoalSeedMinSeparation {
			return false
		}
	}
	return true
}

// resolveFlyTarget resolves the flight target relative to (x, y, z). The
// flight target is a fixed point, resolved once like targetX/Y/Z - no
// walkability/reachability retry loop applies (that machinery is
// ground-pathfinding-specific; an airborne glide target has no "walkable
// cell" to find). Jittered the same way TargetOffset is, from the same
// base, using the same Config.Jitter magnitudes - a second, independent
// jitter field was judged unnecessary for a first pass (docs/plans/
// RL_ACTION_SPACE_EXPANSION_II.md Phase 3).
func (e *Environment) resolveFlyTarget(x, y, z float64) {
	flyOffset := e.cfg.FlyTargetOffset
	for i := range flyOffset {
		flyOffset[i] = e.jitter(flyOffset[i], i)
	}
	e.flyTargetX = x + flyOffset[0]
	e.flyTargetY = y + flyOffset[1]
	e.flyTargetZ = z + flyOffset[2]
}

// refreshTaskTargets re-resolves every task's cached world target (mine
// block, bed, portal, vault, mobs, ...) for whatever task e.cfg holds.
// Shared by resetAttempt and BeginSubgoalActivation.
func (e *Environment) refreshTaskTargets(ctx context.Context) error {
	for _, refresh := range []func(context.Context) error{
		e.refreshMineTarget,
		e.refreshSleepTarget,
		e.refreshPortalTarget,
		e.refreshPortalFrameTarget,
		e.refreshVaultTarget,
		e.refreshTrialSpawnerTarget,
	} {
		if err := refresh(ctx); err != nil {
			return err
		}
	}
	e.refreshDimension()
	for _, refresh := range []func(context.Context) error{
		e.refreshMineBuriedExistence,
		e.refreshPickupTarget,
		e.refreshRideTarget,
		e.refreshCombatTarget,
		e.refreshAvoidTarget,
		e.refreshCreeperTarget,
		e.refreshSpearTarget,
		e.refreshMaceTarget,
		e.refreshFollowTarget,
	} {
		if err := refresh(ctx); err != nil {
			return err
		}
	}
	return nil
}

// baselineTaskCounters snapshots the counters and readiness flags Step
// diffs against to detect a task's success (craft/pickup/place/gunpowder
// counts, mounted/following, chain inventory, craft/equip readiness), so
// only what happens after this point counts. Shared by resetAttempt and
// BeginSubgoalActivation - for the latter, a craft made during an earlier
// activation must not count toward this one.
func (e *Environment) baselineTaskCounters(ctx context.Context) {
	e.craftCount = e.craftCountNow()
	e.craftGoalBaseline, e.craftGoalPaid = e.craftCount, 0
	e.pickupCount = e.pickupCountNow()
	e.placeCount = e.placeCountNow()
	e.gunpowderCount = e.gunpowderCountNow()
	e.mounted = e.agent.IsMounted()
	e.followed = e.agent.IsFollowing()
	e.refreshChain()
	e.craftReady = e.craftReadyNow(ctx)
	e.refreshCraftIngredientMemory(ctx)
	e.refreshPlaceIngredientMemory(ctx)
	e.equipReady = e.equipReadyNow()
}

// resetActivationState clears the state that belongs to one task attempt
// rather than to the whole episode. Shared by resetAttempt and
// BeginSubgoalActivation.
//
// reanchor (Reset) anchors the mine search at (x, y, z) and clears its
// explored quadrants and depth bonus. A subgoal activation keeps the
// episode's: anchoring at wherever the bot stood when the activation began
// moved the search waypoints and their target depth with the bot, so each
// re-activation of a buried-mining goal sent it another explore depth
// further down and up to an explore radius further out, past the cloned
// working area and its ore, and paid the quadrant and depth bonuses again
// for it. Found live 2026-12-28 (mc-rsi-trainer, hierarchical chain_mine).
func (e *Environment) resetActivationState(x, y, z float64, reanchor bool) {
	e.arrived = false
	e.mineKnownX, e.mineKnownY, e.mineKnownZ, e.mineEverSeen = 0, 0, 0, false
	e.mineKnownFromMemory = false
	e.mineKnownMemoryRejected = nil
	e.mineRememberedDirectUnreachable = nil
	e.mineRememberedCandidateExists = false
	e.mineTargetNameInUse = ""
	if reanchor {
		e.mineSearchAnchorX, e.mineSearchAnchorY, e.mineSearchAnchorZ = x, y, z
		e.exploredQuadrants = [4]bool{}
		e.buriedDepthBonusPaid = 0
		e.buriedDigBlocksPaid = 0
	}
	e.mineBuriedExists = false
	e.prevBlocksMinedCount = e.currentBlocksMinedCount()
}

// BeginSubgoalActivation starts a new subgoal activation mid-episode under
// Config.SubgoalControlled. Unlike ApplyTaskOverride (a pure field copy,
// which stays that way because resetAttempt calls it and because a
// same-subgoal continuation must change nothing), this sets the activation
// up the way Reset sets up an episode's task:
//
//  1. applies override (ApplyTaskOverride);
//  2. clears per-activation state (arrival, mine-target memory and search
//     anchor, explored quadrants, buried-dig bonuses, chain's final-stage
//     latch), anchored at the bot's current position. Chain milestone
//     flags persist for the whole episode (M5);
//  3. resolves the goto target: the features Reset seeded for this task
//     (Config.SubgoalSeedSelector) if there are any, otherwise a fresh
//     target from the current position through the same walkability
//     checks Reset uses;
//  4. re-resolves every task's cached world target and success-detection
//     baseline;
//  5. returns a fresh observation built under the new task, and
//     re-baselines Config.StuckTimeout against it.
//
// The returned observation replaces the one the caller got from the last
// Step, which was built under the previous task's config (its goto
// dx/dy/dz, goal-active flags and task features are the old subgoal's) -
// the new subgoal's first action must be chosen from this one
// (docs/plans/37 addendum, M8). StuckTimeout restarts from zero, so a new
// activation never inherits the previous one's idle count and times out
// before it has tried anything.
//
// Call it only for a genuinely new activation (the subgoal changed, or the
// previous activation terminated or hit the caller's safety cap), never on
// a continuation.
func (e *Environment) BeginSubgoalActivation(ctx context.Context, override TaskOverride) (rl.Observation, error) {
	if !e.episodeStarted {
		return rl.Observation{}, errActivationBeforeReset
	}
	e.ApplyTaskOverride(override)
	pos, yaw, pitch, ok := e.agent.GetPosition()
	if !ok {
		return rl.Observation{}, errPositionUnknown
	}
	x, y, z := pos.X, pos.Y, pos.Z

	e.resetActivationState(x, y, z, false)
	e.chainState.minedBuried = false
	e.lastSubgoalTermination = ""
	e.goal.active = override.EpisodeGoal && e.goal.have

	if e.goal.active && e.goal.targetKnown {
		// The goal keeps Reset's target (a goto goal is one fixed place;
		// a seeded goal's features are there).
		e.targetX, e.targetY, e.targetZ = e.goal.targetX, e.goal.targetY, e.goal.targetZ
	} else if sx, sy, sz, seeded := e.lookupSubgoalSeed(); seeded && e.seedAtGoal() {
		e.targetX, e.targetY, e.targetZ = sx, sy, sz
	} else {
		if e.seedAtGoal() {
			log.Printf("rlenv: subgoal activation %q seeds at its goal but Reset seeded nothing for it this episode (missing from Config.SubgoalSeedSelector?) - its features won't be there", e.currentSubgoalSeedKey())
		}
		tx, ty, tz, err := e.resolveGoToTarget(ctx, x, y, z)
		if err != nil {
			return rl.Observation{}, fmt.Errorf("rlenv: subgoal activation: %w", err)
		}
		e.targetX, e.targetY, e.targetZ = tx, ty, tz
	}
	e.resolveFlyTarget(x, y, z)

	if err := e.refreshTaskTargets(ctx); err != nil {
		return rl.Observation{}, fmt.Errorf("rlenv: subgoal activation: %w", err)
	}
	// Fill this activation's gaps (option (iv)) before the success
	// baselines below, so a granted item or placed block isn't counted as
	// progress.
	if e.cfg.SubgoalGapFill {
		if e.fillActivationGaps(ctx) {
			if err := e.refreshMineTarget(ctx); err != nil {
				return rl.Observation{}, fmt.Errorf("rlenv: subgoal activation: %w", err)
			}
		}
	}
	e.prevAvoidPhi = avoidPhi(e.avoidDangerDistanceNow(x, y, z), avoidProfileFor(e.cfg.AvoidTargetMobType).SafeRadius)
	e.avoidStepsSurvived = 0
	e.baselineTaskCounters(ctx)
	e.markExploredQuadrant(x, y, z)

	// Baseline distance shaping against the new target last, after
	// refreshTaskTargets: currentGoToTarget can depend on the refreshed
	// mine/buried state.
	goalX, goalY, goalZ := e.currentGoToTarget()
	e.prevDistance = distance3(x, y, z, goalX, goalY, goalZ)
	e.prevGoToTargetX, e.prevGoToTargetY, e.prevGoToTargetZ = goalX, goalY, goalZ

	health, food, saturation, healthKnown := e.agent.Health()
	obs := e.observeNow(ctx, x, y, z, yaw, pitch, goalX, goalY, goalZ, health, food, saturation, healthKnown)
	e.lastObsValues = append(e.lastObsValues[:0], obs.Values...)
	e.stepsWithoutObservationChange = 0
	return obs, nil
}

// SubgoalTermination reports the reason ("goto", "mine", "craft",
// "chain") the active subgoal's task succeeded on the most recent Step
// under Config.SubgoalControlled, or "" if it didn't. Always "" on a Step
// that returned Done=true (the episode boundary already ends the
// activation) and after Reset/BeginSubgoalActivation until a later Step
// terminates one. Implements cRL-go's rl.SubgoalTerminator - a side
// channel like DoneReason, because rl.StepResult has no Info map.
func (e *Environment) SubgoalTermination() string {
	return e.lastSubgoalTermination
}

// Environment reports subgoal termination through cRL-go's optional
// rl.SubgoalTerminator side channel.
var _ rl.SubgoalTerminator = (*Environment)(nil)
