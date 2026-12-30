package rlenv

import "math"

// Reward shaping constants. Named and documented per RL_POLICY_INTEGRATION_PLAN.md
// item 4 ("Reward function: mc-agent-specific... define reward as a
// function of state deltas"). Not configurable via Config: these are a
// property of *this* task (reach a target), not a generic knob — a
// different task type would define its own reward function entirely
// (see doc.go and pkg/hierarchical's precedent in cRL-go for why reward
// shaping lives with the environment, not a pluggable strategy object,
// until a second task type actually exists to justify one).
const (
	// distanceRewardScale converts blocks of progress toward the target
	// into reward per step: +1 reward per block closer, -1 per block
	// farther.
	distanceRewardScale float32 = 1.0
	// timePenalty is subtracted every step, independent of outcome, so an
	// episode that never reaches the target scores worse the longer it
	// takes (encourages efficiency, matches chatgpt-training.md's
	// suggested "time_cost" reward component).
	timePenalty float32 = 0.01
	// damagePenaltyScale converts health lost this step into reward: -1
	// per point of health lost.
	damagePenaltyScale float32 = 1.0
	// arrivalBonus is added once, the step the target is reached — except
	// during a buried-target search (Environment.buriedTargetActive()),
	// where Step pays it once per newly-explored quadrant instead (see
	// markExploredQuadrant's return value and its call site in Step) rather
	// than only the first-ever arrival: a bot that has already collected
	// this bonus by reaching quadrant 1 would otherwise have no reward
	// signal left to keep searching quadrants 2-4 once the ore isn't there.
	arrivalBonus float32 = 10.0
	// digProgressBonus is added per confirmed block break
	// (BlocksMinedCounter) during a buried-target search specifically —
	// found live (mc-rsi-trainer, 2026-10-27) that distance-shaping plus a
	// per-quadrant arrival bonus still rewards pure wandering toward a
	// goto point, with nothing distinguishing a bot that actually digs
	// through overburden from one that paces back and forth just inside
	// Config.ArrivalThreshold. Deliberately much smaller than
	// arrivalBonus/mineRewardBonus (10.0): it's meant to outweigh a few
	// steps' worth of timePenalty drag during a multi-second dig, not to
	// rival the bonuses for genuinely finishing the search or the task.
	// Tunable; revisit if live data shows it's mispriced either direction.
	// Raised from 0.5 (docs/plans/21-buried-mining-success.md): multi-block
	// dig must outweigh several steps of a non-trivial time penalty or the
	// policy learns to skip buried episodes entirely.
	// Config.BuriedDigBonus overrides the rate and Config.BuriedDigBonusCap
	// limits how many blocks an episode is paid for: uncapped, running out
	// the clock digging out-earned mining the target.
	digProgressBonus float32 = 1.5
	// depthProgressBonus is paid once per whole block of depth below the
	// mine-search anchor first reached during a buried unresolved search,
	// capped at buriedExploreDepth — encourages going underground without
	// rewarding infinite bedrock diving past the configured ore band.
	depthProgressBonus float32 = 1.0
	// mineRewardBonus is added once, the step Config.MineTargetBlock's
	// nearest visible instance is observed to change (see
	// Environment.Step's before/after BlockNameAt comparison) — same
	// magnitude as arrivalBonus, since both mark "this episode's task was
	// accomplished." Not gated on the dispatched action having been
	// ActionMine specifically, matching this file's existing philosophy of
	// judging outcomes from actual world-state deltas rather than from
	// which action was chosen (see TestStepReflectsExternalPositionChange
	// in environment_test.go for the movement-side precedent).
	mineRewardBonus float32 = 10.0
	// craftRewardBonus is added once, the step Config.CraftTargetItem's held
	// inventory count is observed to increase (see Environment.Step's
	// before/after InventoryCount comparison) — same magnitude as
	// arrivalBonus/mineRewardBonus, marking "this episode's task was
	// accomplished." Not gated on the dispatched action having been
	// ActionCraft specifically, matching mineRewardBonus's philosophy of
	// judging outcomes from actual world-state (here, inventory) deltas
	// rather than which action was chosen — see
	// docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 1d.
	craftRewardBonus float32 = 10.0
	// craftGoalProgressBonus is paid for each item of a Config.CraftGoalCount
	// above one crafted before the last; well under craftRewardBonus, so
	// stopping short never pays better than finishing.
	craftGoalProgressBonus float32 = 1.0
	// equipRewardBonus is added once, the step Config.EquipTargetItem is
	// observed to become equipped (see Environment.Step's before/after
	// IsEquipped comparison) — same magnitude as mineRewardBonus/
	// craftRewardBonus, marking "this episode's task was accomplished."
	// ActionUseItem deliberately has no reward component of its own — see
	// docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 1.
	equipRewardBonus float32 = 10.0
	// pickupRewardBonus is added once, the step Config.PickupTargetItem's
	// held inventory count is observed to increase (see Environment.Step's
	// before/after InventoryCount comparison) — same magnitude/philosophy
	// as craftRewardBonus, not mineRewardBonus: there's no position whose
	// content to diff (the item entity disappears entirely once collected),
	// so this is judged the same way craftRewardBonus is.
	pickupRewardBonus float32 = 10.0
	// flyRewardBonus is added once, the step the bot's horizontal (X/Z)
	// distance to Environment.flyTargetX/Z is observed to fall within
	// Config.FlyArrivalRadius — same magnitude as arrivalBonus, and the
	// same one-shot ("episode ends the instant it's true") shape, not a
	// transition check: unlike equip/pickup, which need "before vs after"
	// detection because the condition can stay true for many steps before
	// the episode notices, arrival ends the episode on the very first
	// step it's observed, so there's no later step to re-pay it on.
	flyRewardBonus float32 = 10.0
	// rideRewardBonus is added once, the step LiveAgent.IsMounted() is
	// observed to become true (see Environment.Step's before/after
	// comparison) — same magnitude/philosophy as equipRewardBonus: a
	// one-shot transition check, ending the episode immediately like
	// every other task bonus. Mounting alone (not riding anywhere) is a
	// complete, testable task for a first pass — see docs/plans/
	// RL_ACTION_SPACE_EXPANSION_II.md Phase 4's own note on why "ride
	// somewhere" is left as a future composite task, not built here.
	rideRewardBonus float32 = 10.0
	// combatRewardBonus is added once, the step Environment's resolved
	// combat target (the specific entity ID e.combatEntityID held at the
	// start of the step — see Step's own before/after
	// LiveAgent.GetEntityHealth comparison) is observed to die — either
	// no longer tracked at all, or tracked with health <= 0 (the server
	// doesn't guarantee a final 0-health update before removing a killed
	// entity, so either signal counts). Same magnitude/philosophy as
	// mineRewardBonus: a world-state-delta check, not "was ActionCombat
	// the dispatched action." The bot's own health loss/death from the
	// fight needs no special handling here — computeReward's
	// damagePenaltyScale/deathPenalty already apply generically to every
	// task, combat included (see Config.CombatTargetMobType's own doc
	// comment).
	combatRewardBonus float32 = 10.0
	// avoidFailurePenalty is added once, the step the bot's own health is
	// observed to drop while Config.AvoidTargetMobType was in range
	// (docs/plans/27-stealth-avoidance-task-kind.md gap 1, local to
	// mc-rsi-trainer and untracked) - symmetric in magnitude to
	// combatRewardBonus, combat's own inverse. An approximation, not
	// literal attacker-ID attribution: rlenv has no damage-source
	// plumbing today (see Step's own avoidFailureThisStep check). The
	// episode ends immediately on this event, same as every other task
	// bonus/penalty here.
	avoidFailurePenalty float32 = -10.0
	// avoidSurvivalBonus is added once, the step a pure-survival avoid
	// episode (Config.GoToTargetDisabled true alongside
	// Config.AvoidTargetMobType, per that field's own doc comment) has
	// survived Config.AvoidSurviveSteps steps without ever triggering
	// avoidFailurePenalty (docs/plans/27-stealth-avoidance-task-kind.md's
	// "Resolved design" section, local to mc-rsi-trainer and untracked) -
	// symmetric in magnitude to avoidFailurePenalty, this task's own
	// success/failure pair. The episode ends immediately on this event,
	// same as every other task bonus/penalty here.
	avoidSurvivalBonus float32 = 10.0
	// sneakWhileThreatenedBonus is added every step Environment.Step finds
	// IsSneaking() true while this episode's avoid-task Φ (avoidPhi,
	// below) is still less than 1 - i.e. genuinely still inside the
	// mob-type-specific danger zone avoidFailurePenalty/avoidSurvivalBonus
	// already judge survival against, not just "sneaking at some point
	// during an avoid episode." A small continuous trickle, not a one-shot
	// bonus like every other constant in this block: sized well under
	// digProgressBonus/depthProgressBonus (the next-smallest per-step
	// terms in this file) so holding the stance for a while adds up to
	// something noticeable without ever coming close to outweighing
	// avoidFailurePenalty/avoidSurvivalBonus's own, much larger, say on
	// the actual outcome. Exists because vanilla's own hostile-mob AI
	// genuinely has a reduced detection range against a sneaking player -
	// without this, sneaking had no reward signal anywhere even in the
	// one task where it's actually useful, so nothing ever taught the
	// policy to prefer it over any other always-legal, zero-cost action
	// (see sneakThrashPenalty below for the other half of that fix).
	sneakWhileThreatenedBonus float32 = 0.05
	// sneakThrashPenalty is subtracted every time IsSneaking() actually
	// changes value (Environment.Step's own prevSneaking comparison, not
	// merely a dispatch of ActionStartSneak/ActionStopSneak - a redundant
	// one that doesn't flip the real state costs nothing) within
	// sneakToggleCooldownSteps Steps of the previous such change -
	// unlike every other constant in this file, ungated by task: found
	// live, mc-rsi-trainer, 2026-12-23, these two always-legal, until-now
	// reward-free actions being dispatched 10+ times/second, roughly
	// uniformly across every curriculum task (no task-specific trigger
	// identified), with nothing in training to teach the policy to stop.
	// Sized small enough, same reasoning as sneakWhileThreatenedBonus's
	// own magnitude, that an occasional genuine back-to-back cycle (e.g.
	// a brief threat appearing and leaving quickly) costs only a little,
	// while many steps of rapid thrashing accumulate a real, consistent
	// cost - deliberately not a one-shot penalty, since a single flat
	// penalty regardless of how long the thrashing continues would give
	// the policy no reason to stop once it had already paid it once per
	// episode.
	sneakThrashPenalty float32 = -0.1
	// placeRewardBonus is added once, the step Config.PlaceTargetItem's
	// held inventory count is observed to decrease (placing consumes one
	// unit) during a standalone (non-chain) placement episode — same
	// magnitude/philosophy as craftRewardBonus, just the opposite
	// direction (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 2).
	placeRewardBonus float32 = 10.0
	// followRewardBonus is added once, the step CommandAgent.IsFollowing()
	// is observed to transition false->true — same magnitude/philosophy
	// as rideRewardBonus: a one-shot start-transition, not continuous
	// proximity-shaping. Following/manager.go's own control loop
	// (sprint/sneak distance thresholds, stuck recovery, continuous path
	// recalculation) is an open-ended background behavior with no
	// natural "done" state, structurally unlike every other task in this
	// package — rather than extending computeReward with a second,
	// independent distance-shaping stream for one task, this mirrors
	// ActionMount's own shape instead. Sustained "follow well" as a
	// richer, continuous reward is a legitimate future enhancement this
	// doesn't foreclose, just doesn't build speculatively (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_III.md item 4).
	followRewardBonus float32 = 10.0
	// creeperGunpowderRewardBonus is added once, the step
	// "minecraft:gunpowder"'s held inventory count is observed to
	// increase during a Config.CreeperGunpowderActive episode — same
	// magnitude/philosophy as craftRewardBonus/pickupRewardBonus. Faithful
	// to the real encounter's uncertain drop rate: a kill with no drop (a
	// valid, documented outcome of agent.KillCreeperForGunpowder) earns
	// nothing, matching how a real player farming creepers experiences it
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 5).
	creeperGunpowderRewardBonus float32 = 10.0
	// spearChargeRewardBonus is added once, the step Environment's
	// resolved spear-charge target (the specific entity ID
	// e.spearEntityID held at the start of the step) is observed to die —
	// same magnitude/philosophy as combatRewardBonus, a world-state-delta
	// check, not "was ActionSpearChargeWithApproach the dispatched
	// action" (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 6).
	spearChargeRewardBonus float32 = 10.0
	// maceSmashRewardBonus is added once, the step Environment's resolved
	// mace-smash target is observed to die — same magnitude/philosophy as
	// spearChargeRewardBonus/combatRewardBonus, a world-state-delta check
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 7).
	maceSmashRewardBonus float32 = 10.0
	// deathPenalty is added (as a negative) the step health is observed to
	// reach zero.
	deathPenalty float32 = -20.0
	// sleptThroughNightBonus is added once, the step the world's time of
	// day is observed to jump backward from within vanilla's own
	// sleep-allowed window (Environment.sleepWindowActive at the START of
	// the step - see refreshTimeOfDay/vanillaSleepWindowStart/End) to a
	// smaller value - the one way that can happen other than a full
	// natural day passing mid-step (steps are far shorter than a 24000-tick
	// day), so it's an unambiguous "slept through the night" signal, not a
	// guess. Avoid mob damage (goal 2 of docs/plans/SLEEP_ACTION_PLAN.md,
	// local/untracked) needs no reward term of its own: damagePenaltyScale
	// already penalizes health loss every step, so a policy using
	// ActionSleep to avoid Phantom/mob damage is rewarded by that penalty
	// simply not firing - judged from world-state deltas, not from which
	// action ran, same philosophy as mineRewardBonus/craftRewardBonus.
	// Same magnitude as those two: "this episode's task was accomplished."
	sleptThroughNightBonus float32 = 10.0
	// portalRewardBonus is added once, the step LiveAgent.GetDimension()'s
	// tracked dimension type/name is observed to change from what it was
	// at the start of the step — same magnitude/philosophy as
	// mineRewardBonus/craftRewardBonus/sleptThroughNightBonus: "this
	// episode's task was accomplished," judged from an actual world-state
	// delta rather than from whether ActionUsePortal specifically was
	// dispatched (a server-initiated transfer — e.g. a win-game credits
	// sequence completing on its own — counts exactly the same as one
	// this episode caused). Deliberately NOT gated on
	// Config.PortalSearchRadius > 0, mirroring sleptThroughNightBonus's
	// own lack of a Config gate exactly: without this, ActionUsePortal
	// has no training signal at all — it's legal whenever a portal is
	// visible, but nothing ever differentiates choosing it from choosing
	// ActionWait, so a policy has no gradient pushing it toward using one
	// at the right time (see action.go's own ActionReturnHome removal
	// for what an ungraded, always-available action costs: pure wasted
	// probability mass). Ends the episode on the same "world fundamentally
	// changed" reasoning flyRewardBonus/arrivalBonus already use for
	// their own one-shot conditions — a dimension transfer invalidates
	// this episode's own position-relative goals (GoToTarget's target,
	// any named-block/item search radius) the same way reaching a fly
	// target does.
	portalRewardBonus float32 = 10.0
	// lightPortalRewardBonus is added once, the step the frame
	// Environment started the step tracking (Environment.portalFrame) is
	// observed to ignite - its interior's block name changing at all
	// (mirrors mineRewardBonus's own "changed at all, not narrowly
	// 'became X'" reasoning) - judged from actual world state, not from
	// whether ActionLightPortal specifically was dispatched. Same
	// magnitude/philosophy as every other one-shot task-accomplished
	// bonus in this file. Unlike portalRewardBonus/sleptThroughNightBonus,
	// this one IS effectively gated by Config.LightPortalSearchRadius:
	// there's no frame to judge "did it ignite" against unless this
	// Environment is actually tracking one (see
	// Config.LightPortalSearchRadius's own doc comment).
	lightPortalRewardBonus float32 = 10.0

	// vaultRewardBonus is added once, the step the vault
	// Environment.refreshVaultTarget is tracking (e.vaultState) is
	// observed to transition from "inactive"/"active" into "unlocking"/
	// "ejecting" - judged from the vault's own blockstate property, not
	// from whether ActionUseVault specifically was dispatched (e.g.
	// another player's key also counts, same "judge from world-state
	// deltas" reasoning portalRewardBonus already uses). Same magnitude/
	// philosophy as every other one-shot task-accomplished bonus in this
	// file. Like lightPortalRewardBonus (and unlike portalRewardBonus/
	// sleptThroughNightBonus), this one IS effectively gated by
	// Config.UnlockVaultSearchRadius: there's no vault_state value to
	// compare against unless this Environment is actually tracking one
	// (see Config.UnlockVaultSearchRadius's own doc comment).
	// docs/plans/28-trial-chamber-readiness.md (local to mc-rsi-trainer,
	// untracked), gap 3.
	vaultRewardBonus float32 = 10.0

	// trialSpawnerClearRewardBonus is added once, the step the trial
	// spawner Environment.refreshTrialSpawnerTarget is tracking
	// (e.trialSpawnerState) is observed to transition into "cooldown" -
	// vanilla's own signal that every wave was spawned, every spawned
	// mob died, and the reward-ejection ritual fully played out
	// (TrialSpawnerState.java's own state machine). Deliberately
	// independent of combatRewardBonus, which already pays per kill
	// regardless of this field: this bonus is for finishing the whole
	// encounter, the way sleptThroughNightBonus rewards completing the
	// whole night, not just surviving one hit. Same magnitude/philosophy
	// as every other one-shot task-accomplished bonus in this file. Like
	// lightPortalRewardBonus/vaultRewardBonus (and unlike
	// portalRewardBonus/sleptThroughNightBonus), this one IS effectively
	// gated by Config.TrialSpawnerSearchRadius: there's no
	// trial_spawner_state value to compare against unless this
	// Environment is actually tracking one (see
	// Config.TrialSpawnerSearchRadius's own doc comment).
	// docs/plans/28-trial-chamber-readiness.md (local to mc-rsi-trainer,
	// untracked), gap 1.
	trialSpawnerClearRewardBonus float32 = 10.0

	// fetchRememberedRewardBonus is added once, the step an actual
	// InventoryCount increase on Config.PlaceTargetItem is observed while
	// ChainStage == 0 — judged from real world state (see
	// fetchedRememberedThisStep's own doc comment), not from whether
	// ActionFetchRemembered specifically was dispatched, same philosophy
	// as every other one-shot task-accomplished bonus in this file. See
	// docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md.
	fetchRememberedRewardBonus float32 = 10.0
	// mineRememberedRewardBonus is added once, the step an actual
	// InventoryCount increase on Config.MineTargetBlock is observed —
	// judged independently from mineRewardBonus's own position-based
	// "mined" signal (see minedRememberedThisStep's own doc comment),
	// since ActionMineRemembered acts on its own internal memory lookup
	// rather than Environment's e.mineX/Y/Z.
	mineRememberedRewardBonus float32 = 10.0
)

// stepOutcome bundles what computeReward needs from a Step call: the
// distance to target before and after this step's action, and the
// health/food state before and after (health deltas drive the damage
// penalty; healthKnownBefore/After gate it — see observation.go's
// healthKnown feature for why "unknown" must be handled explicitly rather
// than treated as zero).
type stepOutcome struct {
	// timePenalty overrides the default per-step penalty when > 0 (see
	// Config.TimePenalty).
	timePenalty float32

	prevDistance, newDistance           float64
	prevHealth, newHealth               float32
	healthKnownBefore, healthKnownAfter bool
}

// computeReward implements the progress/time/damage/death portion of the
// reward function described above, and reports whether death ends the
// episode. It doesn't know about arrival (Config.ArrivalThreshold isn't
// part of stepOutcome) — Environment.Step adds arrivalBonus and sets
// done=true on arrival itself, after calling this.
func computeReward(o stepOutcome) (reward float32, diedThisStep bool) {
	diedThisStep = o.healthKnownAfter && o.newHealth <= 0

	// A death step's position is the respawn point, not somewhere the
	// action moved the bot to: with a target thousands of blocks from world
	// spawn (shared-server working areas), the "progress" of respawning is
	// thousands of reward points of pure teleport artifact - found live as
	// an epoch average return of -360 against a normal ~11. Death is
	// already scored by deathPenalty and the damage term.
	if !diedThisStep {
		reward = distanceRewardScale * float32(o.prevDistance-o.newDistance)
	}
	penalty := o.timePenalty
	if penalty <= 0 {
		penalty = timePenalty
	}
	reward -= penalty

	if o.healthKnownBefore && o.healthKnownAfter {
		if damage := o.prevHealth - o.newHealth; damage > 0 {
			reward -= damagePenaltyScale * damage
		}
	}

	if diedThisStep {
		reward += deathPenalty
	}

	return reward, diedThisStep
}

// distance3 is the Euclidean distance between two points.
func distance3(x1, y1, z1, x2, y2, z2 float64) float64 {
	dx, dy, dz := x2-x1, y2-y1, z2-z1
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}

// distanceXZ is the horizontal (X/Z only) Euclidean distance between two
// points — Flight's own arrival check (Config.FlyArrivalRadius), matching
// agent.FlyTo's own landing behavior of never targeting Y exactly (see
// Config.FlyTargetOffset's own doc comment).
func distanceXZ(x1, z1, x2, z2 float64) float64 {
	dx, dz := x2-x1, z2-z1
	return math.Sqrt(dx*dx + dz*dz)
}

// avoidPhi is the avoid task's own potential-based shaping value (docs/
// plans/27-stealth-avoidance-task-kind.md gap 1): 0 right on top of the
// threat, 1 at or beyond safeRadius. Saturating, not unbounded, by
// design - once distance >= safeRadius there's no further gradient to
// chase, so there's no reward incentive for the policy to keep fleeing
// past "safe," only to reach and hold it (the design doc's own answer to
// "a badly-shaped reward could degenerate into running to a map edge").
// Step computes reward += avoidPhi(now) - avoidPhi(previous) every step,
// the same potential-based shaping shape distanceRewardScale's own term
// already uses for goto, just inverted and clamped. distance == +Inf
// (avoidDangerDistanceNow's own "not dangerous" sentinel) correctly
// saturates to 1 via the same math.Min as any other large distance.
func avoidPhi(distance, safeRadius float64) float32 {
	if safeRadius <= 0 {
		return 1
	}
	clamped := math.Max(0, math.Min(distance, safeRadius))
	return float32(clamped / safeRadius)
}
