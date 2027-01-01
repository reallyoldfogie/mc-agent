package rlenv

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"math/rand"
	"strings"
	"sync/atomic"
	"time"

	"github.com/reallyoldfogie/cRL-go/pkg/rl"
	"github.com/reallyoldfogie/mc-agent/models"
)

// Environment wraps a live bot session (LiveAgent) plus its action
// registry to satisfy cRL-go's rl.Environment, per
// RL_POLICY_INTEGRATION_PLAN.md item 5. One Environment owns one bot
// session; per that document's scope item 6, callers should drive it with
// pkg/reinforce/pkg/ppo's PersistentEnvFactory path (Workers=1, one
// long-lived instance reused across episodes via Reset), not the
// per-episode EnvFactory path the toy environments use — constructing a
// live bot session per rollout would be far too expensive, and nothing
// about a live session is safe to run concurrently with another instance
// sharing the same bot.
type Environment struct {
	agent    LiveAgent
	registry models.ActionRegistry[models.CommandAgent]
	cfg      Config

	targetX, targetY, targetZ float64
	prevDistance              float64

	// prevGoToTargetX/Y/Z cache the last currentGoToTarget() result, so
	// Step can tell whether it moved since the previous step (the
	// buried-search exploration point can, unlike targetX/Y/Z itself,
	// which only ever changes at Reset) — see currentGoToTarget's own doc
	// comment for why a silent jump needs re-baselining rather than being
	// diffed through computeReward directly.
	prevGoToTargetX, prevGoToTargetY, prevGoToTargetZ float64

	prevHealth      float32
	prevHealthKnown bool
	episodeStarted  bool
	// lastDoneReason explains the most recent Step that returned Done=true.
	// It is intentionally separate from rl.StepResult, whose public shape is
	// only observation/reward/done. Callers such as the trainer can use this
	// diagnostic without changing cRL-go's interface.
	lastDoneReason string
	// lastSubgoalTermination is the reason the active subgoal terminated on
	// the most recent Step ("" if it didn't) - see SubgoalTermination.
	lastSubgoalTermination string
	// goalApproached latches that the bot reached the goto episode goal
	// at some point this episode, under any subgoal (goal_approach.go).
	// Set from awaitStep's position sampler, so atomic.
	goalApproached atomic.Bool
	// goal is the episode goal (episode_goal.go): the task Reset drew,
	// kept across subgoal activations.
	goal episodeGoal
	// subgoalSeeds records where Reset seeded each Config.SubgoalSeedSelector
	// task's world features this episode (plus the base task's own, when it
	// seeds at its goal), keyed by subgoalSeedKey, so BeginSubgoalActivation
	// can point a mid-episode activation at them.
	subgoalSeeds []subgoalSeed

	// minedBlocks are the blocks this environment's mined-target detection
	// has seen broken since the last Reset, restored at the start of the
	// next one (see BlockRestorer).
	minedBlocks []minedBlock

	// clonedOnce and resetsSinceClone back Config.CloneAreaEvery: whether
	// a clone has ever completed, and how many Resets have completed since
	// the last one without cloning. skippedClone is set by resetAttempt
	// when it deliberately didn't clone, for Reset to count once the Reset
	// succeeds (an attempt that is retried must not count twice).
	clonedOnce       bool
	resetsSinceClone int
	skippedClone     bool

	// inflight is the last dispatched action while it may still be running
	// (a step that timed out leaves it going); see cancelInflight.
	inflight *inflightAction

	// consecutiveStepTimeouts backs Config.MaxConsecutiveStepTimeouts -
	// incremented not only when the dispatched action's own Completion
	// doesn't resolve within Config.StepTimeout, but also (fixed
	// 2026-11-07) when it resolves quickly with its own failure (a
	// pathfinding error, say), and also (fixed 2026-11-08) on a Step that
	// doesn't dispatch anything while an earlier timed-out action is still
	// sitting unsupervised in e.inflight - see Step's own comment at its
	// resolveDispatch call for why that third case needs covering too.
	// Found live: a goto dispatched to a genuinely unreachable target
	// (seen with Config.CloneAreaJitter widening which window of a seeded
	// template gets cloned) resolved instantly, failing every single
	// time, forever - the old "only a real timeout counts" rule gave that
	// no way to ever trip this budget, so nothing could end an episode
	// stuck doing it. A fast, repeated failure is just as much "not
	// making progress" as a slow one and needs the same give-up budget,
	// not a separate one.
	consecutiveStepTimeouts int

	// stepsSinceSneakToggle counts consecutive Steps since IsSneaking()
	// last actually changed value (not since ActionStartSneak/
	// ActionStopSneak was merely dispatched - a redundant dispatch that
	// doesn't flip the real state, e.g. StartSneak while already sneaking,
	// costs nothing here, matching movementPacketSender.StartSneaking's
	// own no-op guard for the identical case). Compared against
	// sneakToggleCooldownSteps to apply sneakThrashPenalty - see that
	// constant's own doc comment for why: found live, mc-rsi-trainer,
	// 2026-12-23, these two always-legal, reward-free actions being
	// dispatched 10+ times/second with nothing to teach the policy to
	// stop. Reset to a value >= sneakToggleCooldownSteps at Reset so an
	// episode's very first toggle is never penalized for "being too soon
	// after" a toggle that happened in a previous episode (or never
	// happened at all).
	stepsSinceSneakToggle int

	// arrived is whether this episode's goto target has been reached yet;
	// only consulted when arrival doesn't end the episode (see
	// compositeGotoTask).
	arrived bool

	// chainState/chainInv/chainTablePlaced/chainAnchor back Config.ChainStage
	// (chain.go). chainInv and chainTablePlaced cache the inventory and table
	// state as of the last Step or Reset (refreshChain), read by the action
	// mask and the craft resolver the way craftReady is; chainState remembers
	// which milestones have paid; chainAnchor is the tree's base, kept to
	// clear its stray drops at the next Reset.
	chainState       chainState
	chainInv         chainInventory
	chainTablePlaced bool
	// chainTableReachable is whether a crafting table is currently visible
	// within craftTableReachRadius, refreshed alongside chainTablePlaced
	// (refreshChain) - see nextChainCraft's own doc comment for why this is
	// a separate signal from chainTablePlaced (which only means a table
	// exists somewhere, not that it's currently reachable).
	chainTableReachable bool
	// placeAttempted is whether this episode has dispatched a place action.
	// Only then can a table beside the bot be one it put there: a table the
	// craft tasks seeded, or another bot placed, is not (found live, in the
	// first minutes of a parallel run: a table already standing near the
	// bot paid the placement bonus after a single wait).
	placeAttempted bool
	placedAt       *farSeededBlock
	chainAnchor    *farSeededBlock

	// farSeeded are the blocks seedFarTargets placed near this episode's
	// goto target, removed at the next Reset (they sit outside
	// Config.ClearAreaRadius).
	farSeeded []farSeededBlock

	// mineX/Y/Z/mineVisible cache the last-resolved nearest visible
	// Config.MineTargetBlock instance (see resolveMineTarget), the same
	// way prevDistance/prevHealth cache the last-known state of their own
	// features — refreshed once per Step (and once at Reset) rather than
	// re-resolved multiple times within one call.
	mineX, mineY, mineZ float64
	mineVisible         bool

	// sleepX/Y/Z/sleepVisible cache the last-resolved nearest visible bed
	// (see refreshSleepTarget), mirroring mineX/Y/Z/mineVisible exactly -
	// no "ever seen" memory tracking, unlike mine, since sleep has no
	// buried/memory-map concept to need one.
	sleepX, sleepY, sleepZ float64
	sleepVisible           bool

	// portalX/Y/Z/portalVisible cache the last-resolved nearest visible
	// portal (see refreshPortalTarget), mirroring sleepX/Y/Z/sleepVisible
	// exactly - no "ever seen" memory tracking, same reasoning as sleep.
	portalX, portalY, portalZ float64
	portalVisible             bool

	// portalFrame/portalFrameVisible cache the last-resolved nearest
	// unlit portal frame (see refreshPortalFrameTarget), mirroring
	// portalX/Y/Z/portalVisible exactly - a frame carries more state than
	// a single V3 (axis, interior bounds, ignition point) so this caches
	// the whole models.PortalFrame rather than three floats.
	portalFrame        models.PortalFrame
	portalFrameVisible bool

	// vaultX/Y/Z/vaultVisible cache the last-resolved nearest visible
	// vault (see refreshVaultTarget), mirroring sleepX/Y/Z/sleepVisible
	// exactly - no "ever seen" memory tracking, same reasoning as sleep.
	// vaultState additionally caches that vault's own vault_state
	// blockstate property (e.g. "inactive", "active", "unlocking",
	// "ejecting"), "" whenever vaultVisible is false - the before/after
	// value Step compares to compute vaultRewardBonus, mirroring
	// dimensionTypeID/dimensionName's own role for portalRewardBonus.
	// docs/plans/28-trial-chamber-readiness.md (local to mc-rsi-trainer,
	// untracked), gap 3.
	vaultX, vaultY, vaultZ float64
	vaultVisible           bool
	vaultState             string

	// trialSpawnerX/Y/Z/trialSpawnerVisible/trialSpawnerState mirror
	// vaultX/Y/Z/vaultVisible/vaultState's exact shape, for a visible
	// minecraft:trial_spawner block's own trial_spawner_state instead of
	// a vault's vault_state (see refreshTrialSpawnerTarget) -
	// docs/plans/28-trial-chamber-readiness.md (local to mc-rsi-trainer
	// and untracked), gap 1.
	trialSpawnerX, trialSpawnerY, trialSpawnerZ float64
	trialSpawnerVisible                         bool
	trialSpawnerState                           string

	// timeOfDayTicks/timeOfDayKnown and sleepWindowActive cache the
	// world's current time of day and whether it currently falls inside
	// vanilla's own sleep-allowed window (see refreshSleepTarget) -
	// isNight/timeUntilDawn's own observation features (observation.go)
	// and ActionSleep's legality gate (action.go) both read this exact
	// same cached value, so a policy's own "is it night" perception can
	// never disagree with whether sleeping is actually legal this step.
	timeOfDayTicks    int64
	timeOfDayKnown    bool
	sleepWindowActive bool

	// dimensionTypeID/dimensionName/dimensionInitialized cache
	// LiveAgent.GetDimension() (see refreshDimension) — mirrors
	// timeOfDayTicks/timeOfDayKnown's own shape exactly: Step captures
	// these as "before this step" at the top (the value refreshDimension
	// last wrote, from the end of the previous step or Reset), then
	// refreshes them again after dispatch, so portalRewardBonus's
	// before/after comparison (reward.go) catches a dimension change
	// caused by anything - not only this step's own dispatched action -
	// the same way sleptThroughNight's comparison does for time of day.
	dimensionTypeID      int32
	dimensionName        string
	dimensionInitialized bool

	// mineKnownX/Y/Z/mineEverSeen are the minimum-viable "memory map"
	// (docs/plans/14-buried-block-mining-and-memory-map.md, mc-rsi-trainer):
	// the last position Config.MineTargetBlock was actually confirmed
	// visible at THIS episode, kept even once e.mineX/Y/Z/mineVisible
	// themselves revert to "not currently visible" because line-of-sight
	// was lost (walked past, turned away, started digging into it so the
	// bot's own body blocks the ray, ...). Read only by buildObservation
	// (resolveDispatch/actionLegal deliberately keep reading the live
	// e.mineX/Y/Z/mineVisible, unchanged): a target glimpsed once stays a
	// navigable goal for the rest of the episode instead of vanishing from
	// the policy's input the instant current-step LOS is lost, without
	// changing which actions are legal or what coordinates an actual Mine
	// dispatch targets. Cleared at Reset (see resetAttempt) — carrying it
	// across episodes would let a later episode's policy "remember" a
	// position from a world state that's since been restored/reseeded.
	mineKnownX, mineKnownY, mineKnownZ float64
	mineEverSeen                       bool

	// mineKnownFromMemory is true when the current mineKnownX/Y/Z came
	// from Config.UseMineTargetMemory's persistent-store fallback
	// (rememberedMineTarget) rather than a genuine live sighting
	// (FindVisibleBlock/RevealedBlocksReporter) - see refreshMineTarget's
	// own doc comment for why only this case needs the "arrived but
	// still not visible, give up" safeguard (rejectMineKnownMemory): a
	// live sighting is close to certainly accurate for a buried target
	// (visibility already implies nearby/reachable - see
	// BuriedTargetAgent's own doc comment), but a remembered one can be
	// stale (clone-area-jitter reshuffled what's actually there) or
	// deliberately wrong (mc-rsi-trainer's own MemorySeedInaccurateProb).
	// Cleared at Reset and whenever mineKnownX/Y/Z is set from a live
	// sighting instead, same lifetime as mineKnownX/Y/Z itself.
	mineKnownFromMemory bool

	// mineKnownMemoryRejected holds memory-sourced mine-target positions
	// (rounded to whole blocks) this episode has already walked to and
	// found nothing at - rememberedMineTarget skips these so
	// refreshMineTarget doesn't immediately re-lock onto the exact same
	// wrong memory the very next step after giving up on it (nothing else
	// ever removes a stale/wrong sighting from the persistent store
	// itself, so without this it would just be offered again as "the
	// nearest remembered sighting" forever). Deliberately simple rather
	// than asking the store for a second-nearest alternative: once the
	// single nearest remembered sighting for this target name is
	// rejected, memory has nothing further to offer this episode and the
	// policy falls back to blind exploration instead - a modest,
	// acceptable loss of opportunity, not a correctness problem. Cleared
	// at Reset and whenever the effective mine target name changes
	// mid-episode (same lifetime as mineKnownX/Y/Z).
	mineKnownMemoryRejected map[[3]int]bool

	// mineRememberedDirectUnreachable holds memory-sourced mine-target
	// positions (rounded to whole blocks) ActionMineRemembered has already
	// tried and failed to approach this episode because no walkable,
	// in-sight cell exists near them yet (still fully encased in undug
	// stone - see ApproachOptions.SkipUnreachableFallback's own doc
	// comment for why that fails fast instead of pathfinding into solid
	// rock). Consulted only by mineRememberedCandidateExists (actionLegal's
	// ActionMineRemembered gate) - deliberately NOT by rememberedMineTarget's
	// own goto-based dig-there-first routing below, which exists precisely
	// to slowly tunnel toward a position that isn't walkable-adjacent yet
	// and must keep doing so for a position this map disqualifies from the
	// fast, direct-mine shortcut only. Without this, the same unreachable
	// sighting (nothing else invalidates it) is re-offered as "the nearest
	// remembered one" every step for the rest of the episode, and a policy
	// that doesn't reliably switch to the slower goto routing instead just
	// keeps re-dispatching a deterministically-failing direct-mine attempt
	// until the step cap - found live, 2026-11-27: the dominant driver of
	// mine_buried's truncation rate climbing from ~42% to 85-95% over 24h,
	// because consecutiveStepTimeouts' own give-up budget (environment.go's
	// Step) was being reset almost every other step by unrelated,
	// successfully-resolving actions interleaved with the repeated
	// mineremembered failures (one log segment: 2,139 resets vs only 383
	// times the budget was actually exhausted). Cleared at Reset and
	// whenever the effective mine target name changes mid-episode, same
	// lifetime as mineKnownMemoryRejected.
	mineRememberedDirectUnreachable map[[3]int]bool

	// mineRememberedCandidateExists caches, once per Step (set inside
	// refreshMineTarget - see its own doc comment), whether the
	// persistent world-memory store currently has ANY remembered
	// sighting of mineTargetBlockInUse() at all - read by actionLegal's
	// own ActionMineRemembered case, not written there. Deliberately
	// independent of Config.UseMineTargetMemory and of
	// mineTargetMemoryEnabled() (unlike mineKnownFromMemory above):
	// ActionMineRemembered's own dispatch (agent.MineRememberedBlock)
	// does its own unconditional lookup regardless of either, so masking
	// it must check the same thing it would actually find, not a
	// narrower, task-type-gated signal - see actionLegal's own doc
	// comment for the live incident this fixes (found live, 2026-11-25,
	// spectating: one agent logged >139,000 "I don't remember seeing
	// minecraft:coal_ore anywhere" lines over 7.5 hours, firing every
	// 14-30ms with zero movement between attempts - ActionMineRemembered
	// was legal and, with nothing ever remembered, guaranteed to fail,
	// every single time it was legal to try).
	mineRememberedCandidateExists bool

	// mineSearchAnchorX/Y/Z/exploredOctants are the exploration-signal
	// companion to mineKnownX/Y/Z/mineEverSeen above (docs/plans/14-buried-
	// block-mining-and-memory-map.md's option 2, mc-rsi-trainer): while
	// mineEverSeen is false, the policy's observation otherwise carries no
	// information at all about where to dig (see buildObservation's
	// unknownDx/Dy/Dz). A real per-cell visibility grid (option 2's literal
	// reading) would need either a new agent-level primitive exposing which
	// cells FindVisibleBlock's shell search actually checked, or a
	// dedicated FindAllVisibleBlocksInSphere-style ray-trace every Step —
	// the latter already costs ~6-14k rays per call at this search radius
	// (see mc-rsi-trainer's cmd/rsi-train/worldstream.go, which only runs
	// it at 1Hz for a spectator view, not per training Step across several
	// parallel envs). Instead this tracks, at the coarsest resolution that
	// still gives a usable direction, which of the 4 horizontal quadrants
	// around this episode's mine-search anchor (where the bot started,
	// since mine_buried/chain_mine have no separate goto target — see
	// mineBuriedTask's own doc comment in mc-rsi-trainer) the bot has
	// genuinely reached — within Config.ArrivalThreshold of that
	// quadrant's own target point, not merely crossed into its half of
	// the anchor plane (see markExploredQuadrant's own doc comment for
	// the live bug that distinction fixes) — this episode. No new
	// raycasts, no new agent-level method — reuses data already on hand.
	//
	// Deliberately horizontal-only (4 quadrants, not a full 8-octant
	// sphere): mine_buried/chain_mine's ore is always seeded into the
	// stone band *beneath* the dirt surface the bot spawns on (mc-rsi-
	// trainer's own curriculum/seeding never places it above spawn), so an
	// "explore upward" direction is never useful and — worse, found live
	// building this — can be actively harmful: a naive ±Y scheme points
	// unexplored-upward octants at a fixed point floating in open air
	// above the surface, which has no walkable cell at all, so a
	// MoveTo-style controller's pathfinding fails outright and the walk
	// gets stuck retargeting that same unreachable point forever once the
	// reachable quadrants run out (confirmed in
	// testing/mine_buried_unknown_direction_test.go before this fix).
	// observationUnknownDirection's target Y is always anchored half the
	// search radius *below* the anchor for exactly this reason, not a
	// per-quadrant choice.
	//
	// Coarser than true visibility (entering a quadrant doesn't mean the
	// bot can see or has dug through all of it), but turns "which general
	// direction haven't I tried yet" from no signal into a cheap one;
	// revisit with a real visibility grid only if live data shows this
	// MVP isn't enough, per docs/plans/14's own "ship the cheapest option
	// first" precedent for mineKnownX/Y/Z itself.
	mineSearchAnchorX, mineSearchAnchorY, mineSearchAnchorZ float64
	exploredQuadrants                                       [4]bool

	// mineBuriedExists is the line-of-sight-free companion to
	// mineX/Y/Z/mineVisible — see BuriedTargetAgent and
	// refreshMineBuriedExistence's own doc comments for what this backs
	// and why it exists (a destroyed-but-never-seen buried target
	// otherwise earns zero reward). Cleared at Reset the same way
	// mineKnownX/Y/Z/mineEverSeen are, for the same reason: carrying a
	// stale "exists" reading across episodes would misjudge a freshly
	// re-seeded world.
	mineBuriedExists bool
	// buriedDepthBonusPaid is how many whole blocks of depth below the
	// mine-search anchor this buried episode has already paid
	// depthProgressBonus for (capped at buriedExploreDepth).
	buriedDepthBonusPaid int
	// buriedDigBlocksPaid is how many block breaks this episode has already
	// been paid the dig bonus for, counted against Config.BuriedDigBonusCap.
	// Cleared with buriedDepthBonusPaid at Reset, not at a subgoal
	// activation, so re-activating a buried-mining goal can't refill it.
	buriedDigBlocksPaid int64

	// prevBlocksMinedCount is BlocksMinedCounter's last-read value, this
	// episode's "before this step" baseline for digProgressBonus — Step
	// diffs the new read against it the same way prevDistance/prevHealth
	// cache their own "before" state. Refreshed every Step regardless of
	// buriedTargetActive() (even during chain_mine's gather phase, where
	// chopping logs also goes through MineBlockAt) so that phase's digging
	// never accumulates into a single windfall delta once buriedTargetActive()
	// turns true later in the same episode; only whether the *reward* fires
	// is gated on that. Reset at Reset the same way, to the agent's current
	// (whole-lifetime-monotonic) count, so a prior episode's digging is
	// never credited to this one.
	prevBlocksMinedCount int64

	// mineTargetNameInUse is whichever block name the most recent
	// refreshMineTarget call actually resolved against (see
	// mineTargetBlockInUse) — tracked so a change mid-episode (a
	// ChainMine-stage chain switching from the gathered log to the buried
	// block once its goal item is crafted) can detect itself and clear
	// mineKnownX/Y/Z/mineEverSeen: that remembered position belonged to
	// the *old* target and would mislead the policy (and the observation's
	// mineDx/Dy/Dz) if carried over to the new one.
	mineTargetNameInUse string

	// craftCount caches the last-known held count of Config.CraftTargetItem
	// (see craftCountNow), read at the start of each Step as "before this
	// step" state — the craft analogue of prevDistance/prevHealth's caching
	// shape, simpler than mine's since there's no position to resolve, just
	// a count. craftReady caches the last-computed Craftable() result, for
	// the observation returned to the caller (see craftReadyNow).
	craftCount int
	// craftGoalBaseline is craftCount when the episode (or activation)
	// started, and craftGoalPaid the highest count above it already paid a
	// progress bonus: Config.CraftGoalCount's success is judged against
	// the first, and its progress bonus latched on the second.
	craftGoalBaseline, craftGoalPaid int
	craftReady                       bool

	// craftIngredientX/Y/Z/craftIngredientValid cache the last-resolved
	// remembered-ingredient location refreshCraftIngredientMemory found
	// for Config.CraftTargetItem (see that method and
	// IngredientMemoryAgent) — same caching shape as mineX/Y/Z/
	// mineVisible, read as "before this step" state for the observation
	// returned to the caller. Only ever populated when
	// Config.UseCraftIngredientMemory is true; otherwise left at their
	// zero values, which is also buildObservation's own "nothing to
	// report" value.
	craftIngredientX, craftIngredientY, craftIngredientZ float64
	craftIngredientValid                                 bool

	// placeIngredientX/Y/Z/placeIngredientValid are craftIngredientX/Y/Z/
	// Valid's exact counterpart for the standalone-placement task (see
	// refreshPlaceIngredientMemory): a remembered-and-unreserved location
	// for Config.PlaceTargetItem itself, only ever populated when
	// Config.UsePlaceIngredientMemory is true.
	placeIngredientX, placeIngredientY, placeIngredientZ float64
	placeIngredientValid                                 bool

	// equipReady caches the last-computed LiveAgent.IsEquipped(Config.
	// EquipTargetItem) result — the equip-task analogue of craftReady,
	// read at the start of each Step as "before this step" state (see
	// Step's equippedThisStep check) and for the observation returned to
	// the caller.
	equipReady bool

	// pickupX/Y/Z/pickupVisible cache the last-resolved nearest visible
	// Config.PickupTargetItem (or, for Config.PickupAnyItem, whatever's
	// nearest regardless of content) instance (see refreshPickupTarget) —
	// the pickup-task analogue of mineX/Y/Z/mineVisible, same caching shape
	// and same reason (refreshed once per Step/Reset, read as "before this
	// step" state). pickupEntityID additionally backs PickupAnyItem's own
	// reward check (see Step's pickedUpThisStep) — an entity-ID-based
	// "still tracked" check, the only reward shape available when there's
	// no single item name to run an InventoryCount delta against
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 1).
	pickupX, pickupY, pickupZ float64
	pickupEntityID            int32
	pickupVisible             bool

	// pickupCount caches the last-known held count of
	// Config.PickupTargetItem (see pickupCountNow) — the pickup-task
	// analogue of craftCount, read at the start of each Step as "before
	// this step" state for the reward check (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_II.md Phase 2).
	pickupCount int

	// placeCount caches the last-known held count of
	// Config.PlaceTargetItem (see placeCountNow) — the standalone-
	// placement-task analogue of craftCount, except judged on a
	// *decrease* (placing consumes one unit) rather than an increase
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 2).
	placeCount int

	// flyTargetX/Y/Z is this episode's elytra-flight target, computed
	// once at Reset from Config.FlyTargetOffset (plus jitter) — a fixed
	// point, unlike mine/pickup's live-resolved targets, so there is
	// nothing to re-resolve per Step the way refreshMineTarget/
	// refreshPickupTarget do (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md
	// Phase 3).
	flyTargetX, flyTargetY, flyTargetZ float64

	// rideEntityID/rideX/Y/Z/rideVisible cache the last-resolved nearest
	// visible Config.RideVehicleType instance (see refreshRideTarget) —
	// the ride-task analogue of mineX/Y/Z/mineVisible, same caching shape
	// and reason, plus the entity ID ActionMount dispatches against
	// (mount <entityID>, not by type name — see ActionMount's own doc
	// comment).
	rideEntityID        int32
	rideX, rideY, rideZ float64
	rideVisible         bool

	// mounted caches the last-computed LiveAgent.IsMounted() result — the
	// ride-task analogue of equipReady, read at the start of each Step as
	// "before this step" state for the reward transition check
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 4).
	mounted bool

	// combatEntityID/combatX/Y/Z/combatVisible cache the last-resolved
	// nearest visible Config.CombatTargetMobType instance (see
	// refreshCombatTarget) — the combat-task analogue of mineX/Y/Z/
	// mineVisible, same caching shape. Unlike rideEntityID, the entity ID
	// here is never dispatched against (ActionCombat's own dispatch
	// never references it — see its own doc comment); it exists purely
	// so Step's reward check can ask "did THIS specific entity die,"
	// across the gap between resolving it and the dispatched combat
	// loop's own effect.
	combatEntityID            int32
	combatX, combatY, combatZ float64
	combatVisible             bool

	// avoidEntityID/avoidX/Y/Z/avoidVisible cache the last-resolved
	// nearest visible Config.AvoidTargetMobType instance (see
	// refreshAvoidTarget) — the avoid-task analogue of combatEntityID/
	// combatX/Y/Z/combatVisible, same caching shape and same LOS-gated
	// (FindNearestVisibleEntityOfType) semantics. This stays LOS-gated
	// regardless of the mob's own avoidProfiles.VisibilityGated setting -
	// it feeds only the observation vector (see observation.go's
	// avoidDx/Dy/Dz/avoidVisible), never Φ/failure directly, which read
	// avoidDangerDistanceNow instead (a separate, profile-aware distance
	// computed on demand, not cached here, since nothing needs it across
	// ticks the way prevAvoidPhi does).
	avoidEntityID          int32
	avoidX, avoidY, avoidZ float64
	avoidVisible           bool
	// prevAvoidPhi is the avoid task's own Φ (avoidPhi in reward.go) as of
	// the end of the previous Step/Reset - the potential-based shaping
	// term's own "previous" half, the avoid-task analogue of prevHealth.
	// Unlike prevHealth, there's no companion "known" flag: Φ is always
	// computable (it defaults to 1 - "safe" - whenever no avoid task is
	// posed or the mob is out of range), never genuinely unknown the way
	// health can be before the first health packet arrives.
	prevAvoidPhi float32
	// avoidStepsSurvived counts consecutive Steps since Reset during which
	// a pure-survival avoid episode (Config.GoToTargetDisabled true
	// alongside Config.AvoidTargetMobType) has not yet triggered
	// avoidFailurePenalty - compared against Config.AvoidSurviveSteps to
	// award avoidSurvivalBonus. Meaningless (and left at 0, never read)
	// for any other task, including the arrival-gated composed avoid mode
	// (GoToTargetDisabled false), whose success is reaching TargetOffset
	// instead.
	avoidStepsSurvived int

	// sculkWarningLevel/sculkLastIncreaseAt/sculkLastChangeAt/
	// sculkLastSeenShriekSeq/sculkLastSeenWarningSoundSeq implement
	// docs/plans/29-ancient-city-readiness.md's (local to mc-rsi-trainer,
	// untracked) gap 1 vanilla SculkShriekerWarningManager mirror -
	// per-episode state, reset in Reset, updated once per Step by
	// updateSculkWarningLevel. sculkWarningLevel is the mirrored level
	// itself (0-4, clamped); sculkLastIncreaseAt gates the 10s
	// re-increase cooldown (zero value = no cooldown active yet this
	// episode); sculkLastChangeAt is the base time for the independent
	// 10-minute decay cooldown, advanced on every increase, decrease, or
	// direct-sound correction; sculkLastSeenShriekSeq/
	// sculkLastSeenWarningSoundSeq are the agent-level sequence numbers
	// already consumed, so a shriek or warning sound already processed
	// is never double-applied (see agent.GetLastSculkShriek/
	// GetLastSculkWarningSound's own doc comments for why they're
	// sequence-numbered rather than just timestamped).
	sculkWarningLevel            int32
	sculkLastIncreaseAt          time.Time
	sculkLastChangeAt            time.Time
	sculkLastSeenShriekSeq       uint64
	sculkLastSeenWarningSoundSeq uint64

	// creeperEntityID/creeperX/Y/Z/creeperVisible cache the last-resolved
	// nearest visible creeper instance (see refreshCreeperTarget) — the
	// creeper-gunpowder-task analogue of combatEntityID/combatX/Y/Z/
	// combatVisible, same caching shape (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_III.md item 5). Unlike combatEntityID,
	// never dispatched against: ActionKillCreeperForGunpowder dispatches
	// "killcreeperforgunpowder" with no args (agent.KillCreeperForGunpowder
	// resolves its own target internally) — this exists purely to gate
	// ActionKillCreeperForGunpowder's legality/mask and feed the
	// observation's distance features.
	creeperEntityID              int32
	creeperX, creeperY, creeperZ float64
	creeperVisible               bool

	// gunpowderCount caches the last-known held count of
	// "minecraft:gunpowder" (see gunpowderCountNow) — the creeper-
	// gunpowder-task analogue of craftCount, read at the start of each
	// Step as "before this step" state for the reward check.
	gunpowderCount int

	// spearEntityID/spearX/Y/Z/spearVisible cache the last-resolved
	// nearest visible Config.SpearChargeTargetMobType instance (see
	// refreshSpearTarget) — the spear-charge-task analogue of
	// combatEntityID/combatX/Y/Z/combatVisible, same caching shape (docs/
	// plans/RL_ACTION_SPACE_EXPANSION_III.md item 6). Unlike combatEntityID,
	// this one IS dispatched against: ActionSpearChargeWithApproach needs
	// one specific targetID (agent.SpearChargeAtWithApproach has no
	// self-ranking loop of its own the way RunCombat does).
	spearEntityID          int32
	spearX, spearY, spearZ float64
	spearVisible           bool

	// maceEntityID/maceX/Y/Z/maceVisible cache the last-resolved nearest
	// visible Config.MaceSmashTargetMobType instance (see
	// refreshMaceTarget) — the mace-smash-task analogue of spearEntityID/
	// spearX/Y/Z/spearVisible, same caching shape and same by-ID dispatch
	// reasoning (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 7).
	maceEntityID        int32
	maceX, maceY, maceZ float64
	maceVisible         bool

	// followTargetVisible/followed cache Config.FollowTargetPlayerName's
	// own resolvability (see refreshFollowTarget) and the last-computed
	// CommandAgent.IsFollowing() result — the follow-task analogues of
	// mineVisible/mounted, same caching shape (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_III.md item 4). No position is cached: the
	// target's own position isn't something the policy acts on directly
	// once following/manager.go takes over.
	followTargetVisible bool
	followed            bool

	// lastObsValues/stepsWithoutObservationChange back Config.StuckTimeout:
	// lastObsValues is the previous Step's (or Reset's) observation vector,
	// stepsWithoutObservationChange counts how many consecutive Steps have
	// reproduced it bit-for-bit. Both reset to their zero value at Reset,
	// same as prevDistance/prevHealth/mineVisible/craftReady above.
	lastObsValues                 []float32
	stepsWithoutObservationChange int

	// rng backs Config.Jitter — one per Environment, seeded once in New
	// from Config.JitterSeed, not reseeded per Reset (successive Resets
	// must draw different jitter values from each other, which reseeding
	// to the same JitterSeed every time would defeat). Also shared with
	// Config.TaskSelector — see its own doc comment for why.
	rng *rand.Rand

	// episode counts how many times Reset has been called on this
	// instance, 0-indexed. Reset captures its current value into a local
	// episodeIndex, increments it, then passes episodeIndex (not this
	// field) to Config.TaskSelector on every resetAttempt call that
	// external Reset call makes — see Reset's own doc comment for why
	// that indirection matters: without it, a Reset call that internally
	// retries would let TaskSelector see this field already incremented
	// past what "0 for the very first episode" promises. Never reset
	// itself; an Environment's episode count only ever grows across its
	// whole lifetime.
	episode int
}

const selfPreservationDistance = 3.0

// moveAwayFromDamage gives a live agent an immediate escape attempt when its
// health has fallen since the previous environment step. This is primarily
// for environmental damage such as suffocation: the policy's next action may
// be ActionWait, or may keep targeting the same blocked location, while the
// server continues applying damage. The normal reward still charges the
// health loss.
//
// When the most recent ClientboundDamageEvent (agent.GetLastDamageEvent,
// docs/plans/34-sudden-damage-interrupt.md, local to mc-rsi-trainer and
// untracked) resolved an attacker position, the two candidate flee points
// below are redirected to flee away from that position instead of the
// fixed +X/+Z pair - fleeing toward an unseen attacker instead of away
// from it would be worse than not reacting at all. Falls back to the
// original fixed pair whenever no position resolves (environmental
// damage, or an attacker whose position was never tracked), so behavior
// is unchanged in that case.
func (e *Environment) moveAwayFromDamage(ctx context.Context) {
	if !e.prevHealthKnown {
		return
	}
	health, _, _, known := e.agent.Health()
	if !known || health <= 0 || health >= e.prevHealth {
		return
	}
	pos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return
	}
	targets := [][3]float64{
		{pos.X + selfPreservationDistance, pos.Y, pos.Z},
		{pos.X, pos.Y, pos.Z + selfPreservationDistance},
	}
	if ax, _, az, hasPosition, _, _, dmgKnown := e.agent.GetLastDamageEvent(); dmgKnown && hasPosition {
		if dx, dz := pos.X-ax, pos.Z-az; math.Hypot(dx, dz) > 0.01 {
			mag := math.Hypot(dx, dz)
			fleeX, fleeZ := pos.X+dx/mag*selfPreservationDistance, pos.Z+dz/mag*selfPreservationDistance
			targets = [][3]float64{{fleeX, pos.Y, fleeZ}}
		}
	}
	moveCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	e.cancelInflight()
	for _, target := range targets {
		if err := e.agent.MoveTo(moveCtx, target[0], target[1], target[2], false); err == nil {
			return
		}
		if moveCtx.Err() != nil {
			return
		}
	}
}

// New constructs an Environment. registry is typically actions.NewRegistry()
// (or a test double registering only what's needed); it must dispatch
// "movetoquiet" the way actions.MoveToQuiet does (parseFloat'd x/y/z args,
// no chat narration — see that action's own doc comment on why this
// environment uses the quiet variant, not "moveto") for ActionGoToTarget to
// work.
func New(agent LiveAgent, registry models.ActionRegistry[models.CommandAgent], cfg Config) (*Environment, error) {
	if agent == nil {
		return nil, errNilAgent
	}
	if registry == nil {
		return nil, errNilRegistry
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &Environment{agent: agent, registry: registry, cfg: cfg, rng: rand.New(rand.NewSource(cfg.JitterSeed))}, nil
}

// ObservationSize implements rl.Environment.
func (e *Environment) ObservationSize() int { return observationSize }

// ActionSpace implements rl.Environment.
func (e *Environment) ActionSpace() int { return NumActions }

// Reset implements rl.Environment, retrying resetAttempt up to
// resetOuterRetryAttempts times before giving up. resetAttempt's own
// walkability retry loop already tolerates "this particular jittered
// target didn't pan out, try another" within one attempt (bounded by
// resetWalkabilityBudget); this outer layer instead tolerates "the
// attempt as a whole hit a bad outcome" - a flaky TeleportTo, or an
// unlucky run of jitter draws that each needed the full ring search
// and burned the whole aggregate budget - without crashing potentially
// hours of otherwise-healthy training over one unlucky episode
// boundary. Confirmed live as a real failure mode, not a hypothetical
// one: see docs/bugs/pathfinder-shared-block-cache-contention.md and
// docs/bugs/movement-adjacency-check-floating-point-drift.md in
// ../mc-agent for the pathfinding-side bugs that made this loop run
// far longer than intended before either was fixed.
//
// e.episode is incremented exactly once per external Reset call here,
// not once per internal resetAttempt call - resetAttempt reads
// e.episode (for Config.TaskSelector) but never mutates it, so a
// failed-then-retried attempt doesn't silently skip an episode index
// out from under TaskSelector's own "0 for the very first episode,
// monotonic thereafter" contract.
//
// Every resetAttempt failure is retried blindly, including ones that
// can never actually succeed on retry (e.g. errResetOriginRequiresResetAgent,
// a live agent that will never grow the missing capability mid-run):
// deliberately not special-cased, since those fail near-instantly
// anyway and classifying every possible error as retryable-or-not would
// add real complexity for negligible savings. ctx cancellation is the
// one exception - retrying past the caller's own cancellation would be
// pure waste.
func (e *Environment) Reset(ctx context.Context) (rl.Observation, error) {
	e.lastDoneReason = ""
	e.lastSubgoalTermination = ""
	e.resetGoalApproach()
	// episodeIndex is captured once, before any retrying, and passed
	// explicitly to every resetAttempt call below rather than letting it
	// read e.episode itself - this is what keeps TaskSelector's "0 for the
	// very first episode, monotonic thereafter" contract intact regardless
	// of how many internal attempts a given external Reset call takes.
	episodeIndex := e.episode
	e.episode++

	var lastErr error
	for attempt := 1; attempt <= resetOuterRetryAttempts; attempt++ {
		obs, err := e.resetAttempt(ctx, episodeIndex)
		if err == nil {
			if e.skippedClone {
				e.resetsSinceClone++
			}
			return obs, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return rl.Observation{}, fmt.Errorf("rlenv: Reset failed after %d attempt(s): %w", resetOuterRetryAttempts, lastErr)
}

// ApplyTaskOverride copies override's per-episode fields into this
// Environment's own Config, exactly the mechanics Config.TaskSelector's
// own doc comment already documents for Reset time (resetAttempt calls
// this directly for that case) - exported so a Config.SubgoalControlled
// episode (docs/plans/37-hierarchical-rl-task-autonomy.md, local to
// mc-rsi-trainer, untracked) can also call it mid-episode, switching
// which Kind is active without waiting for the next Reset.
//
// Deliberately does NOT apply TaskOverride.ResetOrigin/SkipAreaReset/
// SkipResetJitter - those three only ever make sense as part of an
// actual Reset (a teleport, an area clone/clear, a jitter draw), never
// mid-episode; resetAttempt reads them directly off its own local
// override value instead of through this method, immediately after
// calling it.
func (e *Environment) ApplyTaskOverride(override TaskOverride) {
	e.cfg.GoToTargetDisabled = override.GoToTargetDisabled
	e.cfg.ArriveSneaking = override.ArriveSneaking
	e.cfg.TargetOffset = override.TargetOffset
	e.cfg.MineTargetBlock = override.MineTargetBlock
	e.cfg.MineSearchRadius = override.MineSearchRadius
	e.cfg.MineRequiredTool = override.MineRequiredTool
	e.cfg.MineRequiredToolEnchantments = override.MineRequiredToolEnchantments
	e.cfg.MineTargetBuried = override.MineTargetBuried
	e.cfg.MineBuriedExploreDepth = override.MineBuriedExploreDepth
	e.cfg.MineBuriedExploreRadius = override.MineBuriedExploreRadius
	e.cfg.UseMineTargetMemory = override.UseMineTargetMemory
	e.cfg.SleepSearchRadius = override.SleepSearchRadius
	e.cfg.PortalSearchRadius = override.PortalSearchRadius
	e.cfg.LightPortalSearchRadius = override.LightPortalSearchRadius
	e.cfg.UnlockVaultSearchRadius = override.UnlockVaultSearchRadius
	e.cfg.CraftTargetItem = override.CraftTargetItem
	e.cfg.CraftSearchRadius = override.CraftSearchRadius
	e.cfg.CraftGoalCount = override.CraftGoalCount
	e.cfg.SeedAtGoal = override.SeedAtGoal
	e.cfg.CollectDrops = override.CollectDrops
	e.cfg.ChainStage = override.ChainStage
	e.cfg.ChainMineTargetBlock = override.ChainMineTargetBlock
	e.cfg.EquipTargetItem = override.EquipTargetItem
	e.cfg.PickupTargetItem = override.PickupTargetItem
	e.cfg.PickupSearchRadius = override.PickupSearchRadius
	e.cfg.PickupAnyItem = override.PickupAnyItem
	e.cfg.PlaceTargetItem = override.PlaceTargetItem
	e.cfg.PillarUpTargetItem = override.PillarUpTargetItem
	e.cfg.FlyTargetOffset = override.FlyTargetOffset
	e.cfg.FlyTargetActive = override.FlyTargetActive
	e.cfg.FlyArrivalRadius = override.FlyArrivalRadius
	e.cfg.RideVehicleType = override.RideVehicleType
	e.cfg.RideSearchRadius = override.RideSearchRadius
	e.cfg.CombatTargetMobType = override.CombatTargetMobType
	e.cfg.CombatRadius = override.CombatRadius
	e.cfg.CombatIncludePlayers = override.CombatIncludePlayers
	e.cfg.CombatIncludeNeutral = override.CombatIncludeNeutral
	e.cfg.CombatSecondary = override.CombatSecondary
	e.cfg.TrialSpawnerSearchRadius = override.TrialSpawnerSearchRadius
	e.cfg.SeedTrialOmenSeconds = override.SeedTrialOmenSeconds
	e.cfg.AvoidTargetMobType = override.AvoidTargetMobType
	e.cfg.AvoidRadius = override.AvoidRadius
	e.cfg.AvoidSurviveSteps = override.AvoidSurviveSteps
	e.cfg.CreeperGunpowderActive = override.CreeperGunpowderActive
	e.cfg.CreeperGunpowderRadius = override.CreeperGunpowderRadius
	e.cfg.SpearChargeTargetMobType = override.SpearChargeTargetMobType
	e.cfg.SpearChargeRadius = override.SpearChargeRadius
	e.cfg.MaceSmashTargetMobType = override.MaceSmashTargetMobType
	e.cfg.MaceSmashRadius = override.MaceSmashRadius
	e.cfg.FollowTargetPlayerName = override.FollowTargetPlayerName
	e.cfg.SubgoalControlled = override.SubgoalControlled
}

// resetAttempt is Reset's single-attempt body. If Config.ResetOrigin (or
// this episode's TaskOverride.ResetOrigin - see below) is set, it
// actually teleports the bot there first (see ResetAgent); otherwise it
// falls back to TargetOffset's original workaround — capturing wherever
// the bot currently is as this episode's origin and posing a new target
// relative to it, without repositioning anything. Either way, the posed
// target is then checked against Config.ArrivalThreshold (see the
// Config.Jitter retry loop below) so an episode never starts already
// "arrived" — see Config.Jitter's own doc comment for why that's a real
// risk once jitter is in play, not a hypothetical one. episodeIndex is
// Reset's own captured episode counter (see its doc comment), passed
// through unchanged for Config.TaskSelector.
//
// Config.TaskSelector now runs first, before any of the cleanup/
// teleport steps below, not after them (its own override is also
// applied immediately here) - moved for TaskOverride.ResetOrigin's own
// sake: a per-episode reset destination has to be known before the
// teleport it affects, not after. TaskSelector itself is a pure
// func(episodeIndex, rng) with no Environment access, so moving its
// *call* is free; the two things that actually depended on the old
// ordering are clearRideVehicle/clearAvoidMob, which clean up the
// *previous* episode's RideVehicleType/AvoidTargetMobType - prevRide/
// prevAvoid below capture those values before the override overwrites
// them, and are passed in explicitly so those two functions no longer
// need to read e.cfg live at all.
func (e *Environment) resetAttempt(ctx context.Context, episodeIndex int) (rl.Observation, error) {
	prevRideVehicleType, prevAvoidTargetMobType := e.cfg.RideVehicleType, e.cfg.AvoidTargetMobType

	// activeResetOrigin is this episode's effective reset destination:
	// TaskOverride.ResetOrigin if this episode's TaskSelector draw set
	// one, otherwise Config's own base ResetOrigin unchanged. Never
	// written back into e.cfg.ResetOrigin itself, so a later episode
	// whose override leaves ResetOrigin nil still falls back to the
	// bot's own normal working area rather than whatever a previous
	// episode's override happened to set.
	activeResetOrigin := e.cfg.ResetOrigin
	// skipAreaReset is this episode's effective TaskOverride.
	// SkipAreaReset (false, cloneArea/clearArea running exactly as
	// before, unless a TaskSelector draw sets it) - see that field's
	// own doc comment.
	skipAreaReset := false
	// skipResetJitter is this episode's effective TaskOverride.
	// SkipResetJitter (false, the jitter loop below running exactly as
	// before, unless a TaskSelector draw sets it) - see that field's
	// own doc comment.
	skipResetJitter := false

	e.recordEpisodeGoal(TaskOverride{}, false)
	if e.cfg.TaskSelector != nil {
		override := e.cfg.TaskSelector(episodeIndex, e.rng)
		e.ApplyTaskOverride(override)
		e.recordEpisodeGoal(override, true)
		if override.ResetOrigin != nil {
			if e.cfg.NoWorldEdits {
				return rl.Observation{}, errNoWorldEditsResetOrigin
			}
			activeResetOrigin = override.ResetOrigin
		}
		skipAreaReset = override.SkipAreaReset
		skipResetJitter = override.SkipResetJitter
	}

	e.cancelInflight()
	e.dismountForReset()
	e.stopSneakForReset()

	// cloneNow: this Reset re-clones the working area (see
	// Config.CloneAreaEvery). Restoring what the clone is about to paste
	// over is wasted work - deferred is that part, put back only if the
	// clone doesn't happen after all.
	cloneNow := !skipAreaReset && e.cfg.CloneAreaFrom != nil && e.cloneDue()
	e.skippedClone = !skipAreaReset && e.cfg.CloneAreaFrom != nil && !cloneNow
	var deferred []pendingRestore
	if e.cfg.NoWorldEdits {
		// Nothing was seeded, and what the bot mined stays mined.
		e.minedBlocks, e.farSeeded = nil, nil
		if journal, ok := e.agent.(SeedJournal); ok {
			journal.TakeReplacedBlocks()
		}
	} else {
		e.clearRideVehicle(ctx, prevRideVehicleType)
		e.clearAvoidMob(ctx, prevAvoidTargetMobType)
		restores := e.takeWorldEditRestores()
		if cloneNow {
			if box, ok := e.cloneVolume(activeResetOrigin); ok {
				restores, deferred = box.split(restores)
			}
		}
		e.applyRestores(ctx, restores)
		e.clearChainDrops(ctx)
	}
	if !skipAreaReset {
		switch {
		case cloneNow:
			if e.cloneArea(ctx, activeResetOrigin) {
				e.clonedOnce, e.resetsSinceClone = true, 0
			} else {
				e.applyRestores(ctx, deferred)
			}
		case e.cfg.CloneAreaFrom == nil:
			e.clearArea(ctx, activeResetOrigin)
		}
	}
	e.chainState, e.chainInv, e.chainTablePlaced, e.chainTableReachable, e.placedAt, e.placeAttempted = chainState{}, chainInventory{}, false, false, nil, false

	pos, yaw, pitch, ok := e.agent.GetPosition()
	if !ok {
		return rl.Observation{}, errPositionUnknown
	}
	x, y, z := pos.X, pos.Y, pos.Z

	if activeResetOrigin != nil {
		resetAgent, ok := e.agent.(ResetAgent)
		if !ok {
			return rl.Observation{}, errResetOriginRequiresResetAgent
		}
		origin := *activeResetOrigin
		if !skipResetJitter {
			for i := range origin {
				origin[i] = e.jitter(origin[i], i)
			}
		}
		if err := resetAgent.TeleportTo(ctx, origin[0], origin[1], origin[2]); err != nil {
			return rl.Observation{}, fmt.Errorf("rlenv: resetting to origin: %w", err)
		}
		pos, yaw, pitch, ok = e.agent.GetPosition()
		if !ok {
			return rl.Observation{}, errPositionUnknown
		}
		x, y, z = pos.X, pos.Y, pos.Z

		// The origin's Y was chosen somewhere else (a captured spawn, a
		// working-area copy of it hundreds of blocks away, an x/z jitter
		// off it) and can be inside terrain here: the bot then suffocates
		// and dies, and its respawn scores as thousands of blocks of
		// "movement". TeleportTo has just waited for this chunk to load,
		// so the terrain is now checkable - if the bot isn't standing
		// somewhere walkable, move it to the nearest Y that is.
		if walkAgent, ok := e.agent.(WalkabilityAgent); ok {
			world, shapeMgr := walkAgent.GetWorld(), walkAgent.BlockShapeManager()
			if world != nil && shapeMgr != nil {
				if snapped, found := groundSnap(world, shapeMgr, x, y, z); found && snapped != y {
					if err := resetAgent.TeleportTo(ctx, x, snapped, z); err != nil {
						return rl.Observation{}, fmt.Errorf("rlenv: moving out of terrain after reset: %w", err)
					}
					pos, yaw, pitch, ok = e.agent.GetPosition()
					if !ok {
						return rl.Observation{}, errPositionUnknown
					}
					x, y, z = pos.X, pos.Y, pos.Z
				}
			}
		}
	}

	e.stepsWithoutObservationChange = 0
	e.consecutiveStepTimeouts = 0
	e.stepsSinceSneakToggle = sneakToggleCooldownSteps
	// x/y/z here already reflect any ResetOrigin teleport/groundSnap above
	// (nothing moves the bot again before this episode's first
	// observation) - this episode's mine-search anchor, see
	// exploredQuadrants' own doc comment.
	e.resetActivationState(x, y, z, true)

	// Must run after the TaskSelector override above (MineTargetBuried/
	// MineTargetBlock/ChainStage for this episode aren't final until
	// then) and after e.mineSearchAnchorX/Y/Z are set above (this
	// episode's clone-area working-area center) — see
	// Config.MemoryResetClearRadius/MemorySeedAccurateProb's own doc
	// comments for what this does and why.
	e.applyMemoryReset(models.V3{X: e.mineSearchAnchorX, Y: e.mineSearchAnchorY, Z: e.mineSearchAnchorZ})

	tx, ty, tz, err := e.resolveGoToTarget(ctx, x, y, z)
	if err != nil {
		return rl.Observation{}, err
	}
	e.targetX, e.targetY, e.targetZ = tx, ty, tz
	e.recordGoalTarget()

	resetGoalX, resetGoalY, resetGoalZ := e.currentGoToTarget()
	e.prevDistance = distance3(x, y, z, resetGoalX, resetGoalY, resetGoalZ)
	e.prevGoToTargetX, e.prevGoToTargetY, e.prevGoToTargetZ = resetGoalX, resetGoalY, resetGoalZ

	e.resolveFlyTarget(x, y, z)

	e.episodeStarted = true

	health, food, saturation, healthKnown := e.agent.Health()
	e.prevHealth, e.prevHealthKnown = health, healthKnown

	// Config.SubgoalSeedSelector's world features go in before the base
	// task's own Seeder, because seedChain clears the inventory - running
	// it after the Seeder would wipe whatever the Seeder handed the bot.
	e.subgoalSeeds = nil
	if err := e.seedSubgoals(ctx, episodeIndex, x, y, z); err != nil {
		return rl.Observation{}, err
	}

	if e.cfg.Seeder != nil {
		seedAgent, ok := e.agent.(SeedAgent)
		if !ok {
			return rl.Observation{}, errSeederRequiresSeedAgent
		}
		// A composite "go there, then mine/craft" episode's mine block or
		// crafting table belongs near the goto target, out of sight of the
		// start - the seeder's near-the-bot placement would defeat the task.
		seedCfg := e.cfg
		if e.seedAtGoal() {
			seedCfg.MineTargetBlock, seedCfg.CraftTargetItem = "", ""
		}
		if err := e.cfg.Seeder(ctx, seedAgent, seedCfg); err != nil {
			return rl.Observation{}, fmt.Errorf("rlenv: episode seeding: %w", err)
		}
		if e.seedAtGoal() {
			if err := e.seedFarTargets(ctx); err != nil {
				return rl.Observation{}, fmt.Errorf("rlenv: episode seeding: %w", err)
			}
			e.recordSubgoalSeed(e.targetX, e.targetY, e.targetZ)
		}
	}

	if err := e.refreshTaskTargets(ctx); err != nil {
		return rl.Observation{}, err
	}
	e.prevAvoidPhi = avoidPhi(e.avoidDangerDistanceNow(x, y, z), avoidProfileFor(e.cfg.AvoidTargetMobType).SafeRadius)
	e.avoidStepsSurvived = 0
	// Reset the sculk warning-level mirror to 0 for the new episode, and
	// baseline the agent-level sequence numbers to whatever they already
	// are, so a shriek/warning sound from before this Reset is never
	// replayed into the new episode by updateSculkWarningLevel.
	e.sculkWarningLevel = 0
	e.sculkLastIncreaseAt = time.Time{}
	e.sculkLastChangeAt = time.Time{}
	_, _, _, _, shriekSeq, _ := e.agent.GetLastSculkShriek()
	e.sculkLastSeenShriekSeq = shriekSeq
	_, _, warningSoundSeq, _ := e.agent.GetLastSculkWarningSound()
	e.sculkLastSeenWarningSoundSeq = warningSoundSeq
	e.baselineTaskCounters(ctx)
	e.markExploredQuadrant(x, y, z)
	obs := e.observeNow(ctx, x, y, z, yaw, pitch, resetGoalX, resetGoalY, resetGoalZ, health, food, saturation, healthKnown)
	// Seed Config.StuckTimeout's baseline with this episode's starting
	// observation, not nil — a bot that's already idle from the very first
	// Step (nothing moved it since Reset) should count toward the timeout
	// starting there, not only once a second Step happens to repeat the
	// first Step's own result. See Step's own use of lastObsValues.
	e.lastObsValues = append(e.lastObsValues[:0], obs.Values...)
	return obs, nil
}

// observeNow builds the observation for the current state outside Step:
// Reset's first observation and BeginSubgoalActivation's post-switch one.
// (goalX, goalY, goalZ) is the goto target the observation measures
// against (currentGoToTarget at the caller's point in time). It reads but
// never mutates per-step state; Step builds its own observation inline
// because it interleaves that with sculk/damage bookkeeping.
func (e *Environment) observeNow(ctx context.Context, x, y, z, yaw, pitch, goalX, goalY, goalZ float64, health float32, food int32, saturation float32, healthKnown bool) rl.Observation {
	obsMineX, obsMineY, obsMineZ, obsMineVisible := e.observationMineTarget()
	unknownDx, unknownDy, unknownDz, unknownValid := e.observationUnknownDirection(x, y, z)
	obsCombatHealth, _ := e.combatTargetHealthNow()
	wardenAnger, wardenRoaring, wardenApplicable := e.wardenAngerAndPose()
	creeperIgnited, creeperIgnitedKnown := e.creeperIgnitedNow(ctx)
	heardWardenX, heardWardenY, heardWardenZ, heardWardenAge, heardWardenKnown := e.heardWardenSoundNow()
	lodestoneX, lodestoneY, lodestoneZ, lodestoneSameDimension, lodestoneKnown := e.lodestoneTargetNow()
	justTookDamageX, justTookDamageZ, justTookDamageHasPosition, justTookDamageHostile, justTookDamageAge, justTookDamageKnown := e.justTookDamageNow()
	obs := buildObservation(x, y, z, yaw, pitch, goalX, goalY, goalZ, health, food, saturation, healthKnown, obsMineX, obsMineY, obsMineZ, obsMineVisible, unknownDx, unknownDy, unknownDz, unknownValid, e.craftReady, e.goToTargetActive(), e.cfg.MineTargetBlock != "", e.cfg.CraftTargetItem != "", e.cfg.NormalizeObservation, e.chainObs(), e.sleepWindowActive, e.timeOfDayTicks, e.timeOfDayKnown, e.sleepX, e.sleepY, e.sleepZ, e.sleepVisible, e.equipReady, e.cfg.EquipTargetItem != "", e.pickupX, e.pickupY, e.pickupZ, e.pickupVisible, e.pickupTaskActive(), e.flyTargetX, e.flyTargetY, e.flyTargetZ, e.cfg.FlyTargetActive, e.agent.IsGliding(), e.agent.IsEquipped(elytraItemName), e.rideX, e.rideY, e.rideZ, e.rideVisible, e.mounted, e.cfg.RideVehicleType != "", e.combatX, e.combatY, e.combatZ, obsCombatHealth, e.combatVisible, e.cfg.CombatTargetMobType != "", e.placeStandaloneReady(), e.cfg.ChainStage == 0 && e.cfg.PlaceTargetItem != "", e.followTargetVisible, e.followed, e.cfg.FollowTargetPlayerName != "", e.creeperX, e.creeperY, e.creeperZ, e.creeperVisible, e.cfg.CreeperGunpowderActive, e.spearX, e.spearY, e.spearZ, e.spearVisible, e.cfg.SpearChargeTargetMobType != "", e.maceX, e.maceY, e.maceZ, e.maceVisible, e.cfg.MaceSmashTargetMobType != "", e.portalX, e.portalY, e.portalZ, e.portalVisible, e.cfg.PortalSearchRadius > 0, e.portalFrame.IgnitionBlock.X, e.portalFrame.IgnitionBlock.Y, e.portalFrame.IgnitionBlock.Z, e.portalFrameVisible, e.cfg.LightPortalSearchRadius > 0, e.craftIngredientX, e.craftIngredientY, e.craftIngredientZ, e.craftIngredientValid, e.placeIngredientX, e.placeIngredientY, e.placeIngredientZ, e.placeIngredientValid, e.pillarUpReadyNow(), e.cfg.PillarUpTargetItem != "", e.agent.IsSneaking(), e.avoidX, e.avoidY, e.avoidZ, e.avoidVisible, e.cfg.AvoidTargetMobType != "", wardenAnger, wardenRoaring, wardenApplicable, heardWardenX, heardWardenY, heardWardenZ, heardWardenAge, heardWardenKnown, lodestoneX, lodestoneY, lodestoneZ, lodestoneSameDimension, lodestoneKnown, e.vaultX, e.vaultY, e.vaultZ, e.vaultVisible, e.agent.IsEquipped(vaultKeyItemName), e.cfg.UnlockVaultSearchRadius > 0, e.trialSpawnerX, e.trialSpawnerY, e.trialSpawnerZ, e.trialSpawnerVisible, e.cfg.TrialSpawnerSearchRadius > 0, e.avoidMuffledNow(x, y, z), e.sculkWarningLevelNormNow(), creeperIgnited, creeperIgnitedKnown, justTookDamageX, justTookDamageZ, justTookDamageHasPosition, justTookDamageHostile, justTookDamageAge, justTookDamageKnown)
	return e.appendInventoryObservation(obs)
}

// appendInventoryObservation completes buildObservation's frozen head
// (indices 0-134) with the inventory block and the tail - the full
// observation layout documented on observationSize.
func (e *Environment) appendInventoryObservation(obs rl.Observation) rl.Observation {
	if len(obs.Values) != InventoryFlagIndex {
		// A feature was added to (or removed from) the frozen head; it
		// belongs in tailObservation instead (see observationSize).
		panic(fmt.Sprintf("rlenv: observation head has %d features, want exactly %d - add new features to the tail", len(obs.Values), InventoryFlagIndex))
	}
	values := make([]float32, observationSize)
	copy(values, obs.Values)
	if encoder, ok := e.agent.(InventoryObservationAgent); ok {
		encoder.EncodeInventoryObservation(values[InventoryFlagIndex:TailObservationIndex])
	}
	tail := e.tailObservation()
	if len(tail) != tailObservationSize {
		panic(fmt.Sprintf("rlenv: tail observation has %d features, want %d", len(tail), tailObservationSize))
	}
	copy(values[TailObservationIndex:], tail)
	obs.Values = values
	return obs
}

// tailObservation returns the features added after the M7 inventory
// block, in index order from TailObservationIndex - exactly
// tailObservationSize of them. Empty until the first such feature: add it
// here (and bump tailObservationSize), never to buildObservation's head.
func (e *Environment) tailObservation() []float32 {
	return e.goalObservation()
}

// resolveGoToTarget computes the goto target for the active task (e.cfg's
// TargetOffset, jittered) relative to (x, y, z), ground-snapping/repairing
// it when the agent can report terrain. Shared by resetAttempt and
// BeginSubgoalActivation, so a mid-episode activation's target goes
// through exactly the same checks a Reset-time one does. It does not
// write e.targetX/Y/Z; the caller does.
func (e *Environment) resolveGoToTarget(ctx context.Context, x, y, z float64) (tx, ty, tz float64, err error) {
	targetOffset := e.cfg.TargetOffset
	for i := range targetOffset {
		targetOffset[i] = e.jitter(targetOffset[i], i)
	}

	// Ground-snap/repair the computed target if the live agent can tell us
	// about terrain (WalkabilityAgent) and the goto task is actually active
	// this episode — skipped when GoToTargetDisabled, since an inactive
	// goto task's target is never walked to and checking it would just be
	// wasted work (and could spuriously error a mine/craft-only episode
	// whose TargetOffset happens to be unset/zero). See
	// findWalkableTarget's own doc comment (walkability.go) for the bug
	// this closes: TargetOffset is a flat 3D offset with no idea what
	// terrain is at the far end, so on real (non-flat) worlds it can land
	// somewhere the pathfinder can never reach, silently producing a
	// zero-progress episode instead of a loud error.
	walkAgent, checkWalkability := e.agent.(WalkabilityAgent)
	checkWalkability = checkWalkability && !e.cfg.GoToTargetDisabled
	jitterActive := e.cfg.Jitter != ([3]float64{})

	// walkabilityCtx bounds the *whole* retry loop below with one
	// aggregate deadline, not just each individual reachable() call.
	// Without this, the loop's own worst case is maxJitterRetries drawn
	// targets, each potentially sweeping up to (2*horizontalSearchRadius+1)^2-1
	// ring candidates (findWalkableTarget), each candidate's own
	// reachable() bounded only by reachabilityCheckTimeout in isolation —
	// 20 * 80 * 3s ≈ 81 minutes in the worst case, with nothing to stop
	// it short of that. Confirmed live against a shared-server training
	// run's deliberately-flattened world: nearly every nearby column
	// trivially passes findWalkableTarget's cheap groundSnap check, so a
	// bot whose actual position is (for whatever reason) reachability-
	// disconnected from its own surroundings burns the full per-candidate
	// timeout on every single one of them, repeatedly, well past what a
	// single Reset call should ever cost — see
	// docs/bugs/reset-walkability-retry-storm.md. context.WithTimeout's
	// own "earlier of the two deadlines" semantics mean reachable's
	// existing per-candidate context.WithTimeout(ctx, ...) call
	// automatically inherits whichever fires first, so no other code path
	// needs to change to get this bound enforced.
	walkabilityCtx := ctx
	if checkWalkability {
		var cancelWalkabilityCtx context.CancelFunc
		walkabilityCtx, cancelWalkabilityCtx = context.WithTimeout(ctx, resetWalkabilityBudget)
		defer cancelWalkabilityCtx()
	}

	// Draw (and, if Jitter is active, redraw) a target offset until one
	// both clears ArrivalThreshold and — if checkWalkability — passes
	// findWalkableTarget, or maxJitterRetries is exhausted. Both checks
	// share one retry budget: each is just "this particular draw didn't
	// work out, try another," not fundamentally different problems, and a
	// bad Config (offset/terrain combination with no usable draw at all)
	// should still fail loudly rather than retrying forever either way.
	// Without Jitter there's no randomness to retry with, so a single
	// deterministic attempt is definitive — matches pre-retry-loop
	// behavior exactly.
	tooClose, walkableFound := false, true
	for attempt := 0; ; attempt++ {
		tx = x + targetOffset[0]
		ty = y + targetOffset[1]
		tz = z + targetOffset[2]

		tooClose = jitterActive && distance3(x, y, z, tx, ty, tz) <= e.cfg.ArrivalThreshold
		walkableFound = true
		if !tooClose && checkWalkability {
			var wx, wy, wz float64
			if e.seedAtGoal() {
				wx, wy, wz, walkableFound = findGroundedTarget(walkabilityCtx, walkAgent, tx, ty, tz)
			} else {
				wx, wy, wz, walkableFound = findWalkableTarget(walkabilityCtx, walkAgent, e.agent, tx, ty, tz)
			}
			if walkableFound {
				tx, ty, tz = wx, wy, wz
			}
			if !walkableFound && walkabilityCtx.Err() != nil {
				return 0, 0, 0, fmt.Errorf("rlenv: walkability retry loop exceeded its %s aggregate time budget on attempt %d/%d (last tried (%.1f,%.1f,%.1f)) — check Config.TargetOffset/Jitter/terrain, or whether the bot's own position is reachability-disconnected from its surroundings", resetWalkabilityBudget, attempt, maxJitterRetries, tx, ty, tz)
			}
		}
		if !tooClose && walkableFound {
			break
		}
		if !jitterActive {
			return 0, 0, 0, fmt.Errorf("rlenv: no walkable+reachable cell found near goto target (%.1f,%.1f,%.1f) within %d blocks vertically / %d horizontally — check Config.TargetOffset/terrain", tx, ty, tz, verticalSearchRadius, horizontalSearchRadius)
		}
		if attempt >= maxJitterRetries {
			if tooClose {
				return 0, 0, 0, fmt.Errorf("rlenv: %d consecutive jittered targets landed within ArrivalThreshold (%.2f) of the reset position — check Config.TargetOffset/Jitter/ArrivalThreshold", maxJitterRetries, e.cfg.ArrivalThreshold)
			}
			return 0, 0, 0, fmt.Errorf("rlenv: %d consecutive jittered targets found no walkable+reachable cell (last tried (%.1f,%.1f,%.1f)) within %d blocks vertically / %d horizontally — check Config.TargetOffset/Jitter/terrain", maxJitterRetries, tx, ty, tz, verticalSearchRadius, horizontalSearchRadius)
		}
		targetOffset = e.cfg.TargetOffset
		for i := range targetOffset {
			targetOffset[i] = e.jitter(targetOffset[i], i)
		}
	}
	return tx, ty, tz, nil
}

// craftCountNow returns the bot's current held count of
// Config.CraftTargetItem (see LiveAgent.InventoryCount), or 0 if
// Config.CraftTargetItem is unset — mirrors refreshMineTarget's
// empty-target handling.
func (e *Environment) craftCountNow() int {
	if e.cfg.CraftTargetItem == "" {
		return 0
	}
	return e.agent.InventoryCount(e.cfg.CraftTargetItem)
}

// craftReadyNow reports whether Environment's currently configured craft
// target (if any) looks assembleable right now (see LiveAgent.Craftable),
// or false if Config.CraftTargetItem is unset. With Config.CraftSearchRadius
// set it additionally requires a crafting table visible within that radius,
// so a table further away can't be crafted at (see that field for why).
func (e *Environment) craftReadyNow(ctx context.Context) bool {
	if e.cfg.ChainStage > 0 {
		return e.chainCraftTarget() != ""
	}
	if e.cfg.CraftTargetItem == "" {
		return false
	}
	if !e.agent.Craftable(e.cfg.CraftTargetItem) {
		return false
	}
	if e.cfg.CraftSearchRadius <= 0 {
		return true
	}
	// A search error is treated as "no table in range" rather than failing
	// the step: the next step searches again, and mining's equivalent
	// (refreshMineTarget) only fails on errors that mean the world isn't
	// ready, which Reset and Step have already surfaced by this point.
	if r, ok := e.agent.(CraftingTableRangeAgent); ok {
		return r.CraftingTableInRange(ctx, e.cfg.CraftSearchRadius)
	}
	_, _, _, found, err := e.agent.FindVisibleBlock(ctx, craftingTableBlock, e.cfg.CraftSearchRadius)
	return err == nil && found
}

// CraftingTableRangeAgent is an Agent that can also find a crafting table
// out of sight (one it remembers and the loaded world still shows), the
// same way its craft action does - so craftReady doesn't read false for a
// bot down a shaft beside the table it just used. Optional: a plain Agent
// falls back to FindVisibleBlock.
type CraftingTableRangeAgent interface {
	CraftingTableInRange(ctx context.Context, radius int) bool
}

// craftingTableBlock is the block Config.CraftSearchRadius looks for.
const craftingTableBlock = "minecraft:crafting_table"

// refreshCraftIngredientMemory updates craftIngredientX/Y/Z/Valid for
// Config.CraftTargetItem, per docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md
// Parts 1-3 and the observation's own craftIngredientDx/Dy/Dz/Valid doc
// comment (observation.go). No-op (leaves the cached fields at their
// current values, resetting them to zero/false first) unless
// Config.UseCraftIngredientMemory is true, CraftTargetItem is set,
// craftReady is already false (no point pointing at an ingredient when
// the craft is already assembleable), and the live agent implements
// IngredientMemoryAgent — matches this project's existing "an agent
// that doesn't support an optional capability is left alone, not failed
// over" convention (BuriedTargetAgent/TimeOfDayAgent above). Call this
// after e.craftReady is set (craftReadyNow), both at Reset and at Step,
// mirroring refreshMineTarget/craftReadyNow's own call order.
func (e *Environment) refreshCraftIngredientMemory(_ context.Context) {
	e.craftIngredientX, e.craftIngredientY, e.craftIngredientZ, e.craftIngredientValid = 0, 0, 0, false

	if !e.cfg.UseCraftIngredientMemory || e.cfg.CraftTargetItem == "" || e.craftReady {
		return
	}
	locator, ok := e.agent.(IngredientMemoryAgent)
	if !ok {
		return
	}
	pos, found, err := locator.NearestIngredientLocation(e.cfg.CraftTargetItem)
	if err != nil || !found {
		return
	}
	e.craftIngredientX, e.craftIngredientY, e.craftIngredientZ, e.craftIngredientValid = pos.X, pos.Y, pos.Z, true
}

// refreshPlaceIngredientMemory is refreshCraftIngredientMemory's exact
// counterpart for the standalone-placement task, per
// docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md Parts 1-3 and the
// observation's own placeIngredientDx/Dy/Dz/Valid doc comment
// (observation.go). No-op (leaves the cached fields at zero/false) unless
// Config.UsePlaceIngredientMemory is true, Config.ChainStage == 0,
// PlaceTargetItem is set, placeStandaloneReady() is already false (no
// point pointing at an item the bot already holds), and the live agent
// implements IngredientMemoryAgent. PlaceTargetItem itself has no recipe
// in the common case, so NearestIngredientLocation effectively just looks
// up a remembered-and-unreserved sighting of the item directly — see
// IngredientMemoryAgent's own doc comment.
func (e *Environment) refreshPlaceIngredientMemory(_ context.Context) {
	e.placeIngredientX, e.placeIngredientY, e.placeIngredientZ, e.placeIngredientValid = 0, 0, 0, false

	if !e.cfg.UsePlaceIngredientMemory || e.cfg.ChainStage != 0 || e.cfg.PlaceTargetItem == "" || e.placeStandaloneReady() {
		return
	}
	locator, ok := e.agent.(IngredientMemoryAgent)
	if !ok {
		return
	}
	pos, found, err := locator.NearestIngredientLocation(e.cfg.PlaceTargetItem)
	if err != nil || !found {
		return
	}
	e.placeIngredientX, e.placeIngredientY, e.placeIngredientZ, e.placeIngredientValid = pos.X, pos.Y, pos.Z, true
}

// gunpowderCountNow returns the bot's current held count of
// "minecraft:gunpowder" (see LiveAgent.InventoryCount), or 0 if
// Config.CreeperGunpowderActive is false — mirrors craftCountNow's
// empty-target handling, except gated on the task's own active flag
// rather than an item-name field (there is none — see
// Config.CreeperGunpowderActive's own doc comment).
func (e *Environment) gunpowderCountNow() int {
	if !e.cfg.CreeperGunpowderActive {
		return 0
	}
	return e.agent.InventoryCount(creeperGunpowderItemName)
}

// elytraItemName is the item ActionFlyTo's legality/observation checks
// (LiveAgent.IsEquipped/agent.FlyTo itself) require worn — the one and
// only item Flight cares about, so it's a fixed constant, not a Config
// field (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 3).
const elytraItemName = "minecraft:elytra"

// creeperGunpowderMobType is the entity type
// ActionKillCreeperForGunpowder's legality/observation checks search for —
// the method itself is hardcoded to creepers by design (see
// Config.CreeperGunpowderActive's own doc comment), so this is a fixed
// constant, not a Config field, mirroring elytraItemName's own reasoning.
const creeperGunpowderMobType = "minecraft:creeper"

// creeperGunpowderWeaponName mirrors agent's own unexported
// combatSeedWeapon constant (agent/rl_seed.go) — this package can't
// import that directly (unexported, different package), so the value is
// duplicated here deliberately, the same way elytraItemName duplicates
// agent.elytraItemName's own value rather than importing it.
// ActionKillCreeperForGunpowder's legality requires this exact item
// equipped, matching agent.validateCreeperWeapon's own real requirement
// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 5).
const creeperGunpowderWeaponName = "minecraft:iron_sword"

// creeperGunpowderItemName is the item gunpowderCountNow's InventoryCount
// check and reward.go's creeperGunpowderRewardBonus delta watch — the
// drop agent.KillCreeperForGunpowder collects.
const creeperGunpowderItemName = "minecraft:gunpowder"

// spearChargeWeaponName mirrors agent's own unexported spearSeedWeapon
// constant (agent/rl_seed.go) — this package can't import that directly
// (unexported, different package), so the value is duplicated here
// deliberately, the same reasoning creeperGunpowderWeaponName's own doc
// comment gives for duplicating combatSeedWeapon.
// ActionSpearChargeWithApproach's dispatch/legality both require this
// exact item equipped (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item
// 6).
const spearChargeWeaponName = "minecraft:iron_spear"

// spearChargeHoldDuration/engagedDuration/tiredDuration/minSpeed/
// minAlignment are fixed constants ActionSpearChargeWithApproach's
// dispatch passes through to agent.SpearChargeAtWithApproach — not
// exposed as continuous Config knobs for a first pass, matching
// combatSeedWeapon/flySeedRocketCount's own "fixed constant, not a
// policy parameter" precedent (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
// item 6). engagedDuration/tiredDuration feed
// combat.SpearChargeProfile.StageAt; holdDuration is chosen to land
// within the engaged stage (full damage/knockback/dismount, see
// combat.ContactOutcome) rather than tired/disengaged. minSpeed/
// minAlignment are passed through to agent.SpearChargeAt's own
// ChargeEligible check, which — as that method's own doc comment notes —
// currently only verifies the caller-supplied values against themselves,
// not real measured motion, so their exact magnitude has no live-gameplay
// effect yet; kept non-zero/positive only to stay within
// combat.SpearAttackRequest.Validate's own bounds.
const (
	spearChargeHoldDuration    = 400 * time.Millisecond
	spearChargeEngagedDuration = 500 * time.Millisecond
	spearChargeTiredDuration   = 1000 * time.Millisecond
	spearChargeMinSpeed        = 0.05
	spearChargeMinAlignment    = 0.9
)

// maceSmashWeaponName mirrors agent's own unexported maceSeedWeapon
// constant (agent/rl_seed.go) — this package can't import that directly,
// same reasoning as spearChargeWeaponName's own doc comment.
// ActionMaceSmashWithApproach's dispatch/legality both require this exact
// item equipped (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 7).
const maceSmashWeaponName = "minecraft:mace"

// equipReadyNow reports whether Config.EquipTargetItem (if any) is
// currently equipped (see LiveAgent.IsEquipped), or false if it's unset —
// mirrors craftReadyNow's empty-target handling.
func (e *Environment) equipReadyNow() bool {
	if e.cfg.EquipTargetItem == "" {
		return false
	}
	return e.agent.IsEquipped(e.cfg.EquipTargetItem)
}

// pillarUpReadyNow reports whether Config.PillarUpTargetItem (if any) is
// currently held in any quantity (see LiveAgent.InventoryCount) — the
// pillar-task analogue of equipReadyNow, except with no cached field or
// reward-delta counterpart: see Config.PillarUpTargetItem's own doc
// comment for why a successful pillar has no dedicated reward transition
// to detect here, only this observation-time readiness check.
func (e *Environment) pillarUpReadyNow() bool {
	if e.cfg.PillarUpTargetItem == "" {
		return false
	}
	return e.agent.InventoryCount(e.cfg.PillarUpTargetItem) > 0
}

// pickupCountNow returns the bot's current held count of
// Config.PickupTargetItem (see LiveAgent.InventoryCount), or 0 if
// Config.PickupTargetItem is unset — mirrors craftCountNow's
// empty-target handling.
func (e *Environment) pickupCountNow() int {
	if e.cfg.PickupTargetItem == "" {
		return 0
	}
	return e.agent.InventoryCount(e.cfg.PickupTargetItem)
}

// placeCountNow returns the bot's current held count of
// Config.PlaceTargetItem, or 0 if it's unset or a chain episode is active
// (which keeps its own existing placement tracking) — mirrors
// pickupCountNow's empty-target handling.
// placeStandaloneReady reports whether this episode's standalone placement
// task (Config.PlaceTargetItem, outside a chain episode) is currently
// attemptable — holding at least one of the target item. Shared by
// actionLegal and buildObservation so the two can't drift apart
// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 2).
func (e *Environment) placeStandaloneReady() bool {
	return e.cfg.ChainStage == 0 && e.cfg.PlaceTargetItem != "" && e.agent.InventoryCount(e.cfg.PlaceTargetItem) > 0
}

func (e *Environment) placeCountNow() int {
	if e.cfg.ChainStage > 0 || e.cfg.PlaceTargetItem == "" {
		return 0
	}
	return e.agent.InventoryCount(e.cfg.PlaceTargetItem)
}

// pickupTaskActive reports whether this episode poses a pickup task at
// all, either named (Config.PickupTargetItem) or unnamed
// (Config.PickupAnyItem) — shared by actionLegal and both buildObservation
// call sites so the two conditions can't drift apart (docs/plans/
// RL_ACTION_SPACE_EXPANSION_III.md item 1).
func (e *Environment) pickupTaskActive() bool {
	return e.cfg.PickupTargetItem != "" || e.cfg.PickupAnyItem
}

// refreshPickupTarget re-resolves the nearest currently-visible instance of
// Config.PickupTargetItem (or, for Config.PickupAnyItem, the nearest visible
// item of any content) and stores it (with its entity ID) into
// e.pickupEntityID/pickupX/Y/Z/pickupVisible, for observation/dispatch
// purposes — the pickup-task analogue of refreshMineTarget (see its own doc
// comment for why this is called once at Reset and once per Step, reading
// the *previous* call's cached result as "before this step" state). Leaves
// e.pickupVisible=false without error if neither field is set or nothing
// matching is currently visible; only a genuine
// FindNearestVisibleItemOfType/FindNearestVisibleItem error is returned.
func (e *Environment) refreshPickupTarget(ctx context.Context) error {
	switch {
	case e.cfg.PickupTargetItem != "":
		id, x, y, z, found, err := e.agent.FindNearestVisibleItemOfType(ctx, e.cfg.PickupTargetItem, float64(e.cfg.PickupSearchRadius))
		if err != nil {
			return fmt.Errorf("rlenv: resolving pickup target: %w", err)
		}
		e.pickupEntityID, e.pickupX, e.pickupY, e.pickupZ, e.pickupVisible = id, x, y, z, found
	case e.cfg.PickupAnyItem:
		// FindNearestVisibleItem is the unfiltered predecessor
		// FindNearestVisibleItemOfType was built on top of — still here,
		// never removed, exactly what "any item" needs (docs/plans/
		// RL_ACTION_SPACE_EXPANSION_III.md item 1).
		id, x, y, z, found, err := e.agent.FindNearestVisibleItem(ctx, float64(e.cfg.PickupSearchRadius))
		if err != nil {
			return fmt.Errorf("rlenv: resolving pickup target (any item): %w", err)
		}
		e.pickupEntityID, e.pickupX, e.pickupY, e.pickupZ, e.pickupVisible = id, x, y, z, found
	default:
		e.pickupEntityID, e.pickupX, e.pickupY, e.pickupZ, e.pickupVisible = 0, 0, 0, 0, false
	}
	return nil
}

// refreshRideTarget re-resolves the nearest currently-visible instance of
// Config.RideVehicleType and stores it (with its entity ID) into
// e.rideEntityID/rideX/Y/Z/rideVisible — the ride-task analogue of
// refreshMineTarget/refreshPickupTarget. Leaves e.rideVisible=false
// without error if Config.RideVehicleType is unset or nothing matching is
// currently visible; only a genuine FindNearestVisibleEntityOfType error
// is returned.
func (e *Environment) refreshRideTarget(ctx context.Context) error {
	if e.cfg.RideVehicleType == "" {
		e.rideEntityID, e.rideX, e.rideY, e.rideZ, e.rideVisible = 0, 0, 0, 0, false
		return nil
	}
	id, x, y, z, found, err := e.agent.FindNearestVisibleEntityOfType(ctx, e.cfg.RideVehicleType, float64(e.cfg.RideSearchRadius))
	if err != nil {
		return fmt.Errorf("rlenv: resolving ride target: %w", err)
	}
	e.rideEntityID, e.rideX, e.rideY, e.rideZ, e.rideVisible = id, x, y, z, found
	return nil
}

// refreshCombatTarget re-resolves the nearest currently-visible instance
// of Config.CombatTargetMobType and stores it (with its entity ID) into
// e.combatEntityID/combatX/Y/Z/combatVisible — the combat-task analogue
// of refreshRideTarget. Leaves e.combatVisible=false without error if
// Config.CombatTargetMobType is unset or nothing matching is currently
// visible; only a genuine FindNearestVisibleEntityOfType error is
// returned.
func (e *Environment) refreshCombatTarget(ctx context.Context) error {
	if e.cfg.CombatTargetMobType == "" {
		e.combatEntityID, e.combatX, e.combatY, e.combatZ, e.combatVisible = 0, 0, 0, 0, false
		return nil
	}
	radius := e.cfg.CombatRadius
	if radius <= 0 {
		radius = DefaultConfig().CombatRadius
	}
	id, x, y, z, found, err := e.agent.FindNearestVisibleEntityOfType(ctx, e.cfg.CombatTargetMobType, radius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving combat target: %w", err)
	}
	e.combatEntityID, e.combatX, e.combatY, e.combatZ, e.combatVisible = id, x, y, z, found
	return nil
}

// refreshAvoidTarget re-resolves the nearest currently-visible instance of
// Config.AvoidTargetMobType and stores it (with its entity ID) into
// e.avoidEntityID/avoidX/Y/Z/avoidVisible — the avoid-task analogue of
// refreshCombatTarget, same caching shape and same LOS-gated semantics.
// Deliberately does no bot-relative distance math itself (unlike a naive
// reading of combat's own shape might suggest) — that happens separately,
// in avoidDangerDistanceNow, where the bot's own current position is
// already in scope at both call sites, and where the per-mob
// avoidProfiles.VisibilityGated setting decides whether this LOS-gated
// result is even the right distance to use at all (see that function's
// own doc comment). Leaves e.avoidVisible=false without error if
// Config.AvoidTargetMobType is unset or nothing matching is currently
// visible; only a genuine FindNearestVisibleEntityOfType error is
// returned.
func (e *Environment) refreshAvoidTarget(ctx context.Context) error {
	if e.cfg.AvoidTargetMobType == "" {
		e.avoidEntityID, e.avoidX, e.avoidY, e.avoidZ, e.avoidVisible = 0, 0, 0, 0, false
		return nil
	}
	radius := e.cfg.AvoidRadius
	if radius <= 0 {
		radius = DefaultConfig().AvoidRadius
	}
	id, x, y, z, found, err := e.agent.FindNearestVisibleEntityOfType(ctx, e.cfg.AvoidTargetMobType, radius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving avoid target: %w", err)
	}
	e.avoidEntityID, e.avoidX, e.avoidY, e.avoidZ, e.avoidVisible = id, x, y, z, found
	return nil
}

// avoidDangerDistanceNow returns the distance that should count toward the
// avoid task's own Φ/failure check (see reward.go's avoidPhi and this
// package's Step) for the currently-cached avoid target — distinct from,
// and deliberately never merged with, avoidX/Y/Z/avoidVisible, which stay
// LOS-gated regardless of the mob's own avoidProfiles entry, since those
// feed only the observation vector (observation.go's avoidDx/Dy/Dz/
// avoidVisible). A real player can't perceive an unseen mob's exact
// position just because that mob's own attack happens to ignore walls —
// the same reasoning docs/plans/27-stealth-avoidance-task-kind.md's own
// gap-3 correction already established for a Warden's ANGER/Pose through a
// wall applies here too, to position itself, not just to Phase B2's
// Warden-specific fields. x, y, z is the bot's own current position —
// whatever local the call site already has in scope (Step's own x, y, z,
// read before buildObservation; Reset's own position read).
func (e *Environment) avoidDangerDistanceNow(x, y, z float64) float64 {
	if e.cfg.AvoidTargetMobType == "" {
		return math.Inf(1)
	}
	if e.avoidVisible {
		dx, dy, dz := e.avoidX-x, e.avoidY-y, e.avoidZ-z
		return math.Sqrt(dx*dx + dy*dy + dz*dz)
	}
	profile := avoidProfileFor(e.cfg.AvoidTargetMobType)
	if profile.VisibilityGated {
		// Not visible, and cover counts for this mob type: not dangerous.
		return math.Inf(1)
	}
	// Not visible, but walls don't help against this mob type (Vex-style):
	// fall back to a raw, non-LOS lookup via the same two already-
	// interface-exposed calls agent.SeedEntity chains internally
	// (GetEntityTypeID then FindNearestEntityByType).
	typeID, ok := e.agent.GetEntityTypeID(e.cfg.AvoidTargetMobType)
	if !ok {
		return math.Inf(1)
	}
	if _, dist, found := e.agent.FindNearestEntityByType(typeID, x, y, z, false); found {
		return dist
	}
	return math.Inf(1)
}

// wardenAngerAndPose returns the currently-cached avoid target's
// CLIENT_ANGER_LEVEL and whether its current Pose is "roaring" - Phase B2's
// anger/pose observation reads (docs/plans/27-stealth-avoidance-task-kind.md,
// local to mc-rsi-trainer and untracked). Always (0, false) unless
// e.avoidVisible is also true AND Config.AvoidTargetMobType resolves to the
// Warden specifically - this directly implements the 2026-12-08
// line-of-sight correction in that plan's gap-3 resolution: never gate
// Warden-specific tracked state on mere tracking-range presence, only on
// the same LOS check avoidDx/Dy/Dz already uses (e.avoidVisible itself,
// since it's already "is the currently-cached avoid target ID visible
// right now," no separate HasLineOfSight call needed).
func (e *Environment) wardenAngerAndPose() (anger int32, roaring, applicable bool) {
	if !e.avoidVisible || !isWardenMobType(e.cfg.AvoidTargetMobType) {
		return 0, false, false
	}
	anger, _ = e.agent.GetWardenAnger(e.avoidEntityID)
	poseName, _ := e.agent.GetEntityPoseName(e.avoidEntityID)
	return anger, poseName == "roaring", true
}

// heardWardenSoundNow returns the position and age (seconds) of the most
// recently heard Warden roar/sonic-boom/attack-impact sound - Phase B2's
// heard-bearing/staleness observation feature. Deliberately not gated on
// avoidVisible or Config.AvoidTargetMobType at all: hearing doesn't require
// seeing or even targeting a Warden this episode, matching
// agent.GetLastHeardWardenSound's own doc comment.
func (e *Environment) heardWardenSoundNow() (x, y, z, secondsAgo float64, known bool) {
	return e.agent.GetLastHeardWardenSound()
}

// justTookDamageNow returns the horizontal position (x/z - y is never
// resolved, see agent.GetLastDamageEvent's own doc comment), whether a
// position resolved at all, whether it classified as hostile, and age
// (seconds) of the most recent damage this bot took - a fully ambient
// signal, deliberately not gated on any task Kind or Config field at
// all, the same way heardWardenSoundNow isn't (docs/plans/
// 34-sudden-damage-interrupt.md, mc-rsi-trainer, local/untracked;
// docs/plans/33-ambient-vs-task-gated-observation-signals.md's own
// recommendation).
func (e *Environment) justTookDamageNow() (x, z float64, hasPosition, hostile bool, secondsAgo float64, known bool) {
	x, _, z, hasPosition, hostile, secondsAgo, known = e.agent.GetLastDamageEvent()
	return x, z, hasPosition, hostile, secondsAgo, known
}

// avoidThrowTarget resolves ActionThrowSnowball's target coordinates and
// whether throwing is legal right now - docs/plans/
// 29-ancient-city-readiness.md (local to mc-rsi-trainer, untracked) gap
// 4's resolved design, corrected 2026-12-08: never feed the raw tracked
// avoid-target position in by default, the same reasoning avoidDx/Dy/Dz's
// own LOS-gating already uses for the observation vector - that would let
// the policy throw a perfectly-aimed snowball at a mob it has no
// legitimate sense of, an aim-bot-equivalent exploit via the action space
// instead of the observation space.
//  1. e.avoidVisible (the same LOS-gated cache avoidDx/Dy/Dz already use):
//     throw at the real, currently-visible e.avoidX/Y/Z - an accurate
//     throw, matching a player who can see what they're aiming at.
//  2. Otherwise, for a Warden specifically, fall back to the staleness-
//     aware heard-bearing pair (heardWardenSoundNow, the same source
//     avoidHeardWardenDx/Dy/Dz already read), capped at
//     wardenHeardAgeCapSeconds - a genuine "throw blind toward where I
//     last heard something" action: ThrowProjectileAt's own ballistic
//     simulation (agent/trajectory.go's FindValidTrajectory) tries both a
//     flat and a lob arc, so this can clear a short wall the same way a
//     real player's blind throw could, but is just as likely to miss if
//     the Warden has moved since that sound - honest behavior for stale
//     directional information, not a shortcoming to fix.
//  3. Otherwise there's no legitimate target at all - illegal, not a
//     fallback to the raw tracked position.
func (e *Environment) avoidThrowTarget() (x, y, z float64, ok bool) {
	if e.cfg.AvoidTargetMobType == "" {
		return 0, 0, 0, false
	}
	if e.avoidVisible {
		return e.avoidX, e.avoidY, e.avoidZ, true
	}
	if isWardenMobType(e.cfg.AvoidTargetMobType) {
		if hx, hy, hz, age, known := e.heardWardenSoundNow(); known && age <= wardenHeardAgeCapSeconds {
			return hx, hy, hz, true
		}
	}
	return 0, 0, 0, false
}

// avoidMuffledNow reports whether the bot's own current feet block (at
// the already-floored x, y, z this Step/Reset is using for every other
// self-position read) is wool - docs/plans/29-ancient-city-readiness.md
// (local to mc-rsi-trainer, untracked) gap 2's resolved design. See
// isWoolBlockName's own doc comment for why this is a block-name suffix
// check, not a full tag-registry lookup. Deliberately ungated on
// Config.AvoidTargetMobType - see avoidMuffled's own doc comment in
// observation.go for why this field is computed regardless of which task
// (if any) is active this episode.
func (e *Environment) avoidMuffledNow(x, y, z float64) bool {
	return isWoolBlockName(e.agent.BlockNameAt(int(x), int(y), int(z)))
}

// creeperIgnitedScanRadius bounds creeperIgnitedNow's own
// FindNearestVisibleEntityOfType search - docs/plans/
// 31-cross-task-mob-reactivity.md Part 5, local to mc-rsi-trainer and
// untracked. Matches this codebase's own CombatRadius/AvoidRadius/
// CreeperGunpowderRadius/SpearChargeRadius/MaceSmashRadius default (16,
// see DefaultConfig's own doc comments) rather than inventing a new
// number.
const creeperIgnitedScanRadius = 16

// creeperIgnitedNow reports whether the nearest visible creeper within
// creeperIgnitedScanRadius is currently ignited (hissing/swelling,
// roughly the ~1.5s before it detonates) - an ambient signal, computed
// unconditionally every Reset/Step regardless of task Kind, following the
// heardWarden/lodestone precedent docs/plans/
// 33-ambient-vs-task-gated-observation-signals.md names (local to
// mc-rsi-trainer and untracked), not gated on Config.CreeperGunpowderActive
// the way the existing creeperX/Y/Z/creeperVisible fields already are -
// those stay task-gated, this is a separate, parallel read of the same
// kind of entity for a different purpose. known is false when no creeper
// is currently visible within range, or one is visible but the server
// hasn't sent its IGNITED metadata yet - same zero-value-disambiguation
// shape as heardWardenKnown/lodestoneKnown.
func (e *Environment) creeperIgnitedNow(ctx context.Context) (ignited, known bool) {
	entityID, _, _, _, found, err := e.agent.FindNearestVisibleEntityOfType(ctx, "minecraft:creeper", creeperIgnitedScanRadius)
	if err != nil || !found {
		return false, false
	}
	return e.agent.GetCreeperIgnited(entityID)
}

// sculkShriekDetectRadiusBlocks/sculkWarnIncreaseCooldownSeconds/
// sculkWarnWardenRangeBlocks/sculkWarnDecreaseCooldownSeconds mirror
// vanilla SculkShriekerWarningManager's own constants (docs/plans/
// 29-ancient-city-readiness.md's "Resolved" section, local to
// mc-rsi-trainer and untracked, gap 1) - 200 ticks/10s, 48 blocks, 12000
// ticks/10min, converted to real-time seconds to match this codebase's
// own wall-clock convention for every other heard/age-style field (see
// wardenHeardAgeCapSeconds).
const (
	sculkShriekDetectRadiusBlocks    = 16
	sculkWarnIncreaseCooldownSeconds = 10
	sculkWarnWardenRangeBlocks       = 48
	sculkWarnDecreaseCooldownSeconds = 600
)

// sculkWarningMirrorState is the per-episode state updateSculkWarningLevel
// advances - pulled out of *Environment itself so nextSculkWarningState's
// pure decision logic can be unit-tested without a live agent.
type sculkWarningMirrorState struct {
	level          int32
	lastIncreaseAt time.Time
	lastChangeAt   time.Time
}

// nextSculkWarningState computes the next sculkWarningMirrorState given
// the current one, this call's already-resolved facts, and wall-clock
// time now - the vanilla SculkShriekerWarningManager mirror's pure
// algorithm (docs/plans/29-ancient-city-readiness.md, local to
// mc-rsi-trainer and untracked, gap 1). newShriek/shriekWithinRange/
// wardenNearby and newWarningSound/warningSoundLevel are this call's
// already-decided inputs - the caller (updateSculkWarningLevel) is
// responsible for deciding "is this shriek/sound new since the last
// call" via sequence numbers; this function only applies vanilla's own
// rules once that's already settled. A direct warning-sound reading is
// applied after, and so takes priority over, a same-call shriek-driven
// increase - "prefer it over the mirrored counter whenever available."
func nextSculkWarningState(cur sculkWarningMirrorState, now time.Time, newShriek, shriekWithinRange, wardenNearby bool, newWarningSound bool, warningSoundLevel int) sculkWarningMirrorState {
	next := cur
	if newShriek && shriekWithinRange && !wardenNearby {
		onCooldown := !cur.lastIncreaseAt.IsZero() && now.Sub(cur.lastIncreaseAt).Seconds() < sculkWarnIncreaseCooldownSeconds
		if !onCooldown {
			if next.level < sculkWarningLevelMax {
				next.level++
			}
			next.lastIncreaseAt = now
			next.lastChangeAt = now
		}
	}
	if newWarningSound {
		lvl := int32(warningSoundLevel)
		if lvl > sculkWarningLevelMax {
			lvl = sculkWarningLevelMax
		}
		next.level = lvl
		next.lastChangeAt = now
	}
	if next.level > 0 && !next.lastChangeAt.IsZero() && now.Sub(next.lastChangeAt).Seconds() >= sculkWarnDecreaseCooldownSeconds {
		next.level--
		next.lastChangeAt = now
	}
	return next
}

// updateSculkWarningLevel advances the vanilla SculkShriekerWarningManager
// mirror (docs/plans/29-ancient-city-readiness.md, local to
// mc-rsi-trainer and untracked, gap 1) by one Step/Reset's worth of
// real time, given the bot's own current x, y, z. Resolves at most one
// new sculk-shriek sighting and one new direct warning-sound reading
// per call (each already sequence-numbered at the agent level, so a
// sighting/sound already consumed on an earlier call is never
// reprocessed - see agent.GetLastSculkShriek/GetLastSculkWarningSound's
// own doc comments), then hands the resolved facts to
// nextSculkWarningState for the actual decision. Always safe to call
// regardless of Config.AvoidTargetMobType, the same way avoidMuffledNow
// is.
func (e *Environment) updateSculkWarningLevel(x, y, z float64) {
	now := time.Now()

	var newShriek, shriekWithinRange, wardenNearby bool
	if sx, sy, sz, _, seq, known := e.agent.GetLastSculkShriek(); known && seq != e.sculkLastSeenShriekSeq {
		e.sculkLastSeenShriekSeq = seq
		newShriek = true
		dx, dy, dz := sx-x, sy-y, sz-z
		shriekWithinRange = math.Sqrt(dx*dx+dy*dy+dz*dz) <= sculkShriekDetectRadiusBlocks
		if typeID, ok := e.agent.GetEntityTypeID("warden"); ok {
			if _, dist, found := e.agent.FindNearestEntityByType(typeID, x, y, z, false); found && dist <= sculkWarnWardenRangeBlocks {
				wardenNearby = true
			}
		}
	}

	var newWarningSound bool
	var warningSoundLevel int
	if level, _, seq, known := e.agent.GetLastSculkWarningSound(); known && seq != e.sculkLastSeenWarningSoundSeq {
		e.sculkLastSeenWarningSoundSeq = seq
		newWarningSound = true
		warningSoundLevel = level
	}

	cur := sculkWarningMirrorState{level: e.sculkWarningLevel, lastIncreaseAt: e.sculkLastIncreaseAt, lastChangeAt: e.sculkLastChangeAt}
	next := nextSculkWarningState(cur, now, newShriek, shriekWithinRange, wardenNearby, newWarningSound, warningSoundLevel)
	e.sculkWarningLevel, e.sculkLastIncreaseAt, e.sculkLastChangeAt = next.level, next.lastIncreaseAt, next.lastChangeAt
}

// sculkWarningLevelNormNow returns the current mirrored warning level
// (see updateSculkWarningLevel) normalized to [0, 1] for the
// observation vector.
func (e *Environment) sculkWarningLevelNormNow() float32 {
	return float32(e.sculkWarningLevel) / sculkWarningLevelMax
}

// lodestoneTargetNow resolves a currently held/offhand bound compass's
// target position and whether it's in the bot's own current dimension
// (docs/plans/27-stealth-avoidance-task-kind.md gap 4, local to
// mc-rsi-trainer and untracked). sameDimension is only meaningful (and
// only set true) when known is also true and the bot's own dimension is
// itself already known (LiveAgent.GetDimension) — matches
// buildObservation's own "cross-dimension delta is meaningless" gating.
func (e *Environment) lodestoneTargetNow() (x, y, z float64, sameDimension, known bool) {
	targetDimension, targetX, targetY, targetZ, _, targetKnown := e.agent.GetHeldLodestoneTarget()
	if !targetKnown {
		return 0, 0, 0, false, false
	}
	_, botDimension, dimensionKnown := e.agent.GetDimension()
	return float64(targetX), float64(targetY), float64(targetZ), dimensionKnown && botDimension == targetDimension, true
}

// refreshCreeperTarget re-resolves the nearest currently-visible creeper
// and stores it (with its entity ID) into e.creeperEntityID/creeperX/Y/Z/
// creeperVisible — the creeper-gunpowder-task analogue of
// refreshCombatTarget, same caching shape, hardcoded mob type instead of
// a Config field (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 5).
// Leaves e.creeperVisible=false without error if Config.CreeperGunpowderActive
// is false or nothing matching is currently visible; only a genuine
// FindNearestVisibleEntityOfType error is returned.
func (e *Environment) refreshCreeperTarget(ctx context.Context) error {
	if !e.cfg.CreeperGunpowderActive {
		e.creeperEntityID, e.creeperX, e.creeperY, e.creeperZ, e.creeperVisible = 0, 0, 0, 0, false
		return nil
	}
	radius := e.cfg.CreeperGunpowderRadius
	if radius <= 0 {
		radius = DefaultConfig().CreeperGunpowderRadius
	}
	id, x, y, z, found, err := e.agent.FindNearestVisibleEntityOfType(ctx, creeperGunpowderMobType, radius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving creeper-gunpowder target: %w", err)
	}
	e.creeperEntityID, e.creeperX, e.creeperY, e.creeperZ, e.creeperVisible = id, x, y, z, found
	return nil
}

// refreshSpearTarget re-resolves the nearest currently-visible instance of
// Config.SpearChargeTargetMobType and stores it (with its entity ID) into
// e.spearEntityID/spearX/Y/Z/spearVisible — the spear-charge-task analogue
// of refreshCombatTarget, same caching shape (docs/plans/
// RL_ACTION_SPACE_EXPANSION_III.md item 6). Leaves e.spearVisible=false
// without error if Config.SpearChargeTargetMobType is unset or nothing
// matching is currently visible; only a genuine
// FindNearestVisibleEntityOfType error is returned.
func (e *Environment) refreshSpearTarget(ctx context.Context) error {
	if e.cfg.SpearChargeTargetMobType == "" {
		e.spearEntityID, e.spearX, e.spearY, e.spearZ, e.spearVisible = 0, 0, 0, 0, false
		return nil
	}
	radius := e.cfg.SpearChargeRadius
	if radius <= 0 {
		radius = DefaultConfig().SpearChargeRadius
	}
	id, x, y, z, found, err := e.agent.FindNearestVisibleEntityOfType(ctx, e.cfg.SpearChargeTargetMobType, radius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving spear-charge target: %w", err)
	}
	e.spearEntityID, e.spearX, e.spearY, e.spearZ, e.spearVisible = id, x, y, z, found
	return nil
}

// refreshMaceTarget re-resolves the nearest currently-visible instance of
// Config.MaceSmashTargetMobType and stores it (with its entity ID) into
// e.maceEntityID/maceX/Y/Z/maceVisible — the mace-smash-task analogue of
// refreshSpearTarget, same caching shape (docs/plans/
// RL_ACTION_SPACE_EXPANSION_III.md item 7). Leaves e.maceVisible=false
// without error if Config.MaceSmashTargetMobType is unset or nothing
// matching is currently visible; only a genuine
// FindNearestVisibleEntityOfType error is returned.
func (e *Environment) refreshMaceTarget(ctx context.Context) error {
	if e.cfg.MaceSmashTargetMobType == "" {
		e.maceEntityID, e.maceX, e.maceY, e.maceZ, e.maceVisible = 0, 0, 0, 0, false
		return nil
	}
	radius := e.cfg.MaceSmashRadius
	if radius <= 0 {
		radius = DefaultConfig().MaceSmashRadius
	}
	id, x, y, z, found, err := e.agent.FindNearestVisibleEntityOfType(ctx, e.cfg.MaceSmashTargetMobType, radius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving mace-smash target: %w", err)
	}
	e.maceEntityID, e.maceX, e.maceY, e.maceZ, e.maceVisible = id, x, y, z, found
	return nil
}

// refreshFollowTarget re-resolves whether Config.FollowTargetPlayerName is
// currently connected/resolvable and stores it into
// e.followTargetVisible — the follow-task analogue of refreshCombatTarget.
// Leaves e.followTargetVisible=false without error if
// Config.FollowTargetPlayerName is unset, this agent has no follow
// subsystem at all (HasFollowManager), or the named player simply isn't
// currently resolvable.
//
// FindPlayerByName's own contract differs from FindVisibleBlock/
// FindNearestVisibleEntityOfType's "found=false, err=nil for nothing
// there": it returns a real error for "not found," not just found=false
// (agent/command_actions.go wraps the target selector's own error
// through unchanged). A routine "the other player/bot isn't connected
// right now" is exactly the common case this task's own precondition
// describes (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 4) — it
// must not be treated as fatal to Step/Reset the way a genuine error
// would be for every other task's own refresh. Only a caller-context
// cancellation propagates as a real error here.
func (e *Environment) refreshFollowTarget(ctx context.Context) error {
	if e.cfg.FollowTargetPlayerName == "" || !e.agent.HasFollowManager() {
		e.followTargetVisible = false
		return nil
	}
	_, _, _, found, err := e.agent.FindPlayerByName(ctx, e.cfg.FollowTargetPlayerName)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("rlenv: resolving follow target: %w", err)
		}
		e.followTargetVisible = false
		return nil
	}
	e.followTargetVisible = found
	return nil
}

// combatTargetHealthNow returns the last-known health of
// e.combatEntityID if it's currently tracked, 0 otherwise — used both for
// the observation (when e.combatVisible) and, via its "found" half, by
// Step's own kill check.
func (e *Environment) combatTargetHealthNow() (health float32, found bool) {
	if !e.combatVisible {
		return 0, false
	}
	return e.agent.GetEntityHealth(e.combatEntityID)
}

// dismountForReset dismounts the bot if currently mounted, before any
// teleport/cleanup runs — unconditional, not gated on
// Config.RideVehicleType, since a Reset must never leave a Config change
// (e.g. a TaskSelector that stopped posing the ride task) carrying a
// stale mount across episode boundaries. A Reset that teleported the bot
// away while still mounted risks the same class of desync BlockRestorer's
// own doc comment warns about for mining pits — moving the bot out from
// under its own tracked vehicle rather than off of it cleanly. Best
// effort: a failed dismount is logged, never fails the Reset.
func (e *Environment) dismountForReset() {
	if !e.agent.IsMounted() {
		return
	}
	if err := e.agent.DismountEntity(); err != nil {
		log.Printf("rlenv: dismounting before reset: %v", err)
	}
}

// stopSneakForReset clears sneaking before any teleport/cleanup runs —
// unconditional, the same reasoning dismountForReset's own doc comment
// gives for mounting: a persistent toggle (here, from a previous episode's
// Config.ArriveSneaking, or from ActionStartSneak/the startSneak chat
// command) must never survive into the next episode regardless of this
// episode's own Config (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item
// 3). Also clears the durable standing-sneak intent
// (models.MovementExecutor.SetStandingSneak) - StopSneaking alone only
// clears the moment-to-moment sneak state; leaving the standing flag set
// would have every subsequent tick's generator (idle, by default, right
// after a fresh Reset) self-heal it straight back to true. Best effort: a
// failure is logged, never fails the Reset.
func (e *Environment) stopSneakForReset() {
	e.agent.SetStandingSneak(false)
	if err := e.agent.StopSneaking(); err != nil {
		log.Printf("rlenv: stopping sneak before reset: %v", err)
	}
}

// rideVehicleCleanupRadius is how far around the bot's own current
// position clearRideVehicle looks for Config.RideVehicleType instances to
// remove — see that method's own doc comment for why "current position,"
// not the stale reset origin.
const rideVehicleCleanupRadius = 16

// clearRideVehicle kills every live instance of prevRideVehicleType (the
// *previous* episode's Config.RideVehicleType - resetAttempt captures it
// before this episode's TaskSelector override overwrites e.cfg.RideVehicleType,
// and passes it in explicitly here, since TaskSelector now runs before
// this call rather than after it) near wherever the bot currently is —
// the Reset-time cleanup counterpart to SeedVehicle. Deliberately
// centered on the bot's own current position, not a remembered seed
// location: riding could have carried the bot (and its mount) far from
// wherever it was seeded, the same reason dismountForReset runs first,
// so the vehicle is still right where the bot just dismounted it. Not
// ID-specific — see docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 0's
// own note on why precise per-episode-entity targeting (to avoid a
// shared-server episode's cleanup killing another bot's own mount) is
// deferred, not solved here: a position-bounded kill centered on this
// bot's own position is a reasonable, simple approximation of that
// precision for a single-bot (or well-separated shared-server working
// area) training run. Best effort: a failure is logged, never fails the
// Reset.
func (e *Environment) clearRideVehicle(ctx context.Context, prevRideVehicleType string) {
	if prevRideVehicleType == "" {
		return
	}
	clearer, ok := e.agent.(EntitySeedAgent)
	if !ok {
		return
	}
	pos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return
	}
	x, y, z := int(math.Floor(pos.X)), int(math.Floor(pos.Y)), int(math.Floor(pos.Z))
	if err := clearer.ClearEntitiesOfType(ctx, x, y, z, rideVehicleCleanupRadius, prevRideVehicleType); err != nil {
		log.Printf("rlenv: clearing ridden vehicle at (%d,%d,%d): %v", x, y, z, err)
	}
}

// avoidMobCleanupRadius is how far around the bot's own current position
// clearAvoidMob looks for the *previous* episode's Config.AvoidTargetMobType
// instance to remove. Wider than rideVehicleCleanupRadius: a ridden
// vehicle only drifts with the bot, but avoid's seeded mob is a live,
// AI-enabled hostile (SeedAvoidMob deliberately never tags it NoAI — see
// its own doc comment) that can actively roam or chase under its own AI
// for an entire episode's step budget, so it can end up considerably
// farther from the bot's final position than a vehicle ever would.
const avoidMobCleanupRadius = 48

// clearAvoidMob kills every live instance of prevAvoidTargetMobType (the
// *previous* episode's Config.AvoidTargetMobType - see clearRideVehicle's
// own doc comment immediately above for why this is passed in explicitly
// rather than read from e.cfg) near wherever the bot currently is — the
// Reset-time cleanup counterpart to SeedAvoidMob, same shape as
// clearRideVehicle immediately above (position-bounded, not ID-specific,
// same "well-separated shared-server working area" approximation its own
// doc comment describes and the same deferred precision caveat). Without
// this, a hostile mob summoned for one avoid episode would persist
// indefinitely into every later episode and reset: not merely world
// clutter, the way an unremoved vehicle would be, but a live, roaming
// threat that could wander into and kill an unrelated bot on a
// shared-server run — docs/plans/27-stealth-avoidance-task-kind.md's own
// "Open questions" flagged this risk without resolving it; this closes
// it. Best effort: a failure is logged, never fails the Reset.
func (e *Environment) clearAvoidMob(ctx context.Context, prevAvoidTargetMobType string) {
	if prevAvoidTargetMobType == "" {
		return
	}
	clearer, ok := e.agent.(EntitySeedAgent)
	if !ok {
		return
	}
	pos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return
	}
	x, y, z := int(math.Floor(pos.X)), int(math.Floor(pos.Y)), int(math.Floor(pos.Z))
	if err := clearer.ClearEntitiesOfType(ctx, x, y, z, avoidMobCleanupRadius, prevAvoidTargetMobType); err != nil {
		log.Printf("rlenv: clearing avoid mob at (%d,%d,%d): %v", x, y, z, err)
	}
}

// mineTargetBlockInUse resolves which block name refreshMineTarget actually
// tracks right now: ordinarily Config.MineTargetBlock, but for a
// ChainMine-stage chain episode, Config.ChainMineTargetBlock once the goal
// item is already crafted — the gather stage's log is done with by then,
// and the chain has moved on to finding the buried block (docs/plans/14-
// buried-block-mining-and-memory-map.md, mc-rsi-trainer, "Part 4").
func (e *Environment) mineTargetBlockInUse() string {
	if e.cfg.ChainStage == ChainMine && e.chainState.craftedGoal {
		return e.cfg.ChainMineTargetBlock
	}
	return e.cfg.MineTargetBlock
}

// mineTargetMemoryEnabled keeps the last-seen target coordinates for buried
// mining, where the target is expected to disappear behind blocks, but leaves
// ordinary mine tasks on the pre-buried behavior: their observation reports
// only a target that is currently visible.
func (e *Environment) mineTargetMemoryEnabled() bool {
	return e.cfg.MineTargetBuried || e.cfg.ChainStage == ChainMine
}

// blindSearchActive generalizes mineTargetMemoryEnabled() to every Kind
// that has to locate something not currently visible with no mine-specific
// digging involved: unlock_vault (Config.UnlockVaultSearchRadius > 0) and
// trial_spawner_clear[_ominous] (Config.TrialSpawnerSearchRadius > 0), on
// top of the existing mine_buried/chain_mine case - docs/plans/
// 32-cross-task-exploration-and-search.md (mc-rsi-trainer, local/
// untracked). Gates only the "is there a signal to show at all" machinery
// (markExploredQuadrant, observationUnknownDirection, buriedExploreRadius/
// Depth, blindSearchRadius) - safe there because, for mine_buried/
// chain_mine, this has exactly the same truth value mineTargetMemoryEnabled()
// already did on its own (chain_mine's ChainStage is fixed for the whole
// episode, so this reads true from step 1, same as before - see
// buriedTargetActive()'s own doc comment on that distinction).
//
// Deliberately NOT used for anything that decides which CONCRETE branch
// to dispatch/pay through (goToTargetActive, currentGoToTarget,
// dispatchGoToTarget's gate, the Step reward's arrived-suppression check,
// goToTargetKind) - those need nonMineBlindSearchActive() below instead.
// Found live writing this generalization's own regression test
// (TestChainMineEpisodeRunsTheWholeChain): chain_mine's gather/table/
// place/use phases have mineTargetMemoryEnabled() (and so
// blindSearchActive()) true from step 1, well before buriedTargetActive()
// ever turns on (craftedGoal) - using the broad gate for the dispatch
// branch hijacked gather's own plain TargetOffset dispatch into the
// quadrant-point branch instead, since blindSearchActive() alone doesn't
// distinguish "chain_mine, still gathering" from "chain_mine, now
// buried-searching" the way buriedTargetActive() already correctly does.
func (e *Environment) blindSearchActive() bool {
	return e.mineTargetMemoryEnabled() || e.cfg.UnlockVaultSearchRadius > 0 || e.cfg.TrialSpawnerSearchRadius > 0
}

// nonMineBlindSearchActive is blindSearchActive() minus the mine_buried/
// chain_mine case - true only for unlock_vault/trial_spawner_clear[_ominous]
// (Config.UnlockVaultSearchRadius > 0 || Config.TrialSpawnerSearchRadius >
// 0), which (unlike chain_mine) have no multi-phase lifecycle of their
// own: they're blind-searching from episode start, always, with nothing
// equivalent to buriedTargetActive()'s own craftedGoal-gated delay. The
// precise counterpart to buriedTargetActive() for the dispatch-branch
// decisions above - see blindSearchActive()'s own doc comment for why
// that broader gate is wrong for this purpose.
func (e *Environment) nonMineBlindSearchActive() bool {
	return e.cfg.UnlockVaultSearchRadius > 0 || e.cfg.TrialSpawnerSearchRadius > 0
}

// blindSearchRadius is whichever of MineSearchRadius/UnlockVaultSearchRadius/
// TrialSpawnerSearchRadius is actually configured for this episode - at
// most one of the three is ever set for a given Kind in practice, so
// checking them in this fixed order never actually has to choose between
// two real values. 0 if blindSearchActive() is false. Replaces
// buriedExploreRadius()/buriedExploreDepth()'s own direct
// Config.MineSearchRadius fallback reference, so their quadrant geometry
// (and markExploredQuadrant/observationUnknownDirection's own gating) work
// identically for vault/trial_spawner, which have no MineSearchRadius of
// their own to fall back to.
func (e *Environment) blindSearchRadius() int {
	switch {
	case e.cfg.MineSearchRadius > 0:
		return e.cfg.MineSearchRadius
	case e.cfg.UnlockVaultSearchRadius > 0:
		return e.cfg.UnlockVaultSearchRadius
	case e.cfg.TrialSpawnerSearchRadius > 0:
		return e.cfg.TrialSpawnerSearchRadius
	default:
		return 0
	}
}

// blindSearchTargetFound generalizes mineEverSeen (mine_buried/chain_mine's
// own sticky "found it at least once" memory) to vaultVisible/
// trialSpawnerVisible - unlike mineEverSeen, those two are plain
// instantaneous LOS re-checks (refreshVaultTarget/refreshTrialSpawnerTarget
// re-resolve every Step from the agent's current position, with no
// persistent memory), so this can flicker back false if line of sight is
// lost again. Harmless: observationUnknownDirection just resumes showing
// the blind quadrant signal alongside vaultDx/Dy/Dz-style fields in that
// case, a redundant but not incorrect secondary signal.
func (e *Environment) blindSearchTargetFound() bool {
	return e.mineEverSeen || e.vaultVisible || e.trialSpawnerVisible
}

// blindSearchResolvedPosition is the task's own resolved target position
// once blindSearchTargetFound() is true for a non-mine Kind - vaultX/Y/Z if
// vaultVisible, trialSpawnerX/Y/Z if trialSpawnerVisible. Mine's own
// mineKnownX/Y/Z resolution stays in currentGoToTarget()'s separate
// buriedTargetActive() branch, unchanged; this is only ever consulted from
// the new blindSearchActive() branch alongside it.
func (e *Environment) blindSearchResolvedPosition() (x, y, z float64, ok bool) {
	if e.vaultVisible {
		return e.vaultX, e.vaultY, e.vaultZ, true
	}
	if e.trialSpawnerVisible {
		return e.trialSpawnerX, e.trialSpawnerY, e.trialSpawnerZ, true
	}
	return 0, 0, 0, false
}

// ChainProgress reports whether this episode is a chain episode
// (Config.ChainStage > 0) and, if so, the name of the furthest chain
// milestone chainState has reached so far ("none" if it hasn't gotten a log
// yet). Used by mc-rsi-trainer metrics to tell apart a chain_mine episode
// that truncated (ran out of steps before Step ever returned Done=true)
// early in gathering from one that truncated on the ore search after
// crafting its own pickaxe — found live, 2026-11-16: rsi_episodes_total's
// "truncated" outcome had no breakdown by how far the chain got, so a rising
// chain_mine truncation rate gave no way to tell a step-budget problem from
// a behavior regression apart from each other.
func (e *Environment) ChainProgress() (active bool, stage string) {
	if e.cfg.ChainStage == 0 {
		return false, ""
	}
	switch {
	case e.chainState.craftedGoal:
		return true, "goal_crafted"
	case e.chainState.placed:
		return true, "table_placed"
	case e.chainState.gotTable:
		return true, "got_table"
	case e.chainState.gotPlanks:
		return true, "got_planks"
	case e.chainState.gotLog:
		return true, "got_log"
	default:
		return true, "none"
	}
}

// BuriedSearchStats reports whether this episode is in an active buried
// search and, if so, whether the ore was ever LOS-resolved and how many
// exploration quadrants have been marked. Used by mc-rsi-trainer metrics
// (docs/plans/21-buried-mining-success.md Phase 0) — not part of the
// observation vector (would be X-ray-adjacent if exposed to the policy).
func (e *Environment) BuriedSearchStats() (active bool, everVisible bool, quadrantsExplored int) {
	if !e.buriedTargetActive() {
		return false, false, 0
	}
	n := 0
	for _, explored := range e.exploredQuadrants {
		if explored {
			n++
		}
	}
	return true, e.mineEverSeen, n
}

// buriedTargetActive reports whether mineTargetBlockInUse() is currently a
// buried target for this episode — mirrors that function's own
// stage/craftedGoal-aware switch exactly, deliberately narrower than
// mineTargetMemoryEnabled(): ChainStage is fixed for a chain_mine
// episode's entire duration (set once from Config, unlike chainState's
// own milestone progression), so mineTargetMemoryEnabled() alone is true
// from step 1 — including during gather/table/place/use, well before the
// ore-search phase starts. goToTargetActive/currentGoToTarget must not
// redirect movement away from the tree during gather, so they consult
// this narrower condition instead.
func (e *Environment) buriedTargetActive() bool {
	if e.cfg.MineTargetBuried {
		return true
	}
	return e.cfg.ChainStage == ChainMine && e.chainState.craftedGoal
}

// buriedTargetUnresolved reports whether a buried target is active for
// this episode and hasn't been resolved via FindVisibleBlock even once
// yet — the window currentGoToTarget steers toward the live exploration
// signal rather than the exact known position.
func (e *Environment) buriedTargetUnresolved() bool {
	return e.buriedTargetActive() && !e.mineEverSeen
}

// payBuriedDig returns the dig reward for blocks confirmed broken this step
// during a buried-target search: Config.BuriedDigBonus (default
// digProgressBonus) per block, for no more than Config.BuriedDigBonusCap
// blocks across the episode when a cap is set.
func (e *Environment) payBuriedDig(blocks int64) float32 {
	if cap := int64(e.cfg.BuriedDigBonusCap); cap > 0 {
		blocks = min(blocks, max(cap-e.buriedDigBlocksPaid, 0))
	}
	if blocks <= 0 {
		return 0
	}
	e.buriedDigBlocksPaid += blocks
	bonus := e.cfg.BuriedDigBonus
	if bonus <= 0 {
		bonus = digProgressBonus
	}
	return bonus * float32(blocks)
}

// mineSuccessBonus is the reward for mining this episode's target:
// Config.BuriedMineSuccessBonus for a MineTargetBuried episode when set,
// otherwise builtin.
func (e *Environment) mineSuccessBonus(builtin float32) float32 {
	if e.cfg.MineTargetBuried && e.cfg.BuriedMineSuccessBonus > 0 {
		return e.cfg.BuriedMineSuccessBonus
	}
	return builtin
}

// goToTargetActive reports whether ActionGoToTarget is currently a
// meaningful choice: either this episode's own configured goto task
// (Config.GoToTargetDisabled's original meaning), or — new — a buried
// target, where walking toward currentGoToTarget's live point is the only
// way to ever actually search for one. Before this, mine_buried/chain_mine
// had an observation feature (unknownDx/Dy/Dz) with literally no action
// able to act on it: mine_buried sets GoToTargetDisabled unconditionally
// (the plain "mine" task it's modeled on assumes the target is already in
// reach), so ActionWait was the *only* ever-legal action for the entire
// episode (confirmed live via rsi_action_mask_total, mc-rsi-trainer,
// 2026-10-26) — the bot sat frozen, not wandering, not mining. chain_mine
// could move, but only ever back toward its already-reached chain
// ChainTargetOffsets point, never toward wherever the ore search signal
// pointed.
//
// blindSearchActive() generalizes this same fix to unlock_vault/
// trial_spawner_clear[_ominous] (docs/plans/32-cross-task-exploration-
// and-search.md, mc-rsi-trainer, local/untracked): both set
// GoToTargetDisabled unconditionally too (pkg/curriculum/rlenvadapter/
// adapter.go, mc-rsi-trainer), the exact same frozen-bot shape
// mine_buried had - confirmed, not hypothetical, since both carry nonzero
// curriculum weight already. Mirrors buriedTargetActive()'s own
// unconditional-while-active shape: stays legal both before and after the
// target's found, since the bot still needs to walk to a now-known
// position either way.
func (e *Environment) goToTargetActive() bool {
	return !e.cfg.GoToTargetDisabled || e.buriedTargetActive() || e.nonMineBlindSearchActive()
}

// currentGoToTarget returns where ActionGoToTarget currently dispatches to
// and what the observation's dx/dy/dz (indices 0-2) and reward.go's
// distance shaping both measure progress against — a single source of
// truth so none of the three can silently diverge from the others. For an
// ordinary task this is just Config.TargetOffset's fixed point
// (targetX/Y/Z, unchanged since Reset). While buriedTargetUnresolved(),
// it's instead the live exploration-quadrant point
// (observationUnknownDirection's own target, re-resolved to an absolute
// coordinate here rather than the delta form the observation uses) —
// falling back to the search anchor itself if nothing's unexplored left
// or the agent doesn't support BuriedTargetAgent (a stable, harmless
// default: already there, zero shaping either way). Once the target has
// been seen even once (mineEverSeen), switches to the exact resolved
// position (mineKnownX/Y/Z) so the bot can be walked precisely there
// instead of just to the right general quadrant.
//
// This can change from one Step to the next in ways targetX/Y/Z itself
// never does (a different quadrant becoming nearest, or the target
// finally resolving) — see Step's own prevGoToTargetX/Y/Z handling for why
// that needs a re-baseline, not a direct diff.
//
// The nonMineBlindSearchActive() branch below is the same mechanism
// generalized to unlock_vault/trial_spawner_clear[_ominous] (docs/plans/
// 32-cross-task-exploration-and-search.md, mc-rsi-trainer, local/
// untracked): checked after buriedTargetActive() so mine_buried/chain_mine
// keep using their own mineKnownX/Y/Z-based resolution unchanged.
// nonMineBlindSearchActive(), not the broader blindSearchActive() -
// chain_mine's gather/table/place/use phases have mineTargetMemoryEnabled()
// (and so blindSearchActive()) true from step 1, well before
// buriedTargetActive() itself turns on, and need to keep falling through
// to the plain targetX/Y/Z branch exactly as before (found live writing
// this generalization's own regression test - see blindSearchActive()'s
// own doc comment).
func (e *Environment) currentGoToTarget() (x, y, z float64) {
	if e.buriedTargetActive() {
		if e.mineEverSeen {
			return e.mineKnownX, e.mineKnownY, e.mineKnownZ
		}
		return e.quadrantOrAnchor()
	}
	if e.nonMineBlindSearchActive() {
		if x, y, z, ok := e.blindSearchResolvedPosition(); ok {
			return x, y, z
		}
		return e.quadrantOrAnchor()
	}
	return e.targetX, e.targetY, e.targetZ
}

// quadrantOrAnchor resolves the nearest not-yet-entered quadrant point
// (observationUnknownDirection's own target, re-resolved to an absolute
// coordinate here rather than the delta form the observation uses),
// falling back to the search anchor itself if nothing's unexplored left
// or the agent doesn't support BuriedTargetAgent (a stable, harmless
// default: already there, zero shaping either way). Shared by
// currentGoToTarget()'s buriedTargetActive() and nonMineBlindSearchActive()
// branches - factored out rather than duplicated a third time.
func (e *Environment) quadrantOrAnchor() (x, y, z float64) {
	pos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return e.mineSearchAnchorX, e.mineSearchAnchorY, e.mineSearchAnchorZ
	}
	dx, dy, dz, valid := e.observationUnknownDirection(pos.X, pos.Y, pos.Z)
	if !valid {
		return e.mineSearchAnchorX, e.mineSearchAnchorY, e.mineSearchAnchorZ
	}
	return pos.X + dx, pos.Y + dy, pos.Z + dz
}

// goToTargetKind labels which branch of currentGoToTarget() a dispatch is
// about to use, mirroring its exact condition order - added 2026-12-03 so
// Step's dispatch-resolution logging can tag a "movetoquiet" line with what
// kind of point it was actually aimed at, rather than just its raw
// coordinates. Investigating a suspiciously stuck/repeated goto target
// needs this: "plain" is an ordinary task's fixed TargetOffset (a goto/
// mine/mine_far episode, or a buried one whose quadrant patrol or known-
// sighting logic doesn't apply); "buried_patrol" is one of the four blind-
// exploration quadrant corners (observationUnknownDirection/
// markExploredQuadrant); "buried_known_sighted" is a position FindVisibleBlock
// actually resolved this episode; "buried_known_memory" is the same
// mineKnownX/Y/Z field but populated from a persistent-memory sighting
// instead (mineKnownFromMemory) - a buried/undug block from memory is far
// more likely to be unreachable by construction than a live sighting (see
// rejectMineKnownMemory's own doc comment), so collapsing these two into one
// "known" label would hide exactly the distinction worth checking first.
// "blind_search_patrol"/"blind_search_known" mirror "buried_patrol"/
// "buried_known_sighted" for the generalized unlock_vault/
// trial_spawner_clear[_ominous] branch (docs/plans/32-cross-task-
// exploration-and-search.md, mc-rsi-trainer, local/untracked) - no
// "_memory" variant, since vault/trial_spawner have no persistent-memory
// sighting fallback the way mine does.
func (e *Environment) goToTargetKind() string {
	if e.buriedTargetActive() {
		if e.mineEverSeen {
			if e.mineKnownFromMemory {
				return "buried_known_memory"
			}
			return "buried_known_sighted"
		}
		return "buried_patrol"
	}
	if e.nonMineBlindSearchActive() {
		if e.blindSearchTargetFound() {
			return "blind_search_known"
		}
		return "blind_search_patrol"
	}
	return "plain"
}

// blindExploreStepDistance caps how far a single ActionGoToTarget dispatch
// travels during any buried-target task - see dispatchGoToTarget's own doc
// comment for why.
const blindExploreStepDistance = 4.0

// dispatchGoToTarget is what ActionGoToTarget actually dispatches to -
// currentGoToTarget()'s own point, clamped to at most
// blindExploreStepDistance away for any buried-target task. Deliberately a
// separate function from currentGoToTarget(): that one also backs the
// observation's dx/dy/dz features and reward.go's distance-shaping, both
// of which must keep measuring against the TRUE quadrant/known-target
// point, not an artificially nearby waypoint - clamping those too would
// quietly change what the policy has already learned to perceive and how
// progress gets rewarded.
//
// Exists because a single long dispatch can mine through several blocks
// along its own path (BuriedTargetAgent's exploration digging, or - once
// mineEverSeen - a long trip back to a known target) before
// refreshMineTarget ever gets a chance to notice something it exposed -
// found live, 2026-11-04 (docs/plans/21-buried-mining-success.md): a bot
// would walk straight past ore its own digging had just exposed, because
// visibility is only re-checked once per Step, after that step's action
// has already fully run. An async interrupt mid-path (SetMoveInterruptCheck/
// withMoveInterrupt, mc-agent v0.0.64/v0.0.65) was tried and reverted
// twice - both attempts caused severe live throughput regressions (0%
// success/80% step_timeout, then a 15-17x epoch slowdown) never
// reproduced in isolated testing, so abandoned in favor of this: no new
// goroutines, timers, or cancellation - just dispatching a shorter hop so
// the EXISTING once-per-Step refreshMineTarget call runs far more often
// during digging, without needing to interrupt anything already in
// flight. markExploredQuadrant (quadrant-arrival crediting) is unaffected
// by this: it checks the bot's actual position against the true quadrant
// point directly, not against whatever was dispatched.
//
// Originally gated on !mineEverSeen (clamping only while buried-search
// exploration was still blind) - widened 2026-11-10, found live: once the
// target has ever been seen once, this clamp used to turn off entirely,
// so a dispatch heading straight for a far-away known target could tunnel
// through many blocks in one uninterrupted dispatch, well past
// RevealedBlocksReporter's own per-block LOS check's practical value for
// anything but the immediate next Step. Clamping unconditionally during
// buriedTargetActive() closes that loophole; RevealedBlocksReporter
// (rlenv/environment.go, agent.DrainRevealedBlocks) independently covers
// the residual gap of multiple blocks mined within one still-short hop.
// An ordinary (non-buried) goto task's single fixed TargetOffset point
// was never the problem this solves, so the Y-climb-back override below
// stays scoped to buriedTargetActive() only - digging-through-overburden
// dynamics that don't exist for a vault/trial_spawner search. The outer
// early-return and the generic per-hop distance clamp at the bottom
// widen to also cover nonMineBlindSearchActive() (unlock_vault/
// trial_spawner_clear[_ominous] - docs/plans/32-cross-task-exploration-
// and-search.md, mc-rsi-trainer, local/untracked): re-checking line of
// sight more often while blindly searching is a reasonable default for
// any blind search, not just mining - a weaker justification than
// mining's "digging exposes new things mid-path," but not a harmful one.
//
// nonMineBlindSearchActive(), not the broader blindSearchActive() - this
// gate has to mirror currentGoToTarget()'s own branch choice exactly, or
// a dispatch that branch resolved as the PLAIN targetX/Y/Z point (true
// for chain_mine's gather/table/place/use phases, where
// mineTargetMemoryEnabled() is already true but buriedTargetActive() and
// nonMineBlindSearchActive() both correctly aren't yet) would get clamped
// here anyway - found live writing this generalization's own regression
// test, the same root cause as blindSearchActive()'s own doc comment
// describes for currentGoToTarget().
func (e *Environment) dispatchGoToTarget() (x, y, z float64) {
	x, y, z = e.currentGoToTarget()
	if !e.buriedTargetActive() && !e.nonMineBlindSearchActive() {
		return x, y, z
	}
	pos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return x, y, z
	}
	if !e.buriedTargetActive() {
		dx, dy, dz := x-pos.X, y-pos.Y, z-pos.Z
		dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
		if dist <= blindExploreStepDistance || dist == 0 {
			return x, y, z
		}
		scale := blindExploreStepDistance / dist
		return pos.X + dx*scale, pos.Y + dy*scale, pos.Z + dz*scale
	}
	// While still blind-exploring, currentGoToTarget's own Y is a fixed
	// depth set once from the episode's anchor (mineSearchAnchorY -
	// buriedExploreDepth()), not adjusted as digging actually progresses -
	// see observationUnknownDirection's own doc comment. Once the bot has
	// JUST dug past that depth by about one hop's worth or less, re-
	// dispatching straight at the stale Y walks it back up into the
	// vertical shaft it only just excavated getting here: open air above,
	// nothing within the pathfinder's own narrow goal-radius check to
	// stand on, so the dispatch fails immediately with "missing ground
	// support" every single time - found live, 2026-11-27: 72% of all
	// movetoquiet failures since the mineRememberedDirectUnreachable fix
	// (environment.go's own mineRememberedDirectUnreachable, a separate,
	// already-fixed issue) were exactly this, the same handful of
	// stale-depth positions repeated 60-75 times each with zero actual
	// movement in between.
	//
	// Deliberately bounded to one hop's worth of overshoot
	// (blindExploreStepDistance), not unconditional - found live,
	// 2026-11-28: an unconditional version traps a bot that ended up WAY
	// below the target depth through no digging of its own (e.g. falling
	// into a hole dug by a different episode entirely, well past where
	// ore could ever be seeded - see seed-template-ore-max-depth) at that
	// wrong depth forever, wandering only horizontally with no way back
	// up (spectated directly: a bot visibly moving back and forth but
	// never climbing, 8+ blocks below the target). A small overshoot
	// really is "just dug past it, don't bother climbing back for so
	// little" - a large one is a real signal something's wrong, and the
	// bot climbing back toward the depth where its actual goal realistically
	// is remains the only path to ever succeeding this episode.
	//
	// Only touches the DISPATCHED Y, not x/y/z above (currentGoToTarget's
	// own return value) - the observation's unknownDx/Dy/Dz features and
	// reward.go's distance shaping both still measure against the true,
	// unmodified target, per dispatchGoToTarget's own doc comment above;
	// this just stops asking the bot to walk somewhere it provably already
	// cleared, in favor of continuing toward the quadrant's X/Z at the
	// depth it's actually at - but only while that's a small, recent
	// overshoot, not a standing policy of never climbing.
	if !e.mineEverSeen && pos.Y < y && y-pos.Y <= blindExploreStepDistance {
		y = pos.Y
	}
	dx, dy, dz := x-pos.X, y-pos.Y, z-pos.Z
	dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
	if dist <= blindExploreStepDistance || dist == 0 {
		return x, y, z
	}
	scale := blindExploreStepDistance / dist
	return pos.X + dx*scale, pos.Y + dy*scale, pos.Z + dz*scale
}

func (e *Environment) observationMineTarget() (x, y, z float64, visible bool) {
	if e.mineTargetMemoryEnabled() {
		return e.mineKnownX, e.mineKnownY, e.mineKnownZ, e.mineEverSeen
	}
	return e.mineX, e.mineY, e.mineZ, e.mineVisible
}

// BuriedTargetAgent is the optional capability Step uses to detect a
// buried mine target's destruction even when it's mined blind - found
// live (mc-rsi-trainer, with an Efficiency V tool): the pathfinder's own
// overburden-clearing routinely digs straight through the actual ore on
// its way to wherever it's headed, destroying it before FindVisibleBlock
// ever resolves it even once. The generic `mined` check a few lines below
// is gated on prevMineVisible precisely because it diffs one *specific,
// already-resolved* coordinate's block name before/after - with no
// coordinate ever resolved, it has nothing to diff and silently never
// fires, so a real destruction earns zero reward and never ends the
// episode. A separate capability, not a new models.CommandAgent method:
// unlike FindVisibleBlock (which the policy's own mine action and
// observation legitimately need, gated by line-of-sight so the policy
// never gets X-rayed information), this exists purely for the reward
// function's own ground-truth bookkeeping - the *existence* check it
// backs is never exposed to the policy's observation, only used to decide
// whether this step's `mined` should be true.
type BuriedTargetAgent interface {
	// BlockExistsInRadius reports whether any instance of blockName
	// exists within radius blocks of (x, y, z), in loaded chunks, with no
	// line-of-sight requirement (unlike FindVisibleBlock) - existence,
	// not location, which is all a destruction check needs.
	BlockExistsInRadius(ctx context.Context, x, y, z float64, blockName string, radius int) (bool, error)
}

// IngredientMemoryAgent is the optional capability
// refreshCraftIngredientMemory/refreshPlaceIngredientMemory use to find a
// remembered, not-yet-reserved location for whatever single item name
// they're each asked about (Config.CraftTargetItem's own missing-
// ingredient chain, or Config.PlaceTargetItem itself when not currently
// held) — see docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md Parts 1-3 and
// the observation's own craftIngredientDx/Dy/Dz/Valid and
// placeIngredientDx/Dy/Dz/Valid doc comments (observation.go). One
// capability, two call sites: NearestIngredientLocation itself has no
// notion of "craft" vs "place," it just resolves whatever item name it's
// given. Same "an agent that doesn't implement this is left alone, not
// failed over" convention as BuriedTargetAgent/TimeOfDayAgent above.
type IngredientMemoryAgent interface {
	// NearestIngredientLocation resolves itemName's full crafting-
	// dependency tree and returns the first remembered-and-unreserved
	// ingredient location found anywhere in it, or found=false if none
	// exists. For an item with no recipe at all (the common case for a
	// standalone placement target — see refreshPlaceIngredientMemory),
	// the "tree" is just itemName itself: found is true iff itemName's
	// own location is remembered and unreserved.
	NearestIngredientLocation(itemName string) (pos models.V3, found bool, err error)
}

// MineTargetMemoryAgent is the optional capability
// Environment.rememberedMineTarget uses to fall back to the persistent
// world-memory store when live line-of-sight on Config.MineTargetBlock
// is lost — see Config.UseMineTargetMemory's own doc comment (task.go).
// Deliberately a different method from IngredientMemoryAgent's
// NearestIngredientLocation, not a reuse of it: that one's crafting-
// dependency-tree semantics would report found=false the instant the
// bot already holds enough of the target in inventory (a different
// question — "do I have enough" vs. "is there one to mine"), and it
// doesn't exclude container sightings (a block can't be mined out of a
// chest). Same "an agent that doesn't implement this is left alone, not
// failed over" convention as BuriedTargetAgent/TimeOfDayAgent above.
type MineTargetMemoryAgent interface {
	// NearestRememberedBlock returns the nearest remembered, unreserved,
	// non-container sighting of blockName, or found=false if none exists.
	NearestRememberedBlock(blockName string) (pos models.V3, found bool, err error)
}

// TimeOfDayAgent is an optional capability (same pattern as
// BuriedTargetAgent above - not every CommandAgent implementation knows
// the world's own clock) that refreshTimeOfDay uses to drive
// isNight/timeUntilDawn's own observation features and ActionSleep's
// night-window legality gate. The real agent forwards this to its own
// GetWorld().GetTimeOfDay() (agent/sleep.go); a narrower interface than
// WalkabilityAgent deliberately, so a test fake only needs two
// controllable fields instead of a full fake models.World (14 methods,
// most irrelevant here) just to drive this one signal.
type TimeOfDayAgent interface {
	// GetTimeOfDay returns the current time of day in ticks (0-23999)
	// and whether it's been initialized yet - see models.World's own
	// method of the same name, which the real implementation forwards
	// to directly.
	GetTimeOfDay() (int64, bool)
}

// BlocksMinedCounter is the optional capability Step uses to reward actual
// digging during a buried-target search, not just movement toward it —
// found live (mc-rsi-trainer, 2026-10-27) that distance shaping plus the
// (now per-quadrant) arrival bonus still has nothing distinguishing a bot
// that genuinely digs through overburden from one that paces back and
// forth toward currentGoToTarget without ever breaking a block, risking a
// policy that learns to "wander" for the shaping reward alone. Same "an
// agent that doesn't implement this is left alone, not failed over"
// convention as BuriedTargetAgent/EnchantedToolSeedAgent.
type BlocksMinedCounter interface {
	// BlocksMinedCount returns the number of blocks this agent has
	// confirmed broken over its whole lifetime (monotonic, never reset) —
	// Step diffs successive reads itself; see prevBlocksMinedCount's own
	// doc comment.
	BlocksMinedCount() int64
}

// currentBlocksMinedCount reads BlocksMinedCounter, or 0 if the agent
// doesn't implement it (digProgressBonus then never fires — a stable,
// harmless default, matching refreshMineBuriedExistence's own handling of
// an unsupported optional capability).
func (e *Environment) currentBlocksMinedCount() int64 {
	counter, ok := e.agent.(BlocksMinedCounter)
	if !ok {
		return 0
	}
	return counter.BlocksMinedCount()
}

// BrokenBlocksReporter is the optional capability Step uses to credit a
// buried target's destruction by exact coordinate+name, not by counting
// or checking existence over a search area. BuriedTargetAgent's own
// BlockExistsInRadius ("does any instance of the target block still
// exist nearby") and a plain per-step dig count both silently stop
// distinguishing "the target specifically" once more than one instance
// of the target block exists within range (dense ore seeding) or once
// destroying one exposes another behind it (a vein) - found live,
// 2026-11-02, with 150 seeded ore instances: a bot could repeatedly,
// genuinely destroy real target ore and never once be credited, because
// "does any instance still exist" stayed true the whole time. Same "an
// agent that doesn't implement this is left alone, not failed over"
// convention as BuriedTargetAgent/BlocksMinedCounter.
type BrokenBlocksReporter interface {
	// DrainBrokenBlocks returns every block this agent has confirmed
	// broken since the last call (or since agent creation, for the
	// first), and clears its own internal buffer - the caller owns the
	// returned slice. Must be called every Step regardless of task, or
	// the agent's own buffer grows without bound; see Step's own call
	// site for why crediting the result is still gated on
	// buriedTargetActive() separately from draining it.
	DrainBrokenBlocks() []models.BrokenBlock
}

// RevealedBlocksReporter is the optional capability Step uses to catch a
// target block exposed by breaking a neighboring block and then left
// behind before refreshMineTarget's own once-per-Step scan ever runs -
// see dispatchGoToTarget's own doc comment on the 2026-11-04 finding this
// extends: once mineEverSeen is true, that clamp no longer limits hop
// distance (even with today's generalization, a single hop can still dig
// through more than one block), so a dispatch tunneling toward an
// already-known target can expose a different, not-yet-known instance of
// the target that the end-of-step FindVisibleBlock scan no longer
// reaches once the bot has moved past it - found live, 2026-11-10,
// spectating a bot walk past ore newly exposed in its own tunnel wall.
// Unlike BrokenBlocksReporter (which reports blocks actually destroyed),
// this reports neighbor blocks newly exposed by each break - LOS-
// confirmed at the moment of exposure the same way FindVisibleBlock
// itself confirms visibility, not name-matched alone. Same "an agent that
// doesn't implement this is left alone, not failed over" convention as
// BrokenBlocksReporter/BlocksMinedCounter.
type RevealedBlocksReporter interface {
	// DrainRevealedBlocks returns every block newly exposed (and
	// LOS-confirmed) since the last call, and clears the internal buffer
	// - caller owns the returned slice. Must be called every Step
	// regardless of task, same as DrainBrokenBlocks, or the agent's own
	// buffer grows without bound.
	DrainRevealedBlocks() []models.BrokenBlock
}

// refreshMineBuriedExistence updates e.mineBuriedExists for the next
// Step's "before this step" read - mineVisible/refreshMineTarget's own
// caching shape (see that field's own doc comment), but LOS-free (see
// BuriedTargetAgent). No-op (leaves mineBuriedExists at whatever it
// already was) unless mineTargetMemoryEnabled() and the agent implements
// BuriedTargetAgent - matches this project's existing "an agent that
// doesn't support an optional capability is left alone, not failed over"
// convention (ToolSeedAgent/EnchantedToolSeedAgent).
//
// Known limitation, inherited from exploredQuadrants/mineSearchAnchorX/Y/Z
// (see that field's own doc comment): the search center is this episode's
// mine-search anchor (captured once at Reset, i.e. where the bot started),
// which is right for mine_buried (no separate goto target - the whole
// working area is the search volume) but not for chain_mine, where the
// bot travels to a far ChainTargetOffset before ever reaching the
// ChainMine stage. For chain_mine specifically this check degrades to a
// safe no-op (the baseline existence read at Reset finds nothing near a
// spawn point the buried ore was never seeded close to, so
// prevMineBuriedExists starts false and this never fires) rather than a
// wrong one - not yet fixed here, since mc-rsi-trainer's own notes flag
// chain_mine's buried-mining phase as still awaiting its first live
// validation independent of this fix.
func (e *Environment) refreshMineBuriedExistence(ctx context.Context) error {
	if !e.mineTargetMemoryEnabled() {
		return nil
	}
	target := e.mineTargetBlockInUse()
	if target == "" {
		e.mineBuriedExists = false
		return nil
	}
	checker, ok := e.agent.(BuriedTargetAgent)
	if !ok {
		return nil
	}
	radius := e.cfg.MineSearchRadius
	if radius <= 0 {
		radius = DefaultConfig().MineSearchRadius
	}
	exists, err := checker.BlockExistsInRadius(ctx, e.mineSearchAnchorX, e.mineSearchAnchorY, e.mineSearchAnchorZ, target, radius)
	if err != nil {
		return fmt.Errorf("rlenv: checking buried target existence: %w", err)
	}
	e.mineBuriedExists = exists
	return nil
}

// markExploredQuadrant records that this episode's bot has genuinely
// reached — within Config.ArrivalThreshold of — a horizontal quadrant's
// own target point around mineSearchAnchorX/Y/Z (the same point
// observationUnknownDirection itself points at), not merely crossed into
// its half of the anchor plane. Found live (mc-rsi-trainer, 2026-10-26,
// validating this signal end to end through the real discrete action
// space): the earlier sign-crossing criterion let a single
// StepTimeout-interrupted GoToTarget dispatch — digging toward a
// quadrant's point can easily take longer than one Step's StepTimeout,
// see this session's own MineThrough timing notes — nudge just past the
// boundary without the bot ever getting remotely close to that point (or
// the buried target near it), exhausting all 4 quadrants' exploration
// value in a handful of partial, interrupted attempts instead of 4
// genuine arrivals, with no exploration signal left for the rest of the
// episode. No-op outside mineTargetMemoryEnabled() tasks or a
// non-positive MineSearchRadius, matching mineKnownX/Y/Z's own gating;
// cheap enough to call unconditionally every Step/Reset regardless (at
// most 4 distance checks, no new raycasts).
//
// Single point per quadrant, still — not a recursive subdivision (a
// quad-tree, say, requiring every sub-cell explored before the parent
// counts): discussed and deliberately deferred, 2026-10-26. Per-block
// movement/dig cost measured this session (3-10+ seconds even after the
// MineThrough fix) means a policy will rarely finish walking to even
// these 4 coarse points within any realistic step budget, let alone a
// deeper subdivision's many more sub-targets — so the added bookkeeping
// wouldn't pay for itself yet. Revisit only once the step-budget cap
// itself is raised and live data then shows this single-point-per-
// quadrant granularity is the limiting factor, not before.
//

// buriedExploreDepth is the vertical offset (blocks below the mine-search
// anchor) used for blind-search exploration waypoints. Config.
// MineBuriedExploreDepth, when > 0, is the operator/curriculum-chosen
// ore-band depth; <= 0 preserves the legacy blindSearchRadius()/2 formula
// so existing configs do not silently change mid-flight. For a non-mine
// blind search (unlock_vault/trial_spawner_clear, neither of which has a
// "depth" concept of their own), MineSearchRadius/MineBuriedExploreDepth
// are both naturally 0, so this resolves to 0 - stay at the search
// anchor's own Y, a sane default for a same-level structure search rather
// than the buried-ore-specific "half the radius below."
func (e *Environment) buriedExploreDepth() float64 {
	if e.cfg.MineBuriedExploreDepth > 0 {
		return float64(e.cfg.MineBuriedExploreDepth)
	}
	radius := e.blindSearchRadius()
	if radius <= 0 {
		return 0
	}
	return float64(radius) / 2
}

// cloneAreaWaypointMargin is how far inside the cloned working area's edge
// buriedExploreRadius keeps the search waypoints.
const cloneAreaWaypointMargin = 4

// buriedExploreRadius returns half of MineBuriedExploreRadius (the
// quadrant corners' horizontal distance from the mine-search anchor) —
// see that field's own doc comment for why it's decoupled from
// MineSearchRadius, which this falls back to for back-compat via
// blindSearchRadius() - that fallback also covers unlock_vault/
// trial_spawner_clear now, which have no MineSearchRadius of their own.
func (e *Environment) buriedExploreRadius() float64 {
	radius := e.cfg.MineBuriedExploreRadius
	if radius <= 0 {
		radius = e.blindSearchRadius()
	}
	if radius <= 0 {
		return 0
	}
	half := float64(radius) / 2
	// Keep the waypoints inside the cloned working area, which is centred
	// on the reset position the search is anchored at: outside it there is
	// no seeded ore to find.
	if r := e.cfg.CloneAreaRadius; e.cfg.CloneAreaFrom != nil && r > cloneAreaWaypointMargin {
		half = min(half, float64(r-cloneAreaWaypointMargin))
	}
	return half
}

// Returns how many quadrants this call newly marked (almost always 0 or 1,
// never negative) — Step's reward logic pays arrivalBonus per newly-marked
// quadrant with it (see that constant's own doc comment); Reset's own call,
// made before any reward exists to pay, simply discards it.
func (e *Environment) markExploredQuadrant(x, y, z float64) (newlyExplored int) {
	if !e.blindSearchActive() || e.blindSearchRadius() <= 0 {
		return 0
	}
	half := e.buriedExploreRadius()
	exploreDepth := e.buriedExploreDepth()
	targetY := e.mineSearchAnchorY - exploreDepth
	for idx := 0; idx < 4; idx++ {
		if e.exploredQuadrants[idx] {
			continue
		}
		qx, qz := quadrantDirection(idx)
		tx := e.mineSearchAnchorX + qx*half
		tz := e.mineSearchAnchorZ + qz*half
		if distance3(x, y, z, tx, targetY, tz) <= e.cfg.ArrivalThreshold {
			e.exploredQuadrants[idx] = true
			newlyExplored++
		}
	}
	return newlyExplored
}

// observationUnknownDirection is the exploration-signal companion to
// observationMineTarget (see exploredQuadrants' own doc comment):
// unknownDx/Dy/Dz point toward the nearest not-yet-entered horizontal
// quadrant around this episode's mine-search anchor, scaled the same way
// mineDx/Dy/Dz is — an actual block delta from (x, y, z), not a unit
// vector. The Y component always aims half the search radius *below* the
// anchor (see exploredQuadrants' own doc comment on why this is downward-
// only, not a per-quadrant choice) - 0 for a non-mine blind search, see
// buriedExploreDepth's own doc comment. valid is false (dx/dy/dz left at
// the zero value) outside blindSearchActive() episodes (mine_buried/
// chain_mine, or - generalized, docs/plans/32-cross-task-exploration-and-
// search.md (mc-rsi-trainer, local/untracked) - unlock_vault/
// trial_spawner_clear[_ominous]), once the real target has ever been
// found (blindSearchTargetFound() — a strictly better signal exists from
// then on: mineDx/Dy/Dz for mine, vaultDx/Dy/Dz-style fields for the
// others), every quadrant has already been entered, or blindSearchRadius()
// isn't positive (mirrors FindVisibleBlock's own "<=0 means not
// meaningfully configured" handling rather than inventing a different
// convention here).
func (e *Environment) observationUnknownDirection(x, y, z float64) (dx, dy, dz float64, valid bool) {
	if !e.blindSearchActive() || e.blindSearchTargetFound() || e.blindSearchRadius() <= 0 {
		return 0, 0, 0, false
	}
	half := e.buriedExploreRadius()
	exploreDepth := e.buriedExploreDepth()
	targetY := e.mineSearchAnchorY - exploreDepth
	bestDistSq := math.MaxFloat64
	for idx := 0; idx < 4; idx++ {
		if e.exploredQuadrants[idx] {
			continue
		}
		qx, qz := quadrantDirection(idx)
		ddx := e.mineSearchAnchorX + qx*half - x
		ddy := targetY - y
		ddz := e.mineSearchAnchorZ + qz*half - z
		if distSq := ddx*ddx + ddy*ddy + ddz*ddz; distSq < bestDistSq {
			bestDistSq, dx, dy, dz, valid = distSq, ddx, ddy, ddz, true
		}
	}
	return dx, dy, dz, valid
}

// quadrantDirection is the ±1-per-axis horizontal direction (bit0/1 =
// x/z >= 0) for a given quadrant index 0-3 — see exploredQuadrants' own
// doc comment.
func quadrantDirection(idx int) (dx, dz float64) {
	dx, dz = -1, -1
	if idx&1 != 0 {
		dx = 1
	}
	if idx&2 != 0 {
		dz = 1
	}
	return dx, dz
}

// refreshMineTarget re-resolves the nearest currently-visible instance of
// mineTargetBlockInUse() and stores it into e.mineX/Y/Z/mineVisible, for
// observation/reward purposes. Called once at Reset and once per Step
// (after that step's dispatch — see Step), not more: unlike TargetOffset's
// fixed point, mining consumes its target, so the nearest visible instance
// can genuinely change step to step as blocks are broken (docs/plans/
// RL_ACTION_SPACE_EXPANSION.md Phase 2a) and needs re-resolving regularly,
// but Step reads the *previous* call's cached result as "before this step"
// state (see its mined-this-step check) rather than re-resolving twice per
// call — the same caching shape prevDistance/prevHealth already use.
// Leaves e.mineVisible=false without error if the resolved target is unset
// (the common case for instances that don't pose a mining task) or if
// FindVisibleBlock simply finds nothing in range; only a genuine
// FindVisibleBlock error (e.g. world/block-manager not ready) is returned.
//
// For a buried-style task (mineTargetMemoryEnabled() - MineTargetBuried, or
// a ChainMine stage gathering toward one), e.mineVisible is deliberately
// never set true by rememberedMineTarget's persistent-memory fallback below
// — only by a genuine live sighting (FindVisibleBlock or
// RevealedBlocksReporter). resolveDispatch's ActionMine case dispatches
// straight at e.mineX/Y/Z (coordArgs), and MineBlockAt's own approach
// assumes a block it can already stand next to - true for a live sighting
// of buried ore (visibility already implies the bot's own digging exposed
// it) but not for a remembered one, which is very often still fully encased
// in undug stone (found live, 2026-11-24/25: this conflation sent
// ActionMine/ActionMineRemembered at buried, unreachable memory positions
// constantly - see ApproachOptions.SkipUnreachableFallback's own doc comment
// for the immediate fail-fast fix, and Config.UseMineTargetMemory's doc
// comment for this one). mineKnownX/Y/Z/mineEverSeen, not mineVisible, is
// what a memory hit feeds instead for that case - the same field
// ActionGoToTarget's own dispatch (currentGoToTarget) already uses to
// walk/dig back toward a target glimpsed live earlier and then lost from
// sight, reused here so a remembered position gets the identical safe,
// incremental dig-there treatment instead of a single unsupervised
// long-range walk. Once that digging genuinely exposes the block, the live
// FindVisibleBlock call below picks it up on some later step exactly as it
// already does today, and e.mineVisible/ActionMine take over unchanged.
// Outside a buried-style task, this conflation is harmless (a remembered
// surface/container sighting is usually already walkable-adjacent), so a
// memory hit still feeds e.mineVisible directly there, unchanged from
// UseMineTargetMemory's original (2026-11-17) behavior.
//
// Known cost tradeoff, not solved here: this runs FindVisibleBlock once per
// step whenever a target is configured, regardless of which action
// was dispatched, plus a second FindVisibleBlock call inside the "mine"
// action's own Execute on steps that actually dispatch ActionMine (see
// action.go's resolveDispatch). Acceptable for now; revisit (e.g. shrinking
// MineSearchRadius, or resolving less often) if it matters in practice.
func (e *Environment) refreshMineTarget(ctx context.Context) error {
	target := e.mineTargetBlockInUse()
	if target != e.mineTargetNameInUse {
		// The effective mine target just changed (a ChainMine-stage chain
		// switching from the gathered log to the buried block, or a fresh
		// episode) — any remembered position belonged to the old target.
		e.mineKnownX, e.mineKnownY, e.mineKnownZ, e.mineEverSeen = 0, 0, 0, false
		e.mineKnownFromMemory = false
		e.mineKnownMemoryRejected = nil
		e.mineRememberedDirectUnreachable = nil
		e.mineTargetNameInUse = target
	}

	// Drain revealed-block sightings unconditionally (same convention as
	// DrainBrokenBlocks - the agent's buffer must be drained every Step
	// regardless of task or it grows without bound), before the live
	// FindVisibleBlock scan below so a found result there always wins as
	// the freshest known-good position. See RevealedBlocksReporter's own
	// doc comment for why this fallback exists.
	if reporter, ok := e.agent.(RevealedBlocksReporter); ok {
		if revealed := reporter.DrainRevealedBlocks(); target != "" {
			for _, b := range revealed {
				if !strings.EqualFold(b.BlockName, target) {
					continue
				}
				e.mineKnownX, e.mineKnownY, e.mineKnownZ, e.mineEverSeen = float64(b.X)+0.5, float64(b.Y)+0.5, float64(b.Z)+0.5, true
				e.mineKnownFromMemory = false
			}
		}
	}

	if target == "" {
		e.mineX, e.mineY, e.mineZ, e.mineVisible = 0, 0, 0, false
		e.mineRememberedCandidateExists = false
		return nil
	}
	// One unconditional, unbounded STORE lookup per Step - independent of
	// mineTargetMemoryEnabled()/Config.UseMineTargetMemory (unlike the
	// dig-there routing below), since both mineRememberedCandidateExists
	// below and rememberedMineTarget's routing further down need to see
	// the same result, and this means Step costs exactly the one store
	// query it always did before mineRememberedCandidateExists existed.
	// mineRememberedCandidateExists itself, however, is no longer a pure
	// mirror of this unbounded lookup - see mineRememberedWithinRange's
	// own doc comment for why a distance bound was added there 2026-11-28.
	sightingPos, sightingFound := e.mineRememberedSighting(target)
	withinRange := sightingFound
	if withinRange {
		if botPos, _, _, ok := e.agent.GetPosition(); ok {
			withinRange = e.mineRememberedWithinRange(botPos, sightingPos)
		}
	}
	e.mineRememberedCandidateExists = withinRange && !e.isMineRememberedDirectUnreachable(sightingPos)
	x, y, z, found, err := e.agent.FindVisibleBlock(ctx, target, e.cfg.MineSearchRadius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving mine target: %w", err)
	}
	e.mineX, e.mineY, e.mineZ, e.mineVisible = x, y, z, found
	if found {
		e.mineKnownX, e.mineKnownY, e.mineKnownZ, e.mineEverSeen = x, y, z, true
		e.mineKnownFromMemory = false
		return nil
	}

	// The dig-there-first treatment below (routing a memory hit through
	// mineKnownX/mineEverSeen instead of mineVisible directly) is scoped
	// to mineTargetMemoryEnabled() - the same gate memory_reset.go's own
	// applyMemoryReset already uses to decide whether this episode poses
	// buried mining's particular reachability problem at all
	// (MineTargetBuried, or a ChainMine stage gathering toward one).
	// Outside that, a remembered position is very likely already
	// walkable-adjacent (that's usually what made it visible in the
	// first place for an ordinary surface mine task), so this preserves
	// UseMineTargetMemory's original (2026-11-17) behavior unchanged:
	// straight into mineVisible, no dig-there detour, no arrival
	// safeguard needed because there's nothing buried to dig through.
	if !e.mineTargetMemoryEnabled() {
		if memX, memY, memZ, memFound := e.rememberedMineTarget(target, sightingPos, sightingFound); memFound {
			e.mineX, e.mineY, e.mineZ, e.mineVisible = memX, memY, memZ, true
			e.mineKnownX, e.mineKnownY, e.mineKnownZ, e.mineEverSeen = memX, memY, memZ, true
		}
		return nil
	}

	if e.mineEverSeen {
		// Already tracking a known target - either live-sighted earlier
		// (mineKnownFromMemory false, the pre-existing behavior, left
		// untouched) or a memory-sourced one not yet arrived at. Either
		// way, keep heading there rather than letting a fresh memory
		// lookup below override it mid-approach - the one exception is a
		// memory-sourced target just arrived at with nothing to show for
		// it, which gives up on it (rejectMineKnownMemory) before falling
		// through to look for a fresh one this same step.
		if !e.mineKnownFromMemory || !e.arrivedAtMineKnown() {
			return nil
		}
		e.rejectMineKnownMemory()
	}

	if memX, memY, memZ, memFound := e.rememberedMineTarget(target, sightingPos, sightingFound); memFound {
		e.mineKnownX, e.mineKnownY, e.mineKnownZ, e.mineEverSeen = memX, memY, memZ, true
		e.mineKnownFromMemory = true
	}
	return nil
}

// arrivedAtMineKnown reports whether the bot is within Config.
// ArrivalThreshold of mineKnownX/Y/Z right now - the same "close enough"
// semantics markExploredQuadrant's own quadrant-arrival check already uses.
// false (not arrived) if the bot's position isn't known, so an unknown
// position never triggers rejectMineKnownMemory's give-up - the safe
// default is to keep heading there.
func (e *Environment) arrivedAtMineKnown() bool {
	pos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return false
	}
	return distance3(pos.X, pos.Y, pos.Z, e.mineKnownX, e.mineKnownY, e.mineKnownZ) <= e.cfg.ArrivalThreshold
}

// rejectMineKnownMemory gives up on the current memory-sourced
// mineKnownX/Y/Z: records it (rounded to whole blocks) in
// mineKnownMemoryRejected, so rememberedMineTarget's own lookup below skips
// it rather than immediately re-offering the exact same stale or
// deliberately-wrong sighting as "the nearest remembered one" again next
// step, and resets mineEverSeen/mineKnownFromMemory so currentGoToTarget()
// falls back to blind exploration again starting this same step. Two
// callers: refreshMineTarget, once the bot has arrived at a memory-sourced
// known target without it ever turning visible, and Step's own dispatch-
// result handling, the moment a movetoquiet dispatch toward one fails with
// models.ErrGoalUnreachable - a structural fact that means the bot can
// never arrive there in the first place, an even stronger case for giving
// up than merely having arrived and found nothing. See mineKnownFromMemory's
// own doc comment for why neither caller ever applies to a live-sighted
// known target.
func (e *Environment) rejectMineKnownMemory() {
	if e.mineKnownMemoryRejected == nil {
		e.mineKnownMemoryRejected = make(map[[3]int]bool)
	}
	e.mineKnownMemoryRejected[roundedBlock(e.mineKnownX, e.mineKnownY, e.mineKnownZ)] = true
	e.mineKnownX, e.mineKnownY, e.mineKnownZ, e.mineEverSeen, e.mineKnownFromMemory = 0, 0, 0, false, false
}

// isMineRememberedDirectUnreachable reports whether pos (rounded to a whole
// block) is in mineRememberedDirectUnreachable - see that field's own doc
// comment for what populates it and why mineRememberedCandidateExists is its
// only consumer.
func (e *Environment) isMineRememberedDirectUnreachable(pos models.V3) bool {
	return e.mineRememberedDirectUnreachable[roundedBlock(pos.X, pos.Y, pos.Z)]
}

// rejectMineRememberedDirect records pos (rounded to a whole block) in
// mineRememberedDirectUnreachable - called from Step once a dispatched
// mineremembered action fails with models.ErrNoInteractPosition, so
// actionLegal's ActionMineRemembered gate stops offering this exact
// position again this episode. See that field's own doc comment for why
// this leaves rememberedMineTarget's own goto-based routing untouched.
func (e *Environment) rejectMineRememberedDirect(pos models.V3) {
	if e.mineRememberedDirectUnreachable == nil {
		e.mineRememberedDirectUnreachable = make(map[[3]int]bool)
	}
	e.mineRememberedDirectUnreachable[roundedBlock(pos.X, pos.Y, pos.Z)] = true
}

// roundedBlock rounds x/y/z to the nearest whole-block coordinate, as a map
// key for mineKnownMemoryRejected - sighting positions are block-cell
// coordinates (optionally +0.5-centered, see RevealedBlocksReporter's own
// call site) rather than exact floats, so rounding is exact, not lossy,
// for every value this is ever called with.
func roundedBlock(x, y, z float64) [3]int {
	return [3]int{int(math.Round(x)), int(math.Round(y)), int(math.Round(z))}
}

// mineRememberedSighting does the one, unconditional, unbounded lookup
// per Step that both mineRememberedCandidateExists (actionLegal's own
// gate) and rememberedMineTarget below are built from - no distance
// bound, no Config.UseMineTargetMemory/mineTargetMemoryEnabled() gate.
// Mirrors exactly what ActionMineRemembered's own dispatch
// (agent.MineRememberedBlock, via models.WorldMemoryAgent) would find,
// since both are backed by the same underlying store on the real agent -
// see mineRememberedCandidateExists' own doc comment for why actionLegal
// needs this unconditional result, not rememberedMineTarget's narrower,
// routing-specific one. found=false (zero V3) if the live agent doesn't
// implement MineTargetMemoryAgent, the store has nothing, or the lookup
// itself errors.
func (e *Environment) mineRememberedSighting(target string) (pos models.V3, found bool) {
	locator, ok := e.agent.(MineTargetMemoryAgent)
	if !ok {
		return models.V3{}, false
	}
	pos, found, err := locator.NearestRememberedBlock(target)
	if err != nil {
		return models.V3{}, false
	}
	return pos, found
}

// rememberedMineTarget falls back to the persistent world-memory store
// for target when live LOS (FindVisibleBlock) can't currently see it —
// see Config.UseMineTargetMemory's own doc comment (task.go). Feeds
// mineKnownX/Y/Z/mineEverSeen only, not mineVisible/mineDx/Dy/Dz for a
// buried-style task - see refreshMineTarget's own doc comment for why a
// remembered position gets routed through the same dig-there-first
// treatment a live sighting lost from view already uses, rather than
// treated as directly mineable.
//
// A stale or wrong memory accepted here is not harmless to send the bot
// walking/digging toward for free, the way it is once actually standing
// next to it (MineBlockAt re-reads live block state on arrival and is a
// safe no-op if it's air) - see rejectMineKnownMemory for what happens
// once the bot arrives at a memory-sourced position and it never panned
// out.
//
// Applies Config.UseMineTargetMemory's own gate, the rejection list, and
// the distance bound on top of sightingPos/sightingFound
// (mineRememberedSighting's result for this same Step, passed in rather
// than re-queried, so there's exactly one store lookup per Step
// regardless of how many of this function's callers need it).
func (e *Environment) rememberedMineTarget(target string, sightingPos models.V3, sightingFound bool) (x, y, z float64, found bool) {
	if !e.cfg.UseMineTargetMemory || !sightingFound {
		return 0, 0, 0, false
	}
	pos := sightingPos
	if e.mineKnownMemoryRejected[roundedBlock(pos.X, pos.Y, pos.Z)] {
		// Already walked to this exact remembered position once this
		// episode and found nothing there - see rejectMineKnownMemory's
		// own doc comment for why this doesn't look for a second-nearest
		// alternative instead.
		return 0, 0, 0, false
	}
	botPos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return 0, 0, 0, false
	}
	if !e.mineRememberedWithinRange(botPos, pos) {
		return 0, 0, 0, false
	}
	return pos.X, pos.Y, pos.Z, true
}

// mineRememberedWithinRange reports whether sightingPos is close enough to
// botPos for a buried-style search to treat it as a real candidate -
// bounded by buriedExploreRadius() for a buried-style task, not
// MineSearchRadius - that one bounds the live FindVisibleBlock search
// (deliberately tight, since anything live-visible is already close by
// construction), but the footprint memory-reset.go's own clear/seed
// feature actually populates is buriedExploreRadius()'s (half of Config.
// MineBuriedExploreRadius, falling back to MineSearchRadius/2) - found
// live, 2026-11-25: this run's curriculum sets MineSearchRadius=16 but
// MineBuriedExploreRadius=80 (half=40), so bounding by the former would've
// silently ignored the majority of what gets seeded. Outside a
// buried-style task, MineSearchRadius remains the right bound - unchanged
// from UseMineTargetMemory's original (2026-11-17) behavior.
//
// Originally only applied to rememberedMineTarget's own goto-based
// routing below, deliberately left out of mineRememberedCandidateExists
// (actionLegal's ActionMineRemembered gate) on the theory that gate had to
// mirror ActionMineRemembered's own dispatch-time lookup exactly, which
// has no distance bound of its own. Found live, 2026-11-28: with no bound
// there at all, the persistent world-memory store's "nearest remembered
// sighting" for a block name can resolve to one well over a thousand
// blocks away if nothing closer has ever been recorded for it, and
// ActionMineRemembered's own dispatch has no clamp like
// dispatchGoToTarget's blindExploreStepDistance either - the resulting
// MoveTo/tunnel execution took 5, then 6.5, then 8.5+ minutes (growing on
// each retry) before timing out, during which that one environment's Step
// calls were effectively frozen the whole time (confirmed live: a bot
// spectated "standing still at the end of a deep mine" for 16+ minutes
// straight). mineRememberedCandidateExists now applies this same bound
// too, so the fast direct-mine shortcut stays scoped to what it can
// actually reach quickly - the goto-based system remains free to slowly
// close a large distance over many clamped steps if the policy chooses
// to, exactly as it already does for blind exploration.
func (e *Environment) mineRememberedWithinRange(botPos, sightingPos models.V3) bool {
	radius := float64(e.cfg.MineSearchRadius)
	if e.mineTargetMemoryEnabled() {
		if r := e.buriedExploreRadius(); r > 0 {
			radius = r
		}
	}
	if radius <= 0 {
		radius = float64(DefaultConfig().MineSearchRadius)
	}
	dx, dy, dz := sightingPos.X-botPos.X, sightingPos.Y-botPos.Y, sightingPos.Z-botPos.Z
	return dx*dx+dy*dy+dz*dz <= radius*radius
}

// refreshSleepTarget mirrors refreshMineTarget exactly, searching for a bed
// instead of a named block: a safe no-op (sleepVisible left false) when
// Config.SleepSearchRadius <= 0, since that's what "this Environment
// instance doesn't pose a sleep task" means for Sleep (there is no
// companion target-name field to gate on, unlike Mine/Craft - see
// Config.SleepSearchRadius's own doc comment).
func (e *Environment) refreshSleepTarget(ctx context.Context) error {
	e.refreshTimeOfDay()
	if e.cfg.SleepSearchRadius <= 0 {
		e.sleepX, e.sleepY, e.sleepZ, e.sleepVisible = 0, 0, 0, false
		return nil
	}
	pos, found, err := e.agent.FindNearestBed(ctx, e.cfg.SleepSearchRadius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving sleep target: %w", err)
	}
	e.sleepX, e.sleepY, e.sleepZ, e.sleepVisible = pos.X, pos.Y, pos.Z, found
	return nil
}

// refreshPortalTarget mirrors refreshSleepTarget exactly, searching for a
// nether_portal/end_portal/end_gateway instead of a bed: a safe no-op
// (portalVisible left false) when Config.PortalSearchRadius <= 0, since
// that's what "this Environment instance doesn't pose a dimension-transfer
// task" means (see Config.PortalSearchRadius's own doc comment).
func (e *Environment) refreshPortalTarget(ctx context.Context) error {
	if e.cfg.PortalSearchRadius <= 0 {
		e.portalX, e.portalY, e.portalZ, e.portalVisible = 0, 0, 0, false
		return nil
	}
	pos, found, err := e.agent.FindNearestPortal(ctx, e.cfg.PortalSearchRadius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving portal target: %w", err)
	}
	e.portalX, e.portalY, e.portalZ, e.portalVisible = pos.X, pos.Y, pos.Z, found
	return nil
}

// refreshPortalFrameTarget mirrors refreshPortalTarget's own shape
// exactly, searching for an unlit frame instead of a lit portal block: a
// safe no-op (portalFrameVisible left false) when
// Config.LightPortalSearchRadius <= 0 (see its own doc comment).
func (e *Environment) refreshPortalFrameTarget(ctx context.Context) error {
	if e.cfg.LightPortalSearchRadius <= 0 {
		e.portalFrame, e.portalFrameVisible = models.PortalFrame{}, false
		return nil
	}
	frame, found, err := e.agent.FindPortalFrame(ctx, e.cfg.LightPortalSearchRadius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving portal frame target: %w", err)
	}
	e.portalFrame, e.portalFrameVisible = frame, found
	return nil
}

// vaultBlockName is the exact block refreshVaultTarget searches for -
// docs/plans/28-trial-chamber-readiness.md (local to mc-rsi-trainer,
// untracked), gap 3. Mirrors craftingTableBlock's own placement (a
// plain string constant local to this package, not shared with the
// agent package's own separate vaultBlockName in actions/commands.go -
// same small, acceptable duplication craftingTableBlock already has
// against agent/craft.go's inline literal).
const vaultBlockName = "minecraft:vault"

// vaultKeyItemName mirrors agent.vaultKeyItemName's own doc comment
// (separately defined there, same small duplication vaultBlockName
// already has against actions/commands.go's own copy) - ActionUseVault's
// own held-key legality gate reads this via LiveAgent.IsEquipped.
const vaultKeyItemName = "minecraft:trial_key"

// refreshVaultTarget mirrors refreshPortalTarget's own shape exactly,
// searching for a vault instead of a portal via FindVisibleBlock (the
// same primitive mineX/Y/Z/mineVisible already use, not a dedicated
// FindNearest* wrapper - a vault has no vehicle-like orientation/frame
// state worth a dedicated method, unlike FindNearestPortal/
// FindPortalFrame): a safe no-op (vaultVisible left false, vaultState
// cleared) when Config.UnlockVaultSearchRadius <= 0 (see its own doc
// comment). When a vault is visible, also reads its current vault_state
// blockstate property via GetBlockPropertiesAt - the before/after value
// Step compares to compute vaultRewardBonus.
func (e *Environment) refreshVaultTarget(ctx context.Context) error {
	if e.cfg.UnlockVaultSearchRadius <= 0 {
		e.vaultX, e.vaultY, e.vaultZ, e.vaultVisible, e.vaultState = 0, 0, 0, false, ""
		return nil
	}
	x, y, z, found, err := e.agent.FindVisibleBlock(ctx, vaultBlockName, e.cfg.UnlockVaultSearchRadius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving vault target: %w", err)
	}
	e.vaultX, e.vaultY, e.vaultZ, e.vaultVisible = x, y, z, found
	e.vaultState = ""
	if found {
		if props, loaded := e.agent.GetBlockPropertiesAt(int(x), int(y), int(z)); loaded {
			e.vaultState = props["vault_state"]
		}
	}
	return nil
}

// trialSpawnerBlockName is the exact block refreshTrialSpawnerTarget
// searches for - docs/plans/28-trial-chamber-readiness.md (local to
// mc-rsi-trainer, untracked), gap 1.
const trialSpawnerBlockName = "minecraft:trial_spawner"

// refreshTrialSpawnerTarget mirrors refreshVaultTarget's exact shape,
// tracking a minecraft:trial_spawner block's own trial_spawner_state
// instead of a vault's vault_state: a safe no-op (trialSpawnerVisible
// left false, trialSpawnerState cleared) when
// Config.TrialSpawnerSearchRadius <= 0 (see its own doc comment).
// Deliberately read-only - unlike refreshVaultTarget, nothing in this
// package ever dispatches an action keyed to this block; the wave is
// cleared by ordinary ActionCombat against whatever CombatTargetMobType
// the episode already configures (see Config.TrialSpawnerSearchRadius's
// own doc comment for why combat's existing per-refresh retargeting
// already does the job unmodified).
func (e *Environment) refreshTrialSpawnerTarget(ctx context.Context) error {
	if e.cfg.TrialSpawnerSearchRadius <= 0 {
		e.trialSpawnerX, e.trialSpawnerY, e.trialSpawnerZ, e.trialSpawnerVisible, e.trialSpawnerState = 0, 0, 0, false, ""
		return nil
	}
	x, y, z, found, err := e.agent.FindVisibleBlock(ctx, trialSpawnerBlockName, e.cfg.TrialSpawnerSearchRadius)
	if err != nil {
		return fmt.Errorf("rlenv: resolving trial spawner target: %w", err)
	}
	e.trialSpawnerX, e.trialSpawnerY, e.trialSpawnerZ, e.trialSpawnerVisible = x, y, z, found
	e.trialSpawnerState = ""
	if found {
		if props, loaded := e.agent.GetBlockPropertiesAt(int(x), int(y), int(z)); loaded {
			e.trialSpawnerState = props["trial_spawner_state"]
		}
	}
	return nil
}

// vanillaSleepWindowStart/End are the Time-of-day tick bounds (0-23999,
// see models.World.GetTimeOfDay's own doc comment) within which vanilla
// allows a player to enter a bed - minecraft.wiki/w/Daylight_cycle's own
// documented values (dusk at 12542, just before sunrise at 23459), not a
// guess. Verify this live against the actual target server version before
// relying on it for anything beyond this environment's own legality gate -
// see docs/plans/SLEEP_ACTION_PLAN.md (local/untracked) for why.
const (
	vanillaSleepWindowStart = 12542
	vanillaSleepWindowEnd   = 23459
	ticksPerDay             = 24000

	// sleptThroughNightMorningTolerance bounds how far past tick 0
	// e.timeOfDayTicks may sit for sleptThroughNight (below) to still
	// credit it as a genuine sleep-skip. Vanilla's own sleep mechanic sets
	// the time to the exact next multiple of ticksPerDay - tick 0 of the
	// new day, precisely, not "sometime in the morning" - so a sample
	// landing well past 0 is evidence against this particular backward
	// jump being that event. Found live, 2026-11-01 (docs/plans/21-buried-
	// mining-success.md's own triage): a `-shared-server` run with Sleep
	// entirely disabled (Config.SleepSearchRadius == 0 everywhere) still
	// logged `doneReason="slept"` as the single largest success-reward
	// contributor. Root cause: the server's own tick rate was boosted to
	// 300/day (vanilla is 20), so one full day (ticksPerDay) elapses in
	// ~80 real seconds - comfortably less than one Step's own dispatch
	// can take (a mine/pathfind retry easily runs tens of seconds). The
	// *un-gated* earlier version of this check treated ANY backward jump
	// out of vanillaSleepWindowStart/End (nearly half the day) as proof
	// of sleep; an ordinary multi-lap clock wraparound between two
	// samples satisfies that just as well, landing anywhere in [0,
	// ticksPerDay), with no one ever attempting ActionSleep.
	//
	// This tolerance doesn't eliminate that residual risk once Sleep IS
	// enabled (a long single Step can still drift meaningfully past 0 by
	// the time this bot happens to sample it, and multiple wraps could in
	// principle land inside this same narrow band too) - it reduces the
	// false-positive surface from ~45% of the day
	// (vanillaSleepWindowEnd-vanillaSleepWindowStart) to this tolerance's
	// own, much smaller share of ticksPerDay. A fully precise fix would
	// need this Environment to also know the server's actual tick rate
	// (to bound how many ticks one Step's own wall-clock duration could
	// plausibly advance) rather than inferring it from the tick value
	// alone; not implemented - revisit only if live data on a Sleep-
	// enabled run shows this tolerance is still too generous.
	sleptThroughNightMorningTolerance = 1000
)

// refreshTimeOfDay caches the world's current time of day and whether
// it's within vanillaSleepWindowStart/End, via the WalkabilityAgent
// optional capability (GetWorld/BlockShapeManager - same interface
// environment.go's own terrain-snap-after-reset logic already uses, see
// that call site's own doc comment). Leaves timeOfDayKnown false (and
// sleepWindowActive false) if the concrete agent doesn't implement it, or
// the server hasn't sent an Update Time packet yet - the same
// "not yet known" convention healthKnown/mineVisible already use, not an
// error.
func (e *Environment) refreshTimeOfDay() {
	timeAgent, ok := e.agent.(TimeOfDayAgent)
	if !ok {
		e.timeOfDayTicks, e.timeOfDayKnown, e.sleepWindowActive = 0, false, false
		return
	}
	ticks, known := timeAgent.GetTimeOfDay()
	e.timeOfDayTicks, e.timeOfDayKnown = ticks, known
	e.sleepWindowActive = known && ticks >= vanillaSleepWindowStart && ticks <= vanillaSleepWindowEnd
}

// refreshDimension mirrors refreshTimeOfDay's own shape exactly, for
// portalRewardBonus's before/after comparison (reward.go) instead of
// sleptThroughNight's.
func (e *Environment) refreshDimension() {
	typeID, name, initialized := e.agent.GetDimension()
	e.dimensionTypeID, e.dimensionName, e.dimensionInitialized = typeID, name, initialized
}

// sneakToggleCooldownSteps is how many consecutive Steps must pass after
// IsSneaking() actually changes value before another real change is "not
// too soon" to avoid sneakThrashPenalty (reward.go). Steps, not wall-clock
// time, deliberately: unlike movement, a sneak dispatch resolves
// essentially instantly (no StepTimeout wait - actions/commands.go's
// StartSneakQuiet/StopSneakQuiet), so nothing else gates how fast
// consecutive Steps can fire, and the policy reasons in Steps regardless
// of how much or little wall-clock time any given one takes. 4 is short
// enough that one legitimate on/off cycle for a real, brief threat
// encounter clears it easily, long enough to catch the back-to-back
// ping-pong found live, mc-rsi-trainer, 2026-12-23 (10+ toggles/second -
// every one of those was well under 4 Steps apart from the last).
const sneakToggleCooldownSteps = 4

// Step implements rl.Environment.
//
// Movement completion, resolved via models.Completion: actions.MoveToQuiet.Execute
// (what "movetoquiet" dispatches to) launches MoveTo (notifyChat=false)
// in its own goroutine and returns immediately, but as of
// models.ActionRegistry's uniform completion signal (see
// models/completion.go), that goroutine's
// eventual outcome is available via the models.Completion Execute
// returns — closing the "done signal" gap RL_POLICY_INTEGRATION_PLAN.md
// item 3 flagged. Step waits on that Completion, bounded by
// Config.StepTimeout, instead of polling position for a proxy signal.
// A step timing out (the Completion hasn't resolved yet) is treated as a
// normal, non-fatal outcome — the episode continues, and the dispatched
// move may still be running in the background past this Step call.
func (e *Environment) Step(ctx context.Context, action rl.Action) (rl.StepResult, error) {
	if !e.episodeStarted {
		return rl.StepResult{}, fmt.Errorf("rlenv: Step called before Reset")
	}
	e.lastSubgoalTermination = ""

	startPos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return rl.StepResult{}, errPositionUnknown
	}
	// Where an action left running by an earlier step took the bot in
	// between steps (goal_approach.go).
	e.noteGoalApproach(startPos.X, startPos.Y, startPos.Z)
	e.moveAwayFromDamage(ctx)

	dispatch, shouldDispatch, err := e.resolveDispatch(action)
	if err != nil {
		return rl.StepResult{}, err
	}

	// An action that timed out stays in e.inflight, running unsupervised,
	// until shouldDispatch is true again on some later Step (cancelInflight
	// is only ever called from inside that branch below). If the policy
	// reacts to the timeout by choosing ActionWait, or anything
	// actionLegal currently forbids, rather than re-choosing the same
	// action, shouldDispatch is false here and the whole dispatch block
	// below is skipped - so without this, e.consecutiveStepTimeouts never
	// advances past the single increment the original timeout already
	// produced, and the stuck action keeps running, invisible to
	// MaxConsecutiveStepTimeouts, for the rest of the episode.
	// StuckTimeout's own bit-exact observation check doesn't catch this
	// either - a wedged bot's physics still jitters by float noise even
	// with nothing new dispatched.
	//
	// Found live, 2026-11-07/08 (docs/plans/21-buried-mining-success.md):
	// a bot wedged trying to Descend one block kept this exact shape for
	// roughly two hours across several episodes, re-pathfinding to the
	// same unreachable step every few seconds the whole time -
	// consecutiveStepTimeouts stuck at 1 throughout, since the policy had
	// moved on to ActionWait after the first timeout.
	if !shouldDispatch && e.inflight != nil {
		e.consecutiveStepTimeouts++
		if pos, _, _, ok := e.agent.GetPosition(); ok {
			log.Printf("rlenv: step dispatched nothing while an earlier action %s (target=%s) from (%.2f,%.2f,%.2f) is still inflight at (%.2f,%.2f,%.2f)%s - consecutiveStepTimeouts now %d agent=%s", e.inflight.name, e.inflight.targetKind, e.inflight.fromX, e.inflight.fromY, e.inflight.fromZ, pos.X, pos.Y, pos.Z, e.navigationSummary(e.inflight.name), e.consecutiveStepTimeouts, e.agent.Name())
		}
	}

	// e.mineX/Y/Z/mineVisible still hold whatever the previous Step (or
	// Reset) last resolved — read here as "before this step's action"
	// state, regardless of whether that action was ActionMine (mirrors
	// refreshMineTarget's own doc comment on why this isn't gated to
	// mine-dispatch steps).
	prevMineX, prevMineY, prevMineZ, prevMineVisible := e.mineX, e.mineY, e.mineZ, e.mineVisible
	prevMineBlockName := ""
	if prevMineVisible {
		prevMineBlockName = e.agent.BlockNameAt(int(prevMineX), int(prevMineY), int(prevMineZ))
	}
	// prevMineBuriedExists mirrors prevMineVisible's own "before this
	// step" caching shape — see BuriedTargetAgent's doc comment for why
	// this exists alongside the prevMineVisible-gated check above, not
	// instead of it.
	prevMineBuriedExists := e.mineBuriedExists
	// prevDropItemName/prevDropItemCount back collectDrops' own diagnostic
	// log (see its call site) only — this step's mine target's actual drop
	// item name (see dropItemNameFor) and the bot's held count of it before
	// this step's own action runs. Captured here, before dispatch, so that
	// log can tell "nothing was collected at all" apart from "something was
	// collected, just not by collectDrops itself" - e.g. vanilla's own
	// passive pickup, which can beat collectDrops to a drop landing within
	// about a block of the bot (see Config.CollectDrops own doc comment)
	// and would otherwise look identical in this log to a drop that was
	// simply lost. Never read for anything but that log.
	prevDropItemName := e.dropItemNameFor(e.mineTargetBlockInUse())
	prevDropItemCount := 0
	if prevDropItemName != "" {
		prevDropItemCount = e.agent.InventoryCount(prevDropItemName)
	}
	// e.craftCount still holds whatever the previous Step (or Reset) last
	// resolved — read here as "before this step's action" state, regardless
	// of whether that action was ActionCraft (mirrors prevMineVisible's own
	// reasoning above).
	prevCraftCount := e.craftCount
	// e.equipReady mirrors prevCraftCount's own reasoning above, for the
	// equip task.
	prevEquipReady := e.equipReady
	// e.pickupCount mirrors prevCraftCount's own reasoning above, for the
	// pickup task.
	prevPickupCount := e.pickupCount
	// e.placeCount mirrors prevPickupCount's own reasoning above, for the
	// standalone placement task.
	prevPlaceCount := e.placeCount
	// e.gunpowderCount mirrors prevPlaceCount's own reasoning above, for
	// the creeper-gunpowder task.
	prevGunpowderCount := e.gunpowderCount
	// prevMineTargetItemCount backs ActionMineRemembered's own reward
	// (minedRememberedThisStep below) — an independent InventoryCount
	// delta on Config.MineTargetBlock, not the position-based "mined"
	// signal ActionMine's own reward already uses (ActionMineRemembered
	// does its own internal memory lookup rather than acting on
	// Environment's e.mineX/Y/Z, so there's no single pre-dispatch
	// position to diff against here).
	var prevMineTargetItemCount int
	if e.cfg.MineTargetBlock != "" {
		prevMineTargetItemCount = e.agent.InventoryCount(e.cfg.MineTargetBlock)
	}
	// prevPickupEntityID/prevPickupVisible back Config.PickupAnyItem's own
	// reward check (see pickedUpThisStep below) — captured before dispatch
	// for the same reason prevCombatEntityID is.
	prevPickupEntityID := e.pickupEntityID
	prevPickupVisible := e.pickupVisible
	// e.mounted mirrors prevEquipReady's own reasoning above, for the
	// ride task.
	prevMounted := e.mounted
	// e.followed mirrors prevMounted's own reasoning above, for the
	// follow task.
	prevFollowed := e.followed
	// prevSneaking backs sneakThrashPenalty's own before/after comparison
	// (reward.go) - mirrors prevMounted/prevFollowed's own reasoning
	// exactly, just read live from the agent each time (like
	// e.agent.IsSneaking() everywhere else) rather than cached on
	// Environment, since nothing else needs it between Steps.
	prevSneaking := e.agent.IsSneaking()
	// prevCombatEntityID/prevCombatVisible mirror prevMounted's own
	// reasoning above, for the combat task — captured before dispatch so
	// Step's post-dispatch check asks "did THIS entity die," not
	// whichever entity happens to be nearest after the fact.
	prevCombatEntityID := e.combatEntityID
	prevCombatVisible := e.combatVisible
	// prevSpearEntityID/prevSpearVisible mirror prevCombatEntityID's own
	// reasoning above, for the spear-charge task.
	prevSpearEntityID := e.spearEntityID
	prevSpearVisible := e.spearVisible
	// prevMaceEntityID/prevMaceVisible mirror prevSpearEntityID's own
	// reasoning above, for the mace-smash task.
	prevMaceEntityID := e.maceEntityID
	prevMaceVisible := e.maceVisible
	// prevDimensionTypeID/prevDimensionName/prevDimensionInitialized back
	// portalRewardBonus's own reward check (see dimensionChangedThisStep
	// below) — read from the environment's own cache (refreshDimension),
	// not a fresh live call, the same reason prevTimeOfDayTicks reads
	// e.timeOfDayTicks rather than calling GetTimeOfDay() again here: this
	// must reflect the END of the *previous* step (or Reset), so a change
	// that happens between steps - not only during this step's own
	// dispatch - is still caught when e.refreshDimension() runs again
	// below.
	prevDimensionTypeID, prevDimensionName, prevDimensionInitialized := e.dimensionTypeID, e.dimensionName, e.dimensionInitialized
	// prevFrame/prevFrameVisible/prevFrameInteriorBlockName back
	// lightPortalRewardBonus's own reward check (see litThisStep below) -
	// mirrors prevMineVisible/prevMineBlockName's own reasoning exactly:
	// captured before dispatch so the comparison is "before this step"
	// vs "after," regardless of whether this step dispatches
	// ActionLightPortal specifically.
	prevFrame, prevFrameVisible := e.portalFrame, e.portalFrameVisible
	prevFrameInteriorBlockName := ""
	if prevFrameVisible {
		prevFrameInteriorBlockName = e.agent.BlockNameAt(int(prevFrame.InteriorMin.X), int(prevFrame.InteriorMin.Y), int(prevFrame.InteriorMin.Z))
	}
	// prevVaultState backs vaultRewardBonus's own reward check (see
	// vaultUnlockedThisStep below) - same before-dispatch capture
	// reasoning as prevFrame/prevFrameVisible immediately above. No
	// paired "prevVaultVisible" is needed: a vault already mid-unlock
	// (prevVaultState == "unlocking"/"ejecting") is excluded by the
	// state comparison alone, without needing to know whether it was
	// visible last step too.
	prevVaultState := e.vaultState
	// prevTrialSpawnerState backs trialSpawnerClearRewardBonus's own
	// reward check (see trialSpawnerClearedThisStep below) - same
	// reasoning as prevVaultState immediately above.
	prevTrialSpawnerState := e.trialSpawnerState

	if shouldDispatch {
		// fromPos is where the bot stood right before issuing this
		// dispatch - captured once here so every resolution branch below
		// can log it alongside the goal/current position, instead of only
		// ever logging where the bot ended up. Added 2026-12-03: a
		// permanently-unreachable goal (models.ErrGoalUnreachable) with no
		// from-position looks identical in the log whether the bot started
		// right next to it or across the map, which matters for telling a
		// geometrically-impossible target apart from a stale/desynced
		// world-model read (e.g. right after a death/respawn, which blanket-
		// wipes the agent's local chunk cache - see world.Manager.Reset's
		// own doc comment).
		fromPos, _, _, fromOk := e.agent.GetPosition()
		e.cancelInflight()
		actionCtx, cancelAction := context.WithCancel(ctx)
		completion, err := e.registry.Execute(actionCtx, dispatch.name, e.agent, dispatch.args)
		if err != nil {
			cancelAction()
			return rl.StepResult{}, fmt.Errorf("rlenv: dispatching %s: %w", dispatch.name, err)
		}
		resolved, actionErr, interruptedByDamage, err := e.awaitStep(ctx, completion)
		if err != nil {
			cancelAction()
			return rl.StepResult{}, err
		}
		if resolved {
			cancelAction()
			if actionErr != nil {
				// Counts the same as a timeout - see
				// consecutiveStepTimeouts' own doc comment for why a
				// fast, repeated failure needs the same give-up budget a
				// slow one already had - unless it was a goto to the
				// episode goal whose target cell has become unstandable
				// (its floor dug out) and a standable cell that still
				// reaches the goal exists: that retargets instead
				// (goal_approach.go).
				retargeted := false
				if (dispatch.name == moveToActionName || dispatch.name == moveToAndSneakActionName) && errors.Is(actionErr, models.ErrGoalUnreachable) {
					if tx, ty, tz, ok := e.goalApproachRetarget(); ok {
						log.Printf("rlenv: goto goal target (%.2f,%.2f,%.2f) is unreachable, retargeting to standable (%.2f,%.2f,%.2f) that still reaches it - consecutiveStepTimeouts unchanged at %d agent=%s", e.targetX, e.targetY, e.targetZ, tx, ty, tz, e.consecutiveStepTimeouts, e.agent.Name())
						e.targetX, e.targetY, e.targetZ = tx, ty, tz
						retargeted = true
					}
				}
				if !retargeted {
					e.consecutiveStepTimeouts++
				}
				if pos, _, _, ok := e.agent.GetPosition(); ok && fromOk && !retargeted {
					log.Printf("rlenv: dispatched %s (target=%s) from (%.2f,%.2f,%.2f) resolved with error at (%.2f,%.2f,%.2f): %v%s - consecutiveStepTimeouts now %d agent=%s", dispatch.name, dispatch.targetKind, fromPos.X, fromPos.Y, fromPos.Z, pos.X, pos.Y, pos.Z, actionErr, e.navigationSummary(dispatch.name), e.consecutiveStepTimeouts, e.agent.Name())
				}
				// mineRememberedDirectUnreachable's own give-up, independent
				// of (and faster than) consecutiveStepTimeouts' budget above -
				// see that field's own doc comment for why relying on the
				// shared timeout budget alone isn't enough: unrelated,
				// successfully-resolving actions interleaved with repeated
				// mineremembered failures keep resetting it before it ever
				// reaches the give-up threshold. models.ErrNoInteractPosition
				// is a deterministic fact about the remembered position right
				// now (no walkable, in-sight cell within reach - see
				// ApproachOptions.SkipUnreachableFallback), not a transient
				// fluke, so one failure is enough to stop offering this exact
				// position to the fast direct-mine shortcut again.
				if dispatch.name == mineRememberedActionName && errors.Is(actionErr, models.ErrNoInteractPosition) {
					if pos, found := e.mineRememberedSighting(e.cfg.MineTargetBlock); found {
						e.rejectMineRememberedDirect(pos)
					}
				}
				// A memory-sourced known target (mineKnownFromMemory) the
				// pathfinder itself has just declared structurally
				// unreachable (models.ErrGoalUnreachable - no walkable-or-
				// mineable cell within its own goal radius, not a transient
				// miss) can never satisfy arrivedAtMineKnown's own give-up
				// condition either, since the bot will never actually
				// arrive there to trigger it. Left alone, the exact same
				// doomed dispatch repeats every step for the rest of the
				// episode - functionally the same unbounded-retry problem
				// the original ActionMineRemembered incident had, just
				// surfacing through this goto-based fallback instead -
				// found live, 2026-11-28: the same handful of memory-
				// sourced positions re-dispatched and rejected identically
				// for minutes at a time, still accounting for the bulk of
				// mine_buried's truncations after the mineRememberedDirectUnreachable
				// and stale-depth fixes. Give up immediately, the same way
				// rejectMineKnownMemory already does for "arrived and found
				// nothing" - "can never arrive" is an even stronger case for
				// giving up right away, not a weaker one.
				if dispatch.name == moveToActionName && e.mineKnownFromMemory && errors.Is(actionErr, models.ErrGoalUnreachable) {
					e.rejectMineKnownMemory()
				}
			} else {
				if e.consecutiveStepTimeouts > 0 {
					if pos, _, _, ok := e.agent.GetPosition(); ok && fromOk {
						log.Printf("rlenv: dispatched %s (target=%s) from (%.2f,%.2f,%.2f) resolved cleanly at (%.2f,%.2f,%.2f), resetting consecutiveStepTimeouts from %d to 0 agent=%s", dispatch.name, dispatch.targetKind, fromPos.X, fromPos.Y, fromPos.Z, pos.X, pos.Y, pos.Z, e.consecutiveStepTimeouts, e.agent.Name())
					}
				}
				e.consecutiveStepTimeouts = 0
			}
		} else {
			e.inflight = &inflightAction{cancel: cancelAction, completion: completion, name: dispatch.name, targetKind: dispatch.targetKind, fromX: fromPos.X, fromY: fromPos.Y, fromZ: fromPos.Z}
			if interruptedByDamage {
				// Not the dispatched action's fault - nothing wrong with
				// it, something urgent just happened - so this does NOT
				// count toward consecutiveStepTimeouts, unlike a genuine
				// StepTimeout below. See awaitStep's own doc comment
				// (docs/plans/34-sudden-damage-interrupt.md, local to
				// mc-rsi-trainer and untracked).
				if pos, _, _, ok := e.agent.GetPosition(); ok && fromOk {
					log.Printf("rlenv: dispatched %s (target=%s) from (%.2f,%.2f,%.2f) interrupted by damage at (%.2f,%.2f,%.2f) - still running in background, consecutiveStepTimeouts unchanged at %d agent=%s", dispatch.name, dispatch.targetKind, fromPos.X, fromPos.Y, fromPos.Z, pos.X, pos.Y, pos.Z, e.consecutiveStepTimeouts, e.agent.Name())
				}
			} else {
				e.consecutiveStepTimeouts++
				if pos, _, _, ok := e.agent.GetPosition(); ok && fromOk {
					log.Printf("rlenv: dispatched %s (target=%s) from (%.2f,%.2f,%.2f) did not resolve within StepTimeout at (%.2f,%.2f,%.2f)%s - consecutiveStepTimeouts now %d agent=%s", dispatch.name, dispatch.targetKind, fromPos.X, fromPos.Y, fromPos.Z, pos.X, pos.Y, pos.Z, e.navigationSummary(dispatch.name), e.consecutiveStepTimeouts, e.agent.Name())
				}
			}
		}
	}
	if shouldDispatch && dispatch.name == placeActionName {
		e.placeAttempted = true
	}
	pos, yaw, pitch, ok := e.agent.GetPosition()
	if !ok {
		return rl.StepResult{}, errPositionUnknown
	}
	x, y, z := pos.X, pos.Y, pos.Z
	newHealth, food, saturation, newHealthKnown := e.agent.Health()

	// mined is true if the pre-dispatch target position's block changed at
	// all this step — not narrowly "became air," since a block could also
	// be replaced by something else (e.g. a falling block landing there).
	// Judged from actual world state, not from whether ActionMine was the
	// dispatched action (see reward.go's mineRewardBonus doc comment).
	mined := false
	// minedBreakX/Y/Z, when minedBreakKnown, is the exact coordinate of
	// whichever break set mined true below — used only by the diagnostic
	// log in the collectDrops call site further down, to tell "collectDrops
	// searched from right where the block broke" apart from "the bot had
	// already moved on by the time it searched" (not known for the
	// existence-radius blind-destruction fallback, which has no single
	// coordinate to report).
	var minedBreakX, minedBreakY, minedBreakZ float64
	minedBreakKnown := false
	if prevMineVisible {
		newMineBlockName := e.agent.BlockNameAt(int(prevMineX), int(prevMineY), int(prevMineZ))
		mined = newMineBlockName != prevMineBlockName
		if mined {
			minedBreakX, minedBreakY, minedBreakZ, minedBreakKnown = prevMineX, prevMineY, prevMineZ, true
		}
	}
	// litThisStep mirrors mined's own "block name changed" shape exactly,
	// for the frame the step started with (prevFrame) - judged from
	// actual world state, not from whether ActionLightPortal was the
	// dispatched action (see reward.go's lightPortalRewardBonus doc
	// comment).
	litThisStep := false
	if prevFrameVisible {
		newFrameInteriorBlockName := e.agent.BlockNameAt(int(prevFrame.InteriorMin.X), int(prevFrame.InteriorMin.Y), int(prevFrame.InteriorMin.Z))
		litThisStep = newFrameInteriorBlockName != prevFrameInteriorBlockName
	}
	// Blind-destruction fallback (BuriedTargetAgent): refreshed
	// unconditionally, the same way refreshMineTarget itself always runs
	// regardless of what happened above — mineTargetBlockInUse() can
	// change mid-episode (a ChainMine-stage chain switching targets once
	// its goal item is crafted, mirroring mineKnownX/Y/Z's own
	// staleness-avoidance reasoning), so leaving this stale on any step
	// would risk comparing against the wrong target's last reading on a
	// later one. Only consulted for `mined` while the target has never
	// been resolved via FindVisibleBlock (!mineEverSeen) — once it has,
	// the exact-coordinate check above is the better signal and this
	// would be redundant (harmlessly so: a bool OR'd true twice is still
	// just true).
	if err := e.refreshMineBuriedExistence(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if !mined && !e.mineEverSeen && prevMineBuriedExists && !e.mineBuriedExists {
		mined = true
	}
	// Exact-coordinate fallback (BrokenBlocksReporter): the
	// existence-radius check immediately above answers "does *any*
	// instance of the target block still exist nearby," which silently
	// stops distinguishing "the target specifically got destroyed" once
	// more than one instance exists within radius (dense seeding - found
	// live, 2026-11-02, with 150 seeded instances) or once destroying one
	// exposes another behind it (a vein - existence stays true either
	// way). Comparing each confirmed break's own exact coordinate+name
	// against mineTargetBlockInUse() is immune to both: it doesn't matter
	// how many other instances exist or get exposed, only whether *this*
	// specific break matches. Drained unconditionally every Step, not
	// just while buriedTargetActive(), so an unrelated task's own
	// incidental breaks (e.g. chain_gather's tree) never pile up unread
	// in the agent's own buffer - only buriedTargetActive() gates whether
	// a match actually credits mined.
	if reporter, ok := e.agent.(BrokenBlocksReporter); ok {
		broken := reporter.DrainBrokenBlocks()
		if e.buriedTargetActive() {
			// Diagnostic only, 2026-11-07 (docs/plans/21-buried-mining-
			// success.md): investigating collector_truncation's smaller
			// remaining bucket (a drop that's genuinely still sitting
			// there, uncollected - see models.ItemVisibilityDiagnostic's
			// own doc comment). A plausible cause is a single step's own
			// clamped goto (dispatchGoToTarget's blindExploreStepDistance
			// hop) digging through *several* blocks on its way - not just
			// target ones; a filler block (stone, dirt) mined early in the
			// same hop is just as informative here as a second ore
			// instance would be, since either shows the bot moved on past
			// an earlier break before this step's own checks ran. Logging
			// every drained block, not only target matches, is what makes
			// that visible - filtering to matches alone (the loop below)
			// would hide exactly the filler-block case this is checking
			// for. This log exists to confirm or rule that out before
			// changing anything; it doesn't yet, and only the first target
			// match's position is tracked/restorable below either way.
			if len(broken) > 1 {
				parts := make([]string, len(broken))
				for i, b := range broken {
					parts[i] = fmt.Sprintf("%s@%d,%d,%d", b.BlockName, b.X, b.Y, b.Z)
				}
				log.Printf("rlenv: step's own BrokenBlocksReporter drain broke %d blocks in one step: %s", len(broken), strings.Join(parts, ", "))
			}
			target := e.mineTargetBlockInUse()
			for _, b := range broken {
				// Tracked for restoration regardless of whether b matches
				// target - a filler block (stone, dirt) broken incidentally
				// during a clamped goto hop leaves just as real a hole as
				// an ore block does, and restoreMinedBlocks is already a
				// generic "put back whatever's in this list" mechanism,
				// agnostic to why something's in it. Fixed 2026-11-07:
				// previously this only ran for the first target match (the
				// same mined-gated loop below), silently leaking
				// un-restored filler-block holes into the world across
				// episodes once a step broke more than one block.
				if restorableBlockName(b.BlockName) {
					e.minedBlocks = append(e.minedBlocks, minedBlock{b.X, b.Y, b.Z, b.BlockName})
				}
				if mined || target == "" || b.BlockName != target {
					continue
				}
				mined = true
				minedBreakX, minedBreakY, minedBreakZ, minedBreakKnown = float64(b.X), float64(b.Y), float64(b.Z), true
			}
		}
	}

	// collected is how many of this step's own drops collectDrops actually
	// picked up. Gated on mined, not on dispatch.name == mineActionName (the
	// bug this replaces): mined itself is judged from world state because a
	// goto step can mine through blocks along its path just as a dedicated
	// mine step can, and a drop from either must be collected just as
	// reliably — tying collection to the dispatched action type silently
	// skipped it whenever the break happened mid-goto (found live,
	// 2026-11-04: roughly half of mine_buried's agents never held the ore
	// they'd just "successfully" mined, see Config.CollectDrops's own doc
	// comment for how this now gates success).
	collected := 0
	if mined && e.cfg.CollectDrops {
		collected = e.collectDrops(ctx, minedBreakKnown, minedBreakX, minedBreakY, minedBreakZ)
		// newDropItemCount, when prevDropItemName != "", is read once here
		// (not once for the fallback below and again for the log) so both
		// agree on the exact same snapshot.
		newDropItemCount := prevDropItemCount
		if prevDropItemName != "" {
			newDropItemCount = e.agent.InventoryCount(prevDropItemName)
		}
		// Inventory-delta fallback, added 2026-11-06 once collectDrops' own
		// diagnostic log (below) showed why it was needed: collectDrops'
		// entity-chasing result only sees a drop it can still find and
		// reach, but vanilla's own passive pickup (automatic once the bot
		// stands within about a block of where an item lands) routinely
		// beats it there first - the bot is usually standing right next to
		// the block it just broke. Measured live: ~78% of "collectDrops
		// found nothing nearby" cases showed the bot's own held count of
		// the drop item increasing within this very step anyway -
		// CollectNearbyItems genuinely found nothing left to chase, not
		// because nothing was gathered. Checking the inventory delta
		// directly is immune to that: it doesn't care who picked the item
		// up. Mirrors craftedThisStep/pickedUpThisStep's own reasoning
		// below for judging an effect from a before/after count rather
		// than from which code path caused it.
		if collected == 0 && newDropItemCount > prevDropItemCount {
			collected = newDropItemCount - prevDropItemCount
		}
		if collected == 0 {
			// Diagnostic only, 2026-11-05 (docs/plans/21-buried-mining-
			// success.md): collectDrops' own internal log line only fires
			// when CollectNearbyItems found something and then failed to
			// actually collect it - "found nothing at all" is, by that
			// function's own doc comment, not an error, so it was
			// otherwise silent. Found live: of 821 collector_truncation
			// outcomes, only ~20 unique items ever logged that "found but
			// missed" error, meaning most of that truncation rate's cause
			// was invisible until now. This line exists to measure it -
			// now that the inventory-delta fallback above handles the
			// dominant case it measured, every remaining occurrence here
			// is expected to be the other case: a drop that's genuinely
			// still sitting there, unreached.
			//
			// Extended 2026-11-06 with two more diagnostic-only fields once
			// the above showed the invisible case dominating: the break's
			// own coordinate and distance from the bot right now (when
			// known - see minedBreakKnown's own doc comment), and, via
			// models.ItemVisibilityDiagnostic, every tracked item entity
			// within collectDropsRadius with its own distance and
			// HasLineOfSight result. That second part distinguishes two
			// different failures CollectNearbyItems itself cannot tell
			// apart: nothing tracked nearby at all, versus something
			// tracked nearby that agent.nearestVisibleItem's raycast
			// currently can't see through — plausible in a mining tunnel's
			// own walls, and previously impossible to measure from this log
			// alone.
			target := e.mineTargetBlockInUse()
			breakInfo := "break pos unknown (blind-destruction fallback)"
			if minedBreakKnown {
				dbx, dby, dbz := minedBreakX-x, minedBreakY-y, minedBreakZ-z
				breakDist := math.Sqrt(dbx*dbx + dby*dby + dbz*dbz)
				breakInfo = fmt.Sprintf("break at %.1f,%.1f,%.1f (%.2f from bot)", minedBreakX, minedBreakY, minedBreakZ, breakDist)
			}
			itemInfo := "item-visibility diagnostic unavailable"
			if diag, ok := e.agent.(models.ItemVisibilityDiagnostic); ok {
				sightings, err := diag.NearbyItemPositions(ctx, collectDropsRadius)
				if err != nil {
					itemInfo = fmt.Sprintf("item-visibility diagnostic error: %v", err)
				} else if len(sightings) == 0 {
					itemInfo = "no tracked item entities within radius at all"
				} else {
					parts := make([]string, len(sightings))
					for i, s := range sightings {
						itemDesc := "unknown item"
						if s.ItemName != "" {
							itemDesc = fmt.Sprintf("%s x%d", s.ItemName, s.ItemCount)
						}
						parts[i] = fmt.Sprintf("{%s at %.1f,%.1f,%.1f dist=%.2f visible=%t}", itemDesc, s.X, s.Y, s.Z, s.Distance, s.Visible)
					}
					itemInfo = fmt.Sprintf("%d tracked item(s) within radius: %s", len(sightings), strings.Join(parts, ", "))
				}
			}
			// invInfo answers "did the bot's inventory get this anyway" -
			// see the inventory-delta fallback above for why this is
			// checked independently of collectDrops' own entity-chasing
			// result. Reuses newDropItemCount rather than re-reading
			// InventoryCount: if that fallback had found an increase,
			// collected would already be nonzero and this branch wouldn't
			// run.
			invInfo := "inventory check unavailable (unrecognized ore block)"
			if prevDropItemName != "" {
				invInfo = fmt.Sprintf("inventory %s: %d->%d", prevDropItemName, prevDropItemCount, newDropItemCount)
			}
			log.Printf("rlenv: mined %s but collectDrops found nothing nearby (bot at %.1f,%.1f,%.1f) - %s - %s - %s", target, x, y, z, breakInfo, itemInfo, invInfo)
		}
	}

	// craftedThisStep is judged from an actual inventory-count increase,
	// not from whether ActionCraft was the dispatched action — mirrors
	// mined's own reasoning above (see reward.go's craftRewardBonus doc
	// comment). Guarded on CraftTargetItem being set so an unconfigured
	// instance's permanently-zero craftCount never spuriously reads as
	// "increased."
	newCraftCount := e.craftCountNow()
	craftedThisStep := e.cfg.CraftTargetItem != "" && newCraftCount > prevCraftCount

	// equippedThisStep is judged from an actual IsEquipped transition
	// (false -> true), not from whether ActionEquip was the dispatched
	// action — mirrors craftedThisStep's own reasoning above (see
	// reward.go's equipRewardBonus doc comment).
	newEquipReady := e.equipReadyNow()
	equippedThisStep := e.cfg.EquipTargetItem != "" && newEquipReady && !prevEquipReady

	// pickedUpThisStep is judged from an actual world-state change, not
	// from whether ActionPickUpItem was the dispatched action — mirrors
	// craftedThisStep's own reasoning above (see reward.go's
	// pickupRewardBonus doc comment). Config.PickupTargetItem judges this
	// via an InventoryCount increase (there's one specific item name to
	// check); Config.PickupAnyItem has no such name, so it judges from the
	// resolved item entity no longer being tracked instead (reusing
	// GetEntityHealth purely for its "found" signal — see
	// docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 1).
	newPickupCount := e.pickupCountNow()
	pickedUpThisStep := e.cfg.PickupTargetItem != "" && newPickupCount > prevPickupCount
	if e.cfg.PickupAnyItem && prevPickupVisible {
		_, stillTracked := e.agent.GetEntityHealth(prevPickupEntityID)
		pickedUpThisStep = pickedUpThisStep || !stillTracked
	}

	// placedStandaloneThisStep is judged from an actual InventoryCount
	// decrease (placing consumes one unit), not from whether ActionPlace
	// was the dispatched action — mirrors pickedUpThisStep's own reasoning
	// above. Chain-episode placement (Config.ChainStage > 0) keeps its own
	// existing milestone-reward handling further down, unaffected by this
	// (placeCountNow returns 0 during a chain episode, so this is always
	// false then — docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 2).
	newPlaceCount := e.placeCountNow()
	placedStandaloneThisStep := e.cfg.ChainStage == 0 && e.cfg.PlaceTargetItem != "" && newPlaceCount < prevPlaceCount

	// fetchedRememberedThisStep reuses placedStandaloneThisStep's own
	// prevPlaceCount/newPlaceCount pair, checking the opposite direction
	// (an increase, not a decrease): ActionFetchRemembered's whole job is
	// taking Config.PlaceTargetItem out of a remembered container and
	// into inventory, which is exactly what that count already tracks —
	// see docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md and
	// IngredientMemoryAgent's own doc comment on why PlaceTargetItem
	// specifically (not CraftTargetItem's own sub-ingredient case, which
	// this doesn't cover for v1) has no ambiguity here: placeIngredientValid
	// (the observation gate this also uses) already means "PlaceTargetItem
	// itself, not some other item, is remembered in a container."
	fetchedRememberedThisStep := e.cfg.ChainStage == 0 && e.cfg.PlaceTargetItem != "" && newPlaceCount > prevPlaceCount

	// minedRememberedThisStep is judged the same inventory-count-delta way
	// as craftedThisStep/pickedUpThisStep, not from the position-based
	// "mined" signal above — see prevMineTargetItemCount's own doc comment
	// for why ActionMineRemembered needs its own independent check.
	// Excluded during a chain episode (ChainStage > 0), the same way the
	// position-based mined check above excludes chain episodes from its
	// own mineRewardBonus (!e.chainActive()): mineTargetBlockInUse() falls
	// back to Config.MineTargetBlock during a chain's early stages too
	// (see that function's own doc comment), so without this gate an
	// unrelated chain-gather inventory increase could spuriously look
	// like ActionMineRemembered's own outcome.
	var newMineTargetItemCount int
	if e.cfg.MineTargetBlock != "" {
		newMineTargetItemCount = e.agent.InventoryCount(e.cfg.MineTargetBlock)
	}
	minedRememberedThisStep := !e.chainActive() && e.cfg.MineTargetBlock != "" && newMineTargetItemCount > prevMineTargetItemCount

	// gunpowderCollectedThisStep is judged from an actual InventoryCount
	// increase, not from whether ActionKillCreeperForGunpowder was the
	// dispatched action — mirrors craftedThisStep's own reasoning above.
	// Faithful to the real encounter's uncertain drop rate: a kill with no
	// drop (a valid, documented outcome of agent.KillCreeperForGunpowder)
	// earns nothing here, matching how a real player farming creepers
	// experiences it (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 5).
	newGunpowderCount := e.gunpowderCountNow()
	gunpowderCollectedThisStep := e.cfg.CreeperGunpowderActive && newGunpowderCount > prevGunpowderCount

	// mountedThisStep is judged from an actual IsMounted transition
	// (false -> true), not from whether ActionMount was the dispatched
	// action — mirrors equippedThisStep's own reasoning above (see
	// reward.go's rideRewardBonus doc comment). Not narrowed to "mounted
	// specifically e.rideEntityID": a first pass has nothing else to
	// mount in a normal single-vehicle-seeded episode, so this is judged
	// sufficient without tracking which entity was actually boarded — see
	// docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 4's own note.
	newMounted := e.agent.IsMounted()
	mountedThisStep := e.cfg.RideVehicleType != "" && newMounted && !prevMounted

	// followedThisStep mirrors mountedThisStep's own reasoning above, for
	// the follow task — a one-shot IsFollowing() transition, not
	// continuous proximity-shaping (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_III.md item 4's own note on why).
	newFollowed := e.agent.IsFollowing()
	followedThisStep := e.cfg.FollowTargetPlayerName != "" && newFollowed && !prevFollowed

	// combatKilledThisStep is judged from the specific entity resolved
	// before this step dying — not visible/tracked at all, or tracked
	// with health <= 0 (see reward.go's combatRewardBonus doc comment for
	// why either counts) — not from whether ActionCombat was the
	// dispatched action, mirroring every other task bonus's philosophy.
	combatKilledThisStep := false
	if e.cfg.CombatTargetMobType != "" && prevCombatVisible {
		health, found := e.agent.GetEntityHealth(prevCombatEntityID)
		combatKilledThisStep = !found || health <= 0
	}

	// spearKilledThisStep mirrors combatKilledThisStep's own reasoning
	// above, for the spear-charge task (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_III.md item 6).
	spearKilledThisStep := false
	if e.cfg.SpearChargeTargetMobType != "" && prevSpearVisible {
		health, found := e.agent.GetEntityHealth(prevSpearEntityID)
		spearKilledThisStep = !found || health <= 0
	}

	// maceKilledThisStep mirrors spearKilledThisStep's own reasoning
	// above, for the mace-smash task (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_III.md item 7).
	maceKilledThisStep := false
	if e.cfg.MaceSmashTargetMobType != "" && prevMaceVisible {
		health, found := e.agent.GetEntityHealth(prevMaceEntityID)
		maceKilledThisStep = !found || health <= 0
	}

	// A chain episode replaces the mine and craft bonuses (which end the
	// episode on the first mined block or crafted item) with milestone
	// rewards for the whole chain; see chain.go. goalCrafted feeds the
	// craftedGoal milestone at both ChainUse (terminal there) and ChainMine
	// (intermediate there — the chain continues on to mining); minedBuried
	// feeds the new terminal milestone at ChainMine only. mined itself is
	// generic — true whenever *whatever* mineTargetBlockInUse() currently
	// resolves to just changed, the gathered log during the gather phase
	// included — so minedBuried additionally requires e.chainState.
	// craftedGoal (as of the end of the *previous* step, since this runs
	// before chainState.advance below updates it): only once that's true
	// has refreshMineTarget actually switched tracking to the buried
	// block, so only then does a generic mined event mean *that* was
	// mined, not a gathered log.
	var chainReward float32
	chainDone := false
	if e.chainActive() {
		e.refreshChain()
		// With Config.CraftGoalCount > 1 the goal-crafted milestone waits
		// for the last of them; each earlier one pays a progress bonus.
		goalStage := e.cfg.ChainStage == ChainUse || e.cfg.ChainStage == ChainMine
		goalCount := chainGoalCount(e.cfg.CraftGoalCount)
		goalCrafted := goalStage && craftedThisStep && e.chainInv.goals >= goalCount
		if goalStage && craftedThisStep && !e.chainState.craftedGoal {
			chainReward += e.chainState.payGoalProgress(e.chainInv.goals, goalCount)
		}
		minedBuried := e.cfg.ChainStage == ChainMine && e.chainState.craftedGoal && mined && (!e.cfg.CollectDrops || collected > 0)
		var milestoneReward float32
		milestoneReward, chainDone = e.chainState.advance(e.cfg.ChainStage, e.chainInv, e.chainTablePlaced, goalCrafted, minedBuried)
		chainReward += milestoneReward
		craftedThisStep = false
	}

	// Distance shaping and the arrival bonus belong to the goto task only.
	// Applied unconditionally they scored mine and craft episodes against a
	// phantom "target" (the jittered reset position, 1.5-2.8 blocks away):
	// moving toward it paid +1 per block, and reaching it paid +10 and ended
	// the episode without the block ever being mined or the item crafted.
	gotoActive := e.goToTargetActive()
	goalX, goalY, goalZ := e.currentGoToTarget()
	// currentGoToTarget can change out from under this diff in a way
	// targetX/Y/Z itself never used to (a different unexplored quadrant
	// becoming nearest, or the buried target finally resolving) - see its
	// own doc comment. Diffing prevDistance against a point it wasn't
	// computed against would score that change itself as fabricated
	// progress or penalty, not anything the bot actually did, so a moved
	// target re-baselines instead: this step scores zero shaping, and the
	// next one tracks real progress toward the (now stable, until it
	// moves again) new point.
	targetMoved := goalX != e.prevGoToTargetX || goalY != e.prevGoToTargetY || goalZ != e.prevGoToTargetZ
	newDistance := distance3(x, y, z, goalX, goalY, goalZ)
	if !gotoActive || targetMoved {
		newDistance = e.prevDistance
	}
	// Captured before refreshSleepTarget's own second call below
	// (end of this Step) overwrites e.timeOfDayTicks/Known - e.timeOfDayTicks
	// at this point still holds whatever Reset/the previous Step last
	// refreshed it to, i.e. genuinely the value from before this step's
	// own dispatched action ran.
	prevTimeOfDayTicks, prevTimeOfDayKnown, prevSleepWindowActive := e.timeOfDayTicks, e.timeOfDayKnown, e.sleepWindowActive
	reward, done := computeReward(stepOutcome{
		timePenalty:       e.cfg.TimePenalty,
		prevDistance:      e.prevDistance,
		newDistance:       newDistance,
		prevHealth:        e.prevHealth,
		newHealth:         newHealth,
		healthKnownBefore: e.prevHealthKnown,
		healthKnownAfter:  newHealthKnown,
	})
	doneReason := ""
	if done {
		doneReason = "reward"
	}
	// helperTaskReward is this step's TaskReward while a helper subgoal is
	// active (episode_goal.go): the time, damage and death terms only -
	// computeReward without distance shaping, and none of the bonuses
	// added below.
	helperTaskReward, _ := computeReward(stepOutcome{
		timePenalty:       e.cfg.TimePenalty,
		prevHealth:        e.prevHealth,
		newHealth:         newHealth,
		healthKnownBefore: e.prevHealthKnown,
		healthKnownAfter:  newHealthKnown,
	})
	// subgoalTermination is set by the SubgoalControlled branches below
	// when the active subgoal's task succeeds this step - see
	// SubgoalTermination.
	subgoalTermination := ""
	// minedCredited is set when the position-based mine check below pays
	// its success bonus, so minedRememberedThisStep doesn't pay a second
	// one for the same block: a block that drops itself (sand, gravel,
	// dirt) raises InventoryCount(MineTargetBlock) the step it's collected.
	minedCredited := false
	if gotoActive && newDistance <= e.cfg.ArrivalThreshold {
		if e.compositeGotoTask() {
			// "Go there, then mine/craft/use-vault/clear-spawner":
			// reaching the target pays once but doesn't end the episode -
			// the real task still has to happen. During a buried-target or
			// non-mine blind search specifically (buriedTargetActive(),
			// or its generalized unlock_vault/trial_spawner_clear[_ominous]
			// counterpart nonMineBlindSearchActive() - docs/plans/
			// 32-cross-task-exploration-and-search.md, mc-rsi-trainer,
			// local/untracked - since markExploredQuadrant's own
			// unconditional call below already pays this same bonus
			// per-quadrant for those too, not just mine_buried/chain_mine),
			// this bonus is paid per-quadrant instead (see
			// markExploredQuadrant's call below and arrivalBonus's own doc
			// comment) - e.arrived is still set so actionLegal's
			// mask-gating keeps working, but nothing is paid through this
			// branch for that case (double-paying both here and through
			// markExploredQuadrant was found live writing this
			// generalization's own test). nonMineBlindSearchActive(), not
			// the broader blindSearchActive() - chain_mine's gather/table/
			// place/use phases need to keep paying normally here exactly
			// as before (same root cause as blindSearchActive()'s own doc
			// comment describes for currentGoToTarget()/dispatchGoToTarget()).
			if e.buriedTargetActive() || e.nonMineBlindSearchActive() {
				e.arrived = true
			} else if !e.arrived {
				reward += arrivalBonus
				e.arrived = true
			}
		} else if !e.cfg.SubgoalControlled {
			reward += arrivalBonus
			done = true
			doneReason = "goto"
		} else if !e.arrived {
			// Under subgoal control the episode keeps going after arrival,
			// so latch it the way the composite branch above does: pay and
			// signal once per activation, not on every step the bot stays
			// within ArrivalThreshold (docs/plans/37 addendum, M2).
			reward += arrivalBonus
			e.arrived = true
			subgoalTermination = "goto"
		}
	}
	if mined {
		// A mining task that broke its target but never kept the drop
		// hasn't actually gathered anything - Config.CollectDrops's own doc
		// comment is the single source of truth callers opt into; this just
		// withholds the reward/termination until collected confirms it,
		// rather than crediting the break alone. Nothing else about this
		// step changes: no done, no reward, episode just keeps running (the
		// target block is already gone, so a later step can't double-credit
		// it, but also can't retry collecting it here - see that doc
		// comment's own note on this).
		if !e.chainActive() && (!e.cfg.CollectDrops || collected > 0) {
			reward += e.mineSuccessBonus(mineRewardBonus)
			minedCredited = true
			if !e.cfg.SubgoalControlled {
				done = true
				doneReason = "mine"
			} else {
				subgoalTermination = "mine"
			}
		}
		if restorableBlockName(prevMineBlockName) {
			e.minedBlocks = append(e.minedBlocks, minedBlock{int(prevMineX), int(prevMineY), int(prevMineZ), prevMineBlockName})
		}
	}
	if craftedThisStep && e.cfg.CraftGoalCount > 1 {
		// Several asked for (Config.CraftGoalCount): an earlier one pays a
		// progress bonus once per newly reached count, and only the last
		// one counts as the task's success.
		gained := newCraftCount - e.craftGoalBaseline
		if gained < e.cfg.CraftGoalCount {
			if gained > e.craftGoalPaid {
				reward += craftGoalProgressBonus * float32(gained-e.craftGoalPaid)
				e.craftGoalPaid = gained
			}
			craftedThisStep = false
		}
	}
	if craftedThisStep {
		reward += craftRewardBonus
		if !e.cfg.SubgoalControlled {
			done = true
			doneReason = "craft"
		} else {
			subgoalTermination = "craft"
		}
	}
	if equippedThisStep {
		reward += equipRewardBonus
		done = true
		doneReason = "equip"
	}
	if pickedUpThisStep {
		reward += pickupRewardBonus
		done = true
		doneReason = "pickup"
	}
	if placedStandaloneThisStep {
		reward += placeRewardBonus
		done = true
		doneReason = "place"
	}
	if fetchedRememberedThisStep {
		reward += fetchRememberedRewardBonus
		done = true
		doneReason = "fetchremembered"
	}
	// Under subgoal control this is the mine subgoal's own outcome, like
	// the position-based check: it ends the subgoal, and ends the episode
	// as "mine" only when the episode goal is the one being pursued (see
	// goalPursued below). Until 2026-12-31 it always ended the episode as
	// "mineremembered", which the trainer counts as a failure: a goal
	// mine that kept its drop the same step was scored as failing, and a
	// helper mine ended its goto or craft episode early.
	if minedRememberedThisStep && !minedCredited {
		reward += e.mineSuccessBonus(mineRememberedRewardBonus)
		if !e.cfg.SubgoalControlled {
			done = true
			doneReason = "mineremembered"
			if mined {
				// The target block itself broke this step; only the
				// drop chase missed the pickup.
				doneReason = "mine"
			}
		} else {
			subgoalTermination = "mine"
		}
	}
	if gunpowderCollectedThisStep {
		reward += creeperGunpowderRewardBonus
		done = true
		doneReason = "creepergunpowder"
	}
	if e.cfg.FlyTargetActive {
		arrivalRadius := e.cfg.FlyArrivalRadius
		if arrivalRadius <= 0 {
			arrivalRadius = DefaultConfig().FlyArrivalRadius
		}
		if distanceXZ(x, z, e.flyTargetX, e.flyTargetZ) <= arrivalRadius {
			reward += flyRewardBonus
			done = true
			doneReason = "fly"
		}
	}
	if mountedThisStep {
		reward += rideRewardBonus
		done = true
		doneReason = "ride"
	}
	if followedThisStep {
		reward += followRewardBonus
		done = true
		doneReason = "follow"
	}
	if combatKilledThisStep {
		reward += combatRewardBonus
		// A trial_spawner_clear[_ominous] episode (Config.
		// TrialSpawnerSearchRadius > 0) sets CombatTargetMobType too, so
		// every kill - not just the episode's one and only kill a plain
		// combat task expects - reaches here. Ending the episode on the
		// FIRST kill, as a plain combat task correctly does, would
		// terminate a trial spawner's multi-wave encounter before most
		// waves ever spawn, let alone clear - trial_spawner_state could
		// never reach "cooldown" (trialSpawnerClearedThisStep below) if
		// the episode is already over. The per-kill bonus above still
		// pays every kill, same as a plain combat task; only the
		// episode-ending side effect is skipped here, deferring "done"
		// to the trial spawner's own cooldown signal instead - found
		// live, confirmed by a test reproducing Done=true with
		// trial_spawner_state still "active", not "cooldown"
		// (docs/plans/28-trial-chamber-readiness.md's own "Open
		// questions" section, local to mc-rsi-trainer).
		//
		// Config.CombatSecondary generalizes this exact suppression for
		// any future Kind pairing that layers combat as a secondary
		// capability over some other primary task (docs/plans/
		// 31-cross-task-mob-reactivity.md Part 2, local to mc-rsi-trainer)
		// - ORed with the original TrialSpawnerSearchRadius check rather
		// than replacing it, so trial_spawner_clear keeps working exactly
		// as it does today without also having to start setting the new
		// field.
		if e.cfg.TrialSpawnerSearchRadius <= 0 && !e.cfg.CombatSecondary {
			done = true
			doneReason = "combat"
		}
	}
	if spearKilledThisStep {
		reward += spearChargeRewardBonus
		done = true
		doneReason = "spearcharge"
	}
	if maceKilledThisStep {
		reward += maceSmashRewardBonus
		done = true
		doneReason = "macesmash"
	}
	reward += chainReward
	if chainDone {
		if !e.cfg.SubgoalControlled {
			done = true
			doneReason = "chain"
		} else {
			subgoalTermination = "chain"
		}
	}
	e.prevDistance = newDistance
	e.prevGoToTargetX, e.prevGoToTargetY, e.prevGoToTargetZ = goalX, goalY, goalZ
	// avoidPrevHealth/avoidPrevHealthKnown capture this step's "before"
	// health values for the avoid task's own failure check (below, after
	// the refresh-target block, since that check also needs this tick's
	// freshly-refreshed avoidX/Y/Z/avoidVisible) - e.prevHealth/
	// e.prevHealthKnown themselves get overwritten to this step's "after"
	// values on the very next line, so they're no longer usable there.
	avoidPrevHealth, avoidPrevHealthKnown := e.prevHealth, e.prevHealthKnown
	e.prevHealth, e.prevHealthKnown = newHealth, newHealthKnown

	// Refresh the cached mine target for the observation returned to the
	// caller (and for the next Step's "before" read): mining (or anything
	// else) this step may have changed what's nearest/visible, and the
	// observation should reflect post-step state the same way
	// position/health already do.
	if err := e.refreshMineTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshSleepTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshPortalTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshPortalFrameTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshVaultTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshTrialSpawnerTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	// sleptThroughNight: the time of day jumped backward from within the
	// vanilla sleep-allowed window - see sleptThroughNightBonus's own doc
	// comment (reward.go) for why a backward jump specifically, not just
	// "it's a new day," is the unambiguous signal. prevSleepWindowActive
	// (not a fresh range check against prevTimeOfDayTicks) gates this so
	// it agrees exactly with whatever ActionSleep's own legality gate
	// would have said about the step that just ran.
	//
	// Config.SleepSearchRadius > 0: this episode must actually have the
	// capability turned on - mirrors actionLegal's own gate on
	// ActionSleep. Without it, a shared-server clock wraparound (see
	// sleptThroughNightMorningTolerance's own doc comment) could end and
	// reward *any* episode, Sleep-enabled or not, the instant the world
	// clock happened to lap - found live, 2026-11-01, on a run with Sleep
	// disabled everywhere.
	//
	// e.timeOfDayTicks <= sleptThroughNightMorningTolerance: vanilla's own
	// sleep mechanic sets time to the exact next day boundary (tick 0),
	// not merely "earlier than it was" - requiring the post-jump sample to
	// actually be near that boundary (rather than anywhere in the ~45%-
	// of-the-day-wide sleep window) rejects most ordinary clock-wraparound
	// false positives too, see that constant's own doc comment for the
	// residual risk this does not eliminate.
	sleptThroughNight := prevTimeOfDayKnown && e.timeOfDayKnown && prevSleepWindowActive &&
		e.cfg.SleepSearchRadius > 0 &&
		e.timeOfDayTicks < prevTimeOfDayTicks &&
		e.timeOfDayTicks <= sleptThroughNightMorningTolerance
	if sleptThroughNight {
		reward += sleptThroughNightBonus
		done = true
		doneReason = "slept"
	}
	// dimensionChangedThisStep mirrors sleptThroughNight's own "world-state
	// delta, not which action ran" shape — see portalRewardBonus's own doc
	// comment (reward.go) for why this is deliberately not gated on
	// Config.PortalSearchRadius. e.refreshDimension() updates the cache
	// prevDimensionTypeID/Name was captured from at the top of Step to the
	// current live value, so this comparison is "before this step" vs
	// "after."
	e.refreshDimension()
	dimensionChangedThisStep := prevDimensionInitialized && e.dimensionInitialized &&
		(e.dimensionTypeID != prevDimensionTypeID || e.dimensionName != prevDimensionName)
	if dimensionChangedThisStep {
		reward += portalRewardBonus
		done = true
		doneReason = "portal"
	}
	if litThisStep {
		reward += lightPortalRewardBonus
		done = true
		doneReason = "lightportal"
	}
	// vaultUnlockedThisStep mirrors dimensionChangedThisStep's own
	// "world-state delta, not which action ran" shape - see
	// vaultRewardBonus's own doc comment (reward.go) for why this is
	// deliberately not gated on Config.UnlockVaultSearchRadius (that
	// field only gates whether e.vaultState is ever tracked at all - see
	// refreshVaultTarget). e.refreshVaultTarget was already called above
	// this step's own dispatch resolution, updating e.vaultState to its
	// current live value, so this comparison is "before this step" vs
	// "after." A vault that was never seen before (prevVaultVisible
	// false) and is seen mid-unlock on first sighting still counts - the
	// same "judge from world-state deltas" reasoning sleptThroughNight
	// and portalRewardBonus already use, not "did this episode's own
	// actions cause it."
	vaultUnlockedThisStep := e.vaultVisible &&
		(prevVaultState == "" || prevVaultState == "inactive" || prevVaultState == "active") &&
		(e.vaultState == "unlocking" || e.vaultState == "ejecting")
	if vaultUnlockedThisStep {
		reward += vaultRewardBonus
		done = true
		doneReason = "vault_unlocked"
	}
	// trialSpawnerClearedThisStep mirrors vaultUnlockedThisStep's own
	// shape exactly, judging the trial spawner's own trial_spawner_state
	// reaching "cooldown" - the plan's own chosen success signal (every
	// wave spawned, every spawned mob dead, and the reward-ejection
	// ritual fully played out - see TrialSpawnerState.java's own state
	// machine, traced in docs/plans/28-trial-chamber-readiness.md),
	// deliberately NOT "this entity died" (combatRewardBonus already
	// pays that, independently, per kill).
	trialSpawnerClearedThisStep := e.trialSpawnerVisible &&
		prevTrialSpawnerState != "cooldown" && e.trialSpawnerState == "cooldown"
	if trialSpawnerClearedThisStep {
		reward += trialSpawnerClearRewardBonus
		done = true
		doneReason = "trial_spawner_cleared"
	}
	if err := e.refreshPickupTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshRideTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshCombatTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshAvoidTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	// Avoid task Φ-shaping + failure check (docs/plans/
	// 27-stealth-avoidance-task-kind.md gap 1) - deliberately placed here,
	// after refreshAvoidTarget just ran for this tick, not up in the
	// combatKilledThisStep-style sequence above: that sequence runs before
	// this refresh, so avoidDangerDistanceNow would still read last tick's
	// cached avoidX/Y/Z/avoidVisible there. reward/done/doneReason are
	// still plain mutable locals at this point, same as up there. Running
	// after the "goto" doneReason check above means a same-tick race (bot
	// arrives at the goal exactly when also taking the disqualifying hit)
	// resolves as avoid_failure, not goto - this block's unconditional
	// overwrite runs last, so it wins without needing extra ordering logic.
	if e.cfg.AvoidTargetMobType != "" {
		avoidDistance := e.avoidDangerDistanceNow(x, y, z)
		avoidProfile := avoidProfileFor(e.cfg.AvoidTargetMobType)
		avoidPhiNow := avoidPhi(avoidDistance, avoidProfile.SafeRadius)
		reward += avoidPhiNow - e.prevAvoidPhi
		e.prevAvoidPhi = avoidPhiNow
		// sneakWhileThreatenedBonus: real Minecraft hostile mobs get a
		// reduced detection range against a sneaking, non-sprinting
		// player (the same mechanic avoidProfiles' own VisibilityGated/
		// SafeRadius tuning is already grounded in) - reward actually
		// using it while still inside this episode's own danger zone
		// (avoidPhiNow < 1, the same "not yet safe" condition the Φ
		// shaping term above already uses), so sneaking has a real,
		// grounded reason to be chosen here instead of being reward-
		// inconsequential everywhere the way it was before this and
		// sneakThrashPenalty (below) existed. Gated to the avoid task
		// specifically, not every task generally - sneaking has no
		// equivalent real benefit to reward anywhere else, and rewarding
		// it unconditionally would just recreate the original "free
		// action" problem with the opposite sign.
		if avoidPhiNow < 1 && e.agent.IsSneaking() {
			reward += sneakWhileThreatenedBonus
		}
		// avoidFailureThisStep is approximated via health-delta cross-
		// referenced with proximity, not literal attacker-ID attribution -
		// rlenv has no damage-source plumbing at all today (combat's own
		// kill check only reads the target's health, never who damaged
		// the bot). avoidPrevHealth/avoidPrevHealthKnown were captured
		// just above, before e.prevHealth itself got overwritten to this
		// step's "after" value.
		//
		// threatStateFailure is docs/plans/29-ancient-city-readiness.md
		// gap 3's resolved design, layered on top of the on-hit rule
		// above rather than replacing it: avoidProfile.FailureOnThreatState
		// is AngrinessCalm (no override) for every mob type except the
		// Warden, so this only ever does real work for that one entry.
		// wardenAngerAndPose is called again at this Step's own
		// buildObservation call below - a second, equally cheap local
		// metadata read (no RCON either time), not worth threading a
		// shared local through the code between them for.
		threatStateFailure := false
		if avoidProfile.FailureOnThreatState != AngrinessCalm {
			anger, _, applicable := e.wardenAngerAndPose()
			threatStateFailure = applicable && hasReachedAngriness(anger, avoidProfile.FailureOnThreatState)
		}
		if (avoidPrevHealthKnown && newHealthKnown && newHealth < avoidPrevHealth && !math.IsInf(avoidDistance, 1)) || threatStateFailure {
			reward += avoidFailurePenalty
			done = true
			doneReason = "avoid_failure"
		} else if e.cfg.GoToTargetDisabled && e.cfg.AvoidSurviveSteps > 0 {
			// Pure-survival mode's own success condition (docs/plans/
			// 27-stealth-avoidance-task-kind.md's "Resolved design"): this
			// else arm never runs the same step avoid_failure just fired
			// above, so a step that both survives to the budget AND takes
			// the disqualifying hit (same race the comment above this
			// block already calls out) resolves as a failure, not a
			// last-second success. The arrival-gated composed mode
			// (GoToTargetDisabled false) never reaches here regardless of
			// AvoidSurviveSteps - its own success is the goto arrival
			// check elsewhere in this Step.
			e.avoidStepsSurvived++
			if e.avoidStepsSurvived >= e.cfg.AvoidSurviveSteps {
				reward += avoidSurvivalBonus
				done = true
				doneReason = "avoid_success"
			}
		}
	}
	// sneakThrashPenalty: see stepsSinceSneakToggle's own doc comment for
	// why this counts Steps, not wall-clock time, and
	// sneakToggleCooldownSteps for the threshold it's compared against.
	// Deliberately ungated by task, unlike sneakWhileThreatenedBonus
	// above - found live, mc-rsi-trainer, 2026-12-23, the rapid
	// ActionStartSneak/ActionStopSneak oscillation this exists to
	// discourage was roughly uniform across every curriculum task (within
	// ~1.5-1.7x), not concentrated in any one of them, so the penalty
	// needs to reach the policy regardless of which task is active.
	if sneakingNow := e.agent.IsSneaking(); sneakingNow != prevSneaking {
		if e.stepsSinceSneakToggle < sneakToggleCooldownSteps {
			reward += sneakThrashPenalty
		}
		e.stepsSinceSneakToggle = 0
	} else {
		e.stepsSinceSneakToggle++
	}
	if err := e.refreshCreeperTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshSpearTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshMaceTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	if err := e.refreshFollowTarget(ctx); err != nil {
		return rl.StepResult{}, err
	}
	// Same refresh for craft state: newCraftCount is already this step's
	// post-dispatch value, so it becomes the next Step's "before" read
	// directly; craftReady is recomputed since inventory contents may have
	// changed even when craftedThisStep is false (e.g. an ingredient was
	// picked up, not the target item itself).
	e.craftCount = newCraftCount
	e.craftReady = e.craftReadyNow(ctx)
	e.refreshCraftIngredientMemory(ctx)
	e.refreshPlaceIngredientMemory(ctx)
	if newlyExplored := e.markExploredQuadrant(x, y, z); newlyExplored > 0 {
		reward += arrivalBonus * float32(newlyExplored)
	}
	// digProgressBonus: reward actual digging during a buried-target
	// search, not just movement toward it - see that constant's own doc
	// comment. The baseline still advances every Step regardless of
	// buriedTargetActive() (see prevBlocksMinedCount's own doc comment),
	// only the reward itself is gated.
	minedCountNow := e.currentBlocksMinedCount()
	if e.buriedTargetActive() {
		if delta := minedCountNow - e.prevBlocksMinedCount; delta > 0 {
			reward += e.payBuriedDig(delta)
		}
		// depthProgressBonus: once per whole block first reached below the
		// mine-search anchor while the buried target is still unresolved,
		// capped at buriedExploreDepth so diving past the configured ore
		// band is not free reward (docs/plans/21-buried-mining-success.md).
		if e.buriedTargetUnresolved() {
			depthBelow := e.mineSearchAnchorY - y
			if depthBelow > 0 {
				reached := int(depthBelow) // whole blocks below anchor
				cap := int(e.buriedExploreDepth())
				if cap > 0 && reached > cap {
					reached = cap
				}
				if newly := reached - e.buriedDepthBonusPaid; newly > 0 {
					reward += depthProgressBonus * float32(newly)
					e.buriedDepthBonusPaid = reached
				}
			}
		}
	}
	e.prevBlocksMinedCount = minedCountNow
	e.equipReady = newEquipReady
	e.pickupCount = newPickupCount
	e.placeCount = newPlaceCount
	e.gunpowderCount = newGunpowderCount
	e.mounted = newMounted
	e.followed = newFollowed
	obsMineX, obsMineY, obsMineZ, obsMineVisible := e.observationMineTarget()
	unknownDx, unknownDy, unknownDz, unknownValid := e.observationUnknownDirection(x, y, z)
	obsCombatHealth, _ := e.combatTargetHealthNow()
	stepWardenAnger, stepWardenRoaring, stepWardenApplicable := e.wardenAngerAndPose()
	stepHeardWardenX, stepHeardWardenY, stepHeardWardenZ, stepHeardWardenAge, stepHeardWardenKnown := e.heardWardenSoundNow()
	stepLodestoneX, stepLodestoneY, stepLodestoneZ, stepLodestoneSameDimension, stepLodestoneKnown := e.lodestoneTargetNow()
	stepCreeperIgnited, stepCreeperIgnitedKnown := e.creeperIgnitedNow(ctx)
	stepJustTookDamageX, stepJustTookDamageZ, stepJustTookDamageHasPosition, stepJustTookDamageHostile, stepJustTookDamageAge, stepJustTookDamageKnown := e.justTookDamageNow()
	e.updateSculkWarningLevel(x, y, z)
	obs := buildObservation(x, y, z, yaw, pitch, goalX, goalY, goalZ, newHealth, food, saturation, newHealthKnown, obsMineX, obsMineY, obsMineZ, obsMineVisible, unknownDx, unknownDy, unknownDz, unknownValid, e.craftReady, gotoActive, e.cfg.MineTargetBlock != "", e.cfg.CraftTargetItem != "", e.cfg.NormalizeObservation, e.chainObs(), e.sleepWindowActive, e.timeOfDayTicks, e.timeOfDayKnown, e.sleepX, e.sleepY, e.sleepZ, e.sleepVisible, e.equipReady, e.cfg.EquipTargetItem != "", e.pickupX, e.pickupY, e.pickupZ, e.pickupVisible, e.pickupTaskActive(), e.flyTargetX, e.flyTargetY, e.flyTargetZ, e.cfg.FlyTargetActive, e.agent.IsGliding(), e.agent.IsEquipped(elytraItemName), e.rideX, e.rideY, e.rideZ, e.rideVisible, e.mounted, e.cfg.RideVehicleType != "", e.combatX, e.combatY, e.combatZ, obsCombatHealth, e.combatVisible, e.cfg.CombatTargetMobType != "", e.placeStandaloneReady(), e.cfg.ChainStage == 0 && e.cfg.PlaceTargetItem != "", e.followTargetVisible, e.followed, e.cfg.FollowTargetPlayerName != "", e.creeperX, e.creeperY, e.creeperZ, e.creeperVisible, e.cfg.CreeperGunpowderActive, e.spearX, e.spearY, e.spearZ, e.spearVisible, e.cfg.SpearChargeTargetMobType != "", e.maceX, e.maceY, e.maceZ, e.maceVisible, e.cfg.MaceSmashTargetMobType != "", e.portalX, e.portalY, e.portalZ, e.portalVisible, e.cfg.PortalSearchRadius > 0, e.portalFrame.IgnitionBlock.X, e.portalFrame.IgnitionBlock.Y, e.portalFrame.IgnitionBlock.Z, e.portalFrameVisible, e.cfg.LightPortalSearchRadius > 0, e.craftIngredientX, e.craftIngredientY, e.craftIngredientZ, e.craftIngredientValid, e.placeIngredientX, e.placeIngredientY, e.placeIngredientZ, e.placeIngredientValid, e.pillarUpReadyNow(), e.cfg.PillarUpTargetItem != "", e.agent.IsSneaking(), e.avoidX, e.avoidY, e.avoidZ, e.avoidVisible, e.cfg.AvoidTargetMobType != "", stepWardenAnger, stepWardenRoaring, stepWardenApplicable, stepHeardWardenX, stepHeardWardenY, stepHeardWardenZ, stepHeardWardenAge, stepHeardWardenKnown, stepLodestoneX, stepLodestoneY, stepLodestoneZ, stepLodestoneSameDimension, stepLodestoneKnown, e.vaultX, e.vaultY, e.vaultZ, e.vaultVisible, e.agent.IsEquipped(vaultKeyItemName), e.cfg.UnlockVaultSearchRadius > 0, e.trialSpawnerX, e.trialSpawnerY, e.trialSpawnerZ, e.trialSpawnerVisible, e.cfg.TrialSpawnerSearchRadius > 0, e.avoidMuffledNow(x, y, z), e.sculkWarningLevelNormNow(), stepCreeperIgnited, stepCreeperIgnitedKnown, stepJustTookDamageX, stepJustTookDamageZ, stepJustTookDamageHasPosition, stepJustTookDamageHostile, stepJustTookDamageAge, stepJustTookDamageKnown)
	// The inventory block is part of the stuck comparison below: an
	// inventory change (an item picked up or used) is progress.
	obs = e.appendInventoryObservation(obs)

	// Config.StuckTimeout: force the episode done once too many consecutive
	// Steps have reproduced the exact same observation — see its doc
	// comment for why (traced to a REINFORCE gradient collapse, 2026-09-08).
	if same := observationsEqual(obs.Values, e.lastObsValues); same {
		e.stepsWithoutObservationChange++
	} else {
		e.stepsWithoutObservationChange = 0
	}
	e.lastObsValues = append(e.lastObsValues[:0], obs.Values...)
	if e.cfg.StuckTimeout > 0 && e.stepsWithoutObservationChange >= e.cfg.StuckTimeout {
		done = true
		doneReason = "stuck_timeout"
	}
	if e.cfg.MaxConsecutiveStepTimeouts > 0 && e.consecutiveStepTimeouts >= e.cfg.MaxConsecutiveStepTimeouts {
		done = true
		doneReason = "step_timeout"
	}
	// Reaching a goto episode goal ends the episode whichever subgoal is
	// active, at whatever point in the step it happened, and counts
	// toward TaskReward (goal_approach.go). It also outranks this step's
	// timeout give-ups: the goal was reached.
	e.noteGoalApproach(x, y, z)
	goalAlreadyDone := (done && doneReason == "goto") || (subgoalTermination == "goto" && e.goalPursued())
	if e.goalApproachTracking() && e.goalApproached.Load() && !goalAlreadyDone &&
		(!done || doneReason == "step_timeout" || doneReason == "stuck_timeout") {
		reward += arrivalBonus
		helperTaskReward += arrivalBonus
		e.arrived = true
		done = true
		doneReason = "goto"
		subgoalTermination = ""
	}
	// The goal's own task succeeding ends the episode, as it would a flat
	// one; a helper subgoal's success only re-decides (episode_goal.go).
	if !done && subgoalTermination != "" && e.goalPursued() {
		done = true
		doneReason = subgoalTermination
		subgoalTermination = ""
	}
	if done {
		e.lastDoneReason = doneReason
	} else {
		e.lastSubgoalTermination = subgoalTermination
	}
	e.goal.lastTaskReward = reward
	if e.helperActive() {
		e.goal.lastTaskReward = helperTaskReward
	}

	return rl.StepResult{Observation: obs, Reward: reward, Done: done}, nil
}

// DoneReason reports why the most recent Step returned Done=true. It returns
// an empty string while the current episode is still active. This is a
// diagnostic extension; rl.Environment consumers do not need to know about
// it.
func (e *Environment) DoneReason() string {
	return e.lastDoneReason
}

// maxJitterRetries bounds Reset's already-arrived guard (see its call
// site): how many times to redraw a jittered target before giving up and
// returning an error, rather than retrying forever against a
// TargetOffset/Jitter/ArrivalThreshold combination that can never
// possibly produce a valid (non-arrived) target.
const maxJitterRetries = 20

// resetWalkabilityBudget bounds Reset's *entire* walkability retry loop
// (every jitter draw combined, each draw's own findWalkableTarget ring
// sweep, each ring candidate's own reachable() call) with one aggregate
// wall-clock deadline — see the retry loop's own comment for the
// unbounded-worst-case multiplication (maxJitterRetries * ring candidate
// count * reachabilityCheckTimeout) this closes. 45s is generous relative
// to how fast a genuinely reachable target resolves (single-digit
// milliseconds to low seconds, confirmed live) while still bounding a
// single Reset call to a small, predictable fraction of a training
// episode even in the pathological case.
const resetWalkabilityBudget = 45 * time.Second

// resetOuterRetryAttempts bounds Reset's own outer retry loop around
// resetAttempt (see Reset's doc comment): how many times to retry the
// whole attempt - fresh TeleportTo, fresh jitter draws, fresh
// walkability search - before giving up and returning an error. Worst
// case this multiplies resetWalkabilityBudget by this constant (up to
// 3*45s = 135s) before a genuinely broken Config/terrain combination
// fails loudly, still a small, bounded fraction of a training run, in
// exchange for tolerating a single unlucky attempt (a flaky TeleportTo,
// or a run of jitter draws that each needed the full ring search)
// without crashing potentially hours of otherwise-healthy training.
const resetOuterRetryAttempts = 3

// jitter adds a uniform-random offset in [-Config.Jitter[axis],
// +Config.Jitter[axis]] to base — see Config.Jitter's own doc comment. A
// zero magnitude (the default for any axis Jitter doesn't set) returns
// base unchanged without consuming from e.rng, so a Config with no jitter
// configured behaves identically, including exact RNG-call-count
// determinism for any other future rng use, to one built before Jitter
// existed.
func (e *Environment) jitter(base float64, axis int) float64 {
	magnitude := e.cfg.Jitter[axis]
	if magnitude == 0 {
		return base
	}
	return base + (e.rng.Float64()*2-1)*magnitude
}

// observationsEqual reports whether a and b are the same length and every
// element compares bit-for-bit equal — backs Config.StuckTimeout's
// "identical observation" signal (see Step).
func observationsEqual(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// awaitStep waits, bounded by Config.StepTimeout, for completion (the
// models.Completion the dispatched action returned) to resolve. Four
// outcomes:
//   - completion resolves within the timeout: actionErr is its own
//     outcome (nil on success) - Step's own final position/observation
//     already reflects it either way, so a non-nil actionErr (the
//     action's own effect failed, e.g. a pathfinding error) isn't itself
//     fatal to the step and the episode continues, reward computed from
//     wherever the bot actually ended up - but see
//     consecutiveStepTimeouts' own doc comment for why the caller still
//     counts it toward the same give-up budget as a timeout, not silently
//     discards it the way this used to.
//   - Config.StepTimeout elapses first: resolved=false, actionErr=nil,
//     interruptedByDamage=false - not an error (see Step's doc comment)
//     — the dispatched action may still be running in the background
//     past this call.
//   - the agent takes damage before either of the above: resolved=false,
//     interruptedByDamage=true - the wait is cut short deliberately (see
//     below), well before Config.StepTimeout, so Step's caller can react
//     (e.g. moveAwayFromDamage) while the situation is still unfolding,
//     per docs/plans/34-sudden-damage-interrupt.md (local to
//     mc-rsi-trainer and untracked) - a single dispatched action can run
//     for seconds, and waiting out whatever's left of it before reacting
//     risked the bot dying from a second or third hit first. The
//     dispatched action itself is NOT canceled by this - exactly like an
//     ordinary StepTimeout, it keeps running in the background and the
//     caller still tracks it via inflight; only this wait is shortened.
//     This is deliberately not a repeat of the SetMoveInterruptCheck/
//     withMoveInterrupt mechanism (tried and reverted twice, mc-agent
//     v0.0.64/v0.0.65, docs/plans/21-buried-mining-success.md) which
//     tried to cancel the action's own physical execution mid-path.
//   - ctx is canceled by the caller: propagated as a real error via err,
//     since that's a caller-initiated abort, distinguished from our own
//     StepTimeout/damage-interrupt by checking ctx's own error after the
//     wait.
//
// resolved reports whether the action finished within the timeout; false
// means it is still running and the caller must track it (see inflight).
//
// Mechanism: completion.Wait(stepCtx) (models.Completion's real
// implementation, chanCompletion.Wait, is a plain select on stepCtx.Done())
// already reacts instantly to stepCtx being canceled by any means, not
// only its own deadline firing - so a short-lived watcher goroutine races
// e.agent.DamageSignal() (agent.DamageSignal's own doc comment) against
// stepCtx and cancels stepCtx the instant damage lands, short-circuiting
// the wait below. The goroutine always exits on its own once either
// branch fires - no leak.
//
// Known, accepted edge case: a damage event landing in the narrow window
// between moveAwayFromDamage's own health-snapshot read at the top of a
// Step and this function's own DamageSignal() call moments later, within
// that same Step, could in principle be missed by both checks for that
// one Step. Narrow and low-probability, same character as several other
// timing edges already documented throughout this file - not fixed here.
func (e *Environment) awaitStep(ctx context.Context, completion models.Completion) (resolved bool, actionErr error, interruptedByDamage bool, err error) {
	stepCtx, cancel := context.WithTimeout(ctx, e.cfg.StepTimeout)
	defer cancel()
	stopSampling := e.startGoalApproachSampling()
	defer stopSampling()
	damageCh := e.agent.DamageSignal()
	damaged := make(chan struct{})
	go func() {
		select {
		case <-damageCh:
			close(damaged)
			cancel() // short-circuits completion.Wait below immediately
		case <-stepCtx.Done():
		}
	}()
	waitErr := completion.Wait(stepCtx)
	select {
	case <-damaged:
		interruptedByDamage = true
	default:
	}
	if waitErr != nil && ctx.Err() != nil {
		return false, nil, false, ctx.Err()
	}
	if stepCtx.Err() != nil {
		return false, nil, interruptedByDamage, nil
	}
	return true, waitErr, false, nil
}

// inflightAction is a dispatched action that outlived its step.
type inflightAction struct {
	cancel     context.CancelFunc
	completion models.Completion
	// name/targetKind mirror the actionDispatch that produced this -
	// carried along so Step's "dispatched nothing while an earlier action
	// is still inflight" log (the one case that logs with no fresh
	// actionDispatch of its own, since nothing new was dispatched that
	// Step) can still say what's actually stuck, not just that something
	// is.
	name       string
	targetKind string
	// fromX/Y/Z is where the bot stood right before this dispatch was
	// issued (Step's own fromPos, captured the same way) - carried along
	// for the same reason name/targetKind are: the "still inflight" log
	// has no fresh dispatch of its own to read a from-position off of.
	fromX, fromY, fromZ float64
}

// inflightCancelTimeout bounds how long cancelInflight waits for a canceled
// action to unwind before moving on.
const inflightCancelTimeout = 5 * time.Second

// cancelInflight cancels an action a timed-out step left running and waits
// (bounded) for it to unwind. Actions run in goroutines on the caller's
// context, so without this a craft started in one episode kept going across
// the next Reset and spent the new episode's freshly seeded ingredients
// (found live: a leftover bowl craft took 3 of a chest episode's 9 planks,
// leaving 6 of the 8 needed, and the unwinnable episode retried its craft
// for the whole step budget); two actions could also run at once within an
// episode, clicking the same inventory concurrently.
func (e *Environment) cancelInflight() {
	inflight := e.inflight
	e.inflight = nil
	if inflight == nil {
		return
	}
	inflight.cancel()
	waitCtx, cancel := context.WithTimeout(context.Background(), inflightCancelTimeout)
	defer cancel()
	_ = inflight.completion.Wait(waitCtx)
}

// minedBlock is a block a mine episode broke, and what it was.
type minedBlock struct {
	x, y, z int
	name    string
}

// restorableBlockName reports whether name is a real block worth putting
// back - not air and not one of BlockNameAt's "couldn't tell" placeholders.
func restorableBlockName(name string) bool {
	return name != "" && name != "minecraft:air" && name != "unknown" && !strings.HasPrefix(name, "<")
}

// OreDropItemResolver is the optional capability of looking up a block's
// own normal (non-Silk-Touch) drop item name straight from the connected
// version's own loot table data (see agent.OreDropItem's own doc comment).
// dropItemNameFor prefers this over oreDropItemGuess's short hand-checked
// table whenever the agent implements it - it generalizes to any block
// instead of only the handful oreDropItemGuess happens to list, and reads
// ground truth rather than an assumption. Callers type-assert for it.
type OreDropItemResolver interface {
	OreDropItem(blockName string) (string, bool)
}

// dropItemNameFor resolves blockName's normal drop item for collectDrops'
// own diagnostic log (see its call site): the connected agent's own loot
// table data when available (OreDropItemResolver), falling back to
// oreDropItemGuess's hand-checked short table otherwise (e.g. fakeAgent in
// tests, or an agent implementation that hasn't wired loot table loading).
func (e *Environment) dropItemNameFor(blockName string) string {
	if resolver, ok := e.agent.(OreDropItemResolver); ok {
		if name, ok := resolver.OreDropItem(blockName); ok {
			return name
		}
	}
	return oreDropItemGuess(blockName)
}

// oreDropItemGuess is a diagnostic-only fallback mapping from a common ore
// block name to the item name vanilla drops when it breaks without silk
// touch (that condition, and fortune's extra-roll count, aren't modeled -
// only the drop item's identity matters here; this only backs
// dropItemNameFor's own fallback, never a success/reward decision). Used
// only when OreDropItemResolver isn't available (see dropItemNameFor) -
// otherwise the live loot table data is the source of truth. Checked
// against each block's real loot table
// (data_generator/data/minecraft/loot_table/blocks/*.json, the
// minecraft:alternatives entry without a silk_touch condition) rather than
// assumed - nether_gold_ore drops minecraft:gold_nugget, not raw gold, and
// ancient_debris drops itself (netherite_scrap only comes from smelting it),
// both caught that way rather than by guessing. Returns "" for anything not
// in this short list, meaning the diagnostic that uses it simply skips the
// inventory check rather than guessing wrong.
func oreDropItemGuess(blockName string) string {
	switch blockName {
	case "minecraft:coal_ore", "minecraft:deepslate_coal_ore":
		return "minecraft:coal"
	case "minecraft:iron_ore", "minecraft:deepslate_iron_ore":
		return "minecraft:raw_iron"
	case "minecraft:copper_ore", "minecraft:deepslate_copper_ore":
		return "minecraft:raw_copper"
	case "minecraft:gold_ore", "minecraft:deepslate_gold_ore":
		return "minecraft:raw_gold"
	case "minecraft:nether_gold_ore":
		return "minecraft:gold_nugget"
	case "minecraft:diamond_ore", "minecraft:deepslate_diamond_ore":
		return "minecraft:diamond"
	case "minecraft:redstone_ore", "minecraft:deepslate_redstone_ore":
		return "minecraft:redstone"
	case "minecraft:lapis_ore", "minecraft:deepslate_lapis_ore":
		return "minecraft:lapis_lazuli"
	case "minecraft:emerald_ore", "minecraft:deepslate_emerald_ore":
		return "minecraft:emerald"
	case "minecraft:nether_quartz_ore":
		return "minecraft:quartz"
	case "minecraft:ancient_debris":
		return "minecraft:ancient_debris"
	default:
		return ""
	}
}

// pendingRestore is one block Reset puts back: name at (x, y, z).
type pendingRestore struct {
	x, y, z int
	name    string
}

// takeWorldEditRestores collects, and forgets, everything the previous
// episode changed that Reset puts back:
//
//  1. every block broken since the last Reset (see BlockRestorer), as it was;
//  2. every cell a seed overwrote (see SeedJournal), as it was before the
//     first seed there - this wins over 1, so a seeded ore the bot then
//     mined goes back to the floor it replaced, not to ore;
//  3. every block seeded or placed on top of the ground (seedFarTargets'
//     blocks and the chain episode's placed tables), as air - unless 2
//     already knows what was there.
//
// Restoring happens before the bot is moved, so nothing is restored under it
// after it has walked into the hole.
func (e *Environment) takeWorldEditRestores() []pendingRestore {
	mined, far := e.minedBlocks, e.farSeeded
	e.minedBlocks, e.farSeeded = nil, nil
	var journal []models.ReplacedBlock
	if j, ok := e.agent.(SeedJournal); ok {
		journal = j.TakeReplacedBlocks()
	}
	original := make(map[[3]int]string, len(journal))
	var journalOrder [][3]int
	for _, r := range journal {
		k := [3]int{r.X, r.Y, r.Z}
		if _, seen := original[k]; !seen { // the oldest entry is the real original
			original[k] = r.Previous
			journalOrder = append(journalOrder, k)
		}
	}
	var out []pendingRestore
	for _, b := range mined {
		if _, seeded := original[[3]int{b.x, b.y, b.z}]; !seeded {
			out = append(out, pendingRestore{b.x, b.y, b.z, b.name})
		}
	}
	for _, k := range journalOrder {
		out = append(out, pendingRestore{k[0], k[1], k[2], original[k]})
	}
	for _, b := range far {
		if _, seeded := original[[3]int{b.x, b.y, b.z}]; !seeded {
			out = append(out, pendingRestore{b.x, b.y, b.z, "minecraft:air"})
		}
	}
	return out
}

// applyRestores puts each block back through BlockRestorer. Best effort: a
// failed restore is logged and skipped, never fails the Reset.
func (e *Environment) applyRestores(ctx context.Context, restores []pendingRestore) {
	if len(restores) == 0 {
		return
	}
	restorer, ok := e.agent.(BlockRestorer)
	if !ok {
		return
	}
	for _, b := range restores {
		if err := restorer.RestoreBlock(ctx, b.x, b.y, b.z, b.name); err != nil {
			log.Printf("rlenv: restoring %s at (%d,%d,%d): %v", b.name, b.x, b.y, b.z, err)
		}
	}
}

// cloneDue reports whether this Reset re-clones the working area under
// Config.CloneAreaEvery.
func (e *Environment) cloneDue() bool {
	every := e.cfg.CloneAreaEvery
	switch {
	case !e.clonedOnce || every == 0 || every == 1:
		return true
	case every < 0:
		return false
	default:
		return e.resetsSinceClone >= every-1
	}
}

// cloneBox is the inclusive block box cloneArea pastes over.
type cloneBox struct{ x1, y1, z1, x2, y2, z2 int }

func (b cloneBox) contains(x, y, z int) bool {
	return x >= b.x1 && x <= b.x2 && y >= b.y1 && y <= b.y2 && z >= b.z1 && z <= b.z2
}

// split separates restores into those outside the box and those inside it.
func (b cloneBox) split(restores []pendingRestore) (outside, inside []pendingRestore) {
	for _, r := range restores {
		if b.contains(r.x, r.y, r.z) {
			inside = append(inside, r)
		} else {
			outside = append(outside, r)
		}
	}
	return outside, inside
}

// cloneVolume is the box cloneArea would paste over for resetOrigin, and
// whether it would paste at all.
func (e *Environment) cloneVolume(resetOrigin *[3]float64) (cloneBox, bool) {
	g, ok := e.cloneGeometry(resetOrigin)
	if !ok {
		return cloneBox{}, false
	}
	return cloneBox{g.dx - g.r, g.sy - g.depth, g.dz - g.r, g.dx + g.r, g.sy + g.height, g.dz + g.r}, true
}

// cloneGeom is cloneArea's resolved geometry: radius, height and depth
// (defaults applied), the template's ground Y, and the destination's X/Z.
type cloneGeom struct{ r, height, depth, sy, dx, dz, bandSize int }

// cloneDims is cloneArea's radius, height and depth with their defaults
// applied (radius 0 means no clone).
func (e *Environment) cloneDims() (r, height, depth int) {
	r, height, depth = e.cfg.CloneAreaRadius, e.cfg.CloneAreaHeight, e.cfg.CloneAreaDepth
	if height <= 0 {
		height = defaultClearAreaHeight
	}
	if depth <= 0 {
		depth = defaultCloneAreaDepth
	}
	if r <= 0 {
		r = e.cfg.ClearAreaRadius
	}
	return r, height, depth
}

// cloneGeometry resolves cloneArea's geometry, or false when cloneArea
// wouldn't clone (no template or origin, no cloner, no radius, or a box
// /clone can't take).
func (e *Environment) cloneGeometry(resetOrigin *[3]float64) (cloneGeom, bool) {
	if e.cfg.CloneAreaFrom == nil || resetOrigin == nil {
		return cloneGeom{}, false
	}
	if _, ok := e.agent.(AreaCloner); !ok {
		return cloneGeom{}, false
	}
	var g cloneGeom
	g.r, g.height, g.depth = e.cloneDims()
	if g.r <= 0 {
		return cloneGeom{}, false
	}
	bandSize, ok := cloneAreaZBandSize(2*g.r+1, g.height+g.depth+1)
	if !ok {
		return cloneGeom{}, false
	}
	g.bandSize = bandSize
	g.sy = int(math.Floor(e.cfg.CloneAreaFrom[1]))
	g.dx, g.dz = int(math.Floor(resetOrigin[0])), int(math.Floor(resetOrigin[2]))
	return g, true
}

// defaultClearAreaHeight is Config.ClearAreaHeight's default.
const defaultClearAreaHeight = 4

// clearArea wipes the space above the ground around resetOrigin (this
// episode's effective reset destination - resetAttempt's own
// activeResetOrigin, Config.ResetOrigin unless this episode's
// TaskOverride.ResetOrigin set a different one; see Config.ClearAreaRadius).
// Done before the teleport, while the area is still loaded around the
// bot. Best effort: a failure is logged, never fails the Reset.
func (e *Environment) clearArea(ctx context.Context, resetOrigin *[3]float64) {
	if e.cfg.ClearAreaRadius <= 0 || resetOrigin == nil {
		return
	}
	clearer, ok := e.agent.(AreaClearer)
	if !ok {
		return
	}
	height := e.cfg.ClearAreaHeight
	if height <= 0 {
		height = defaultClearAreaHeight
	}
	// y uses Round, not Floor: o[1] is the bot's raw, server-reported
	// feet-Y at the moment ResetOrigin was captured (applyAutoResetOrigin,
	// mc-rsi-trainer's cmd/rsi-train/main.go), typically right after
	// connecting - before physics has necessarily settled it to the clean
	// integer a resting feet-Y always converges to (groundY+1). A capture
	// landing a hair below that integer (e.g. -60.00003 instead of -60.0)
	// still means "resting on the block at -61", but Floor rounds it down
	// to -61 instead - the ground block itself, not the air cell above it
	// - so the fill below (y to y+height) wipes the ground along with it.
	// Found live 2026-10-04: repeated trainer restarts, each re-capturing
	// ResetOrigin fresh, ate through an entire 3-block soil layer down to
	// bedrock on two of ten bots over several days. Round has no such
	// one-sided bias; X/Z keep Floor since an off-by-one there only
	// shifts the clear box's footprint by a block, never reaches into the
	// ground layer the way a mis-floored Y does.
	o := *resetOrigin
	x, y, z := int(math.Floor(o[0])), int(math.Round(o[1])), int(math.Floor(o[2]))
	r := e.cfg.ClearAreaRadius
	if err := clearer.ClearAir(ctx, x-r, y, z-r, x+r, y+height, z+r); err != nil {
		log.Printf("rlenv: clearing area around (%d,%d,%d): %v", x, y, z, err)
	}
}

// defaultCloneAreaDepth is Config.CloneAreaDepth's default.
const defaultCloneAreaDepth = 3

// cloneAreaLiftClearance is how far above the clone destination's own top
// (sy+height) cloneArea's pre-paste safety lift teleports the bot - see
// that lift's own doc comment for why it exists at all. A few blocks of
// real margin, not just "one block above the highest possible paste":
// TeleportTo's own doc comment notes the bot's tracked position can lag
// the actual teleport briefly, and this only has to clear a /clone that
// pastes blocks (not kill the bot from fall damage on the way back down,
// which PillarUp-style single-block drops never risk here either).
const cloneAreaLiftClearance = 5

// cloneAreaLiftSkipMargin is how far above the clone destination's own
// top (sy+height), or below its own bottom (sy-depth), the bot's
// current position must already be before cloneArea's pre-paste lift
// (below) is skipped entirely, rather than always firing unconditionally
// regardless of where the bot already is. A small positive margin, not
// zero, for the same tracked-position-can-lag-reality reason
// cloneAreaLiftClearance itself exists - this only has to rule out
// "obviously already well clear," not provide the lift's own full
// safety margin. Found live, mc-rsi-trainer, 2026-12-23: a
// multiplayer.disconnect.flying kick landed 70ms after exactly this
// lift's own clientbound teleport packet for one bot, and separately -
// since nothing in this curriculum trains or rewards health recovery -
// repeated resets each risking the lift's own accepted "not kill the
// bot, but not free" fall damage (cloneAreaLiftClearance's own doc
// comment) can accumulate into an unintended death over many episodes.
// The lift is a large, often 50+ block vertical RCON /tp (e.g. straight
// up from a mine_buried dig at very negative Y to this fixed, template-
// anchored safeY), and skipping it whenever the bot is already clear of
// the destination column - on EITHER side, not just above it, see the
// lift's own call site for why checking only the top isn't enough for a
// mining-heavy curriculum - can only reduce how often that kind of
// teleport and its fall-damage risk fire, never weaken the suffocation
// protection it exists for: a bot already outside [sy-depth, sy+height]
// isn't in the incoming /clone's way regardless of which side it's clear
// on, or whether it gets lifted further still.
const cloneAreaLiftSkipMargin = 2

// vanillaCloneBlockLimit is vanilla's own /clone command cap - the same
// 32,768-block ceiling CloneArea's own doc comment already documents for a
// single call. A radius big enough to need this (mc-rsi-trainer,
// 2026-10-29: widening -clone-area-radius past -24 so a wider mine_buried
// search radius can't point past the template's own, smaller-radius ground
// truth - found live the two had silently drifted apart) exceeds it easily:
// radius 32, the default height (4) and this run's own depth (8) is
// 65*65*13 = 54,925 blocks, well over the cap in one /clone.
const vanillaCloneBlockLimit = 32768

// cloneAreaZBandSize returns how many Z rows one /clone call can safely
// cover for a given X span and Y span (height+depth+1) without exceeding
// vanillaCloneBlockLimit, and whether that's even possible at all (false
// when xSpan*ySpan alone already exceeds the limit - a single Z row would
// still be too big, meaning this radius/height/depth combination has no
// safe single-axis split and the caller should give up rather than issue a
// command vanilla will reject anyway). Pulled out of cloneArea as its own
// function so the band-size arithmetic is unit-testable without a live
// RCON connection.
func cloneAreaZBandSize(xSpan, ySpan int) (bandSize int, ok bool) {
	perRow := xSpan * ySpan
	if perRow <= 0 || perRow > vanillaCloneBlockLimit {
		return 0, false
	}
	return vanillaCloneBlockLimit / perRow, true
}

// cloneArea reports whether it pasted the whole box (cloneVolume).
//
// cloneArea restores the space around resetOrigin (this episode's
// effective reset destination - see clearArea's own doc comment) to a
// known-good template (see Config.CloneAreaFrom's own doc comment for
// why this exists instead of, or alongside, clearArea). Done before the
// teleport, same as clearArea, while the area is still loaded around the
// bot. Best effort: a failure is logged, never fails the Reset.
//
// Issues one /clone per Z-band of up to cloneAreaZBandSize rows rather than
// one call for the whole box - found live, 2026-10-29, widening
// -clone-area-radius to 32 (see vanillaCloneBlockLimit's own doc comment
// for why): a radius/height/depth combination whose full box exceeds
// vanilla's 32,768-block /clone cap used to just silently clone nothing (an
// RCON error, logged and swallowed by this function's own "best effort"
// contract) rather than ever splitting itself up. Splits along Z only, not
// X too - every real combination so far keeps xSpan*ySpan comfortably
// under the cap on its own (65*13=845 for radius 32/height 4/depth 8),
// leaving plenty of room for a Z band wider than 1; a genuinely huge
// xSpan*ySpan that doesn't would need a 2-axis split this doesn't attempt,
// and cloneAreaZBandSize's own ok=false return makes that case a clear
// no-op (logged) instead of a doomed, oversized RCON command.
func (e *Environment) cloneArea(ctx context.Context, resetOrigin *[3]float64) bool {
	g, ok := e.cloneGeometry(resetOrigin)
	if !ok {
		if r, h, d := e.cloneDims(); e.cfg.CloneAreaFrom != nil && resetOrigin != nil && r > 0 {
			if _, fits := cloneAreaZBandSize(2*r+1, h+d+1); !fits {
				log.Printf("rlenv: clone-area-from radius %d/height %d/depth %d (%d x %d blocks per Z row) exceeds vanilla's %d-block /clone limit even one Z row at a time - reduce one of them", r, h, d, 2*r+1, h+d+1, vanillaCloneBlockLimit)
			}
		}
		return false
	}
	cloner := e.agent.(AreaCloner)
	r, height, depth, bandSize := g.r, g.height, g.depth, g.bandSize

	src := *e.cfg.CloneAreaFrom
	sx, sy, sz := int(math.Floor(src[0])), g.sy, int(math.Floor(src[2]))
	// Jittering sx/sz (not sy - CloneAreaFrom's own doc comment requires
	// every destination to share its exact ground height) picks a
	// different window of the source template each Reset - see
	// Config.CloneAreaJitter's own doc comment for why this, not just
	// Config.Jitter, is what actually varies the seeded layout a bot sees.
	if e.cfg.CloneAreaJitter > 0 {
		j := e.cfg.CloneAreaJitter
		sx += e.rng.Intn(2*j+1) - j
		sz += e.rng.Intn(2*j+1) - j
	}
	// dy is CloneAreaFrom's own Y, not ResetOrigin's - the entire point of
	// cloning over clearing (see CloneAreaFrom's doc comment): no boundary
	// is ever computed from the bot's own, possibly-imprecise position.
	dx, dz := g.dx, g.dz

	// Lift the bot clear of the destination column's own Y-range
	// (dy-depth..dy+height, identical every Reset since it's keyed off
	// CloneAreaFrom's own fixed Y, not ResetOrigin's) before pasting onto
	// it - resetAttempt calls cloneArea before teleporting the bot to its
	// new origin (that teleport only resolves afterward, further down),
	// so without this the bot is still standing wherever the *previous*
	// episode left it - almost always inside this exact volume, since a
	// bot's own working area/ResetOrigin is fixed across episodes.
	// Vanilla's /clone pastes blocks straight through any entity
	// standing in the destination, so cloning fresh solid terrain onto an
	// occupied cell suffocates the bot ("death.attack.inWall") and
	// triggers a vanilla death + respawn to the world's default spawn
	// point, far from any working area. Found live, 2026-11-28/29: 70 of
	// 73 deaths across one 13-hour, 16-bot window happened within 15
	// seconds of this exact clone, and the resulting respawn can strand
	// a bot off in the wrong terrain for many minutes (one observed
	// instance: 23 minutes, stuck retrying a single pathfinding step
	// near world spawn that was never reachable) before the *next*
	// reset's own clone+teleport accidentally fixes it by relocating the
	// bot again. X/Z stay wherever the bot already is - only Y needs to
	// clear the paste, and every column in the destination radius shares
	// the same fixed Y-range regardless of X/Z.
	// The lift must actually be *confirmed* before any pasting happens -
	// found live, 2026-11-30: this exact TeleportTo call failed with
	// "position never synced... within 10s" 1160 times in under 24 hours
	// (the same underlying TeleportTo reliability issue mc-rsi-trainer's
	// own docs/bugs/disconnect-recovery-nested-retries-slow.md already
	// traces for the post-clone origin teleport - a systemic problem in
	// agent.TeleportTo itself, not specific to this call). The original
	// version here logged the error and pasted anyway, on the mistaken
	// assumption that a failed lift was rare enough not to matter -
	// traced one specific bot through this exact failure live: lift
	// failed, clone pasted directly onto its unmoved position, embedded
	// it (both feet and head cells SOLID) for ~650ms of real suffocation
	// damage before a later attempt's teleport finally confirmed. Pasting
	// blind defeats the entire point of lifting first, so a lift that
	// can't be confirmed must skip this attempt's own paste entirely
	// instead - the caller's own outer retry (resetAttempt's 3 attempts,
	// instrumentedEnvironment's 6 on top of that) will simply try the
	// whole thing again, which is slow but never dangerous.
	if resetAgent, ok := e.agent.(ResetAgent); ok {
		pos, _, _, posOk := e.agent.GetPosition()
		if !posOk {
			log.Printf("rlenv: skipping clone onto (%d,%d,%d) this attempt - bot position unknown, can't confirm the pre-paste lift", dx, sy, dz)
			return false
		}
		// Only actually lift if the bot isn't already clear of the
		// destination column on EITHER side - see
		// cloneAreaLiftSkipMargin's own doc comment for why this check
		// exists at all. The destination's own paste range is
		// [sy-depth, sy+height] (see the comment above on dy-depth..
		// dy+height); a bot already below sy-depth is exactly as safe
		// from this paste as one already above sy+height, and for a
		// mining-heavy curriculum (mine_buried/mine_far/chain_mine
		// routinely end an episode far below sy-depth, not just a
		// little below it) that's the common case, not the rare one -
		// checking only the top half here would have kept lifting on
		// nearly every Reset regardless. The paste loop below still
		// always runs either way: skipping the lift only skips the
		// (sometimes unnecessary) teleport, never the terrain restore
		// it was protecting.
		top := float64(sy + height + cloneAreaLiftSkipMargin)
		bottom := float64(sy - depth - cloneAreaLiftSkipMargin)
		if pos.Y <= top && pos.Y >= bottom {
			safeY := float64(sy + height + cloneAreaLiftClearance)
			if err := resetAgent.TeleportTo(ctx, pos.X, safeY, pos.Z); err != nil {
				log.Printf("rlenv: skipping clone onto (%d,%d,%d) this attempt - lifting clear first failed: %v", dx, sy, dz, err)
				return false
			}
		}
	}

	for zOffset := -r; zOffset <= r; zOffset += bandSize {
		zEnd := zOffset + bandSize - 1
		if zEnd > r {
			zEnd = r
		}
		if err := cloner.CloneArea(ctx, sx-r, sy-depth, sz+zOffset, sx+r, sy+height, sz+zEnd, dx-r, sy-depth, dz+zOffset); err != nil {
			log.Printf("rlenv: cloning area from (%d,%d,%d) onto (%d,%d,%d), Z band [%d,%d]: %v", sx, sy, sz, dx, sy, dz, zOffset, zEnd, err)
			return false
		}
	}
	return true
}

// collectDropsTimeout bounds one collectDrops call: a few drops at a walk
// and a short wait each, well inside Config.StepTimeout's default.
const collectDropsTimeout = 6 * time.Second

// collectDrops collects the items a step that just mined something dropped
// (see Config.CollectDrops) and returns how many it actually collected -
// Step's own source of truth for whether that collection succeeded, since a
// drop that cannot be collected (unreachable, or the attempt times out)
// otherwise leaves no trace: CollectNearbyItems logs the failure itself but
// returns 0, not an error, when nothing at all could be collected.
//
// breakKnown/breakX/breakY/breakZ (minedBreakX/Y/Z at the call site) back a
// fallback search anchored at the step's own break position, tried only if
// the normal bot-anchored search above finds nothing. Added 2026-11-07
// (docs/plans/21-buried-mining-success.md): confirmed live that a single
// step's own clamped goto hop (dispatchGoToTarget's
// blindExploreStepDistance) can mine through several blocks before the
// agent settles - an 8-block dig in one step, in one case - leaving the
// break, and its drop, several blocks behind where a bot-anchored search
// then centers. Searching from the break position too catches exactly
// that: the agent still walks there from its own real position via
// models.ItemCollectorAt; only which drops count as "nearby" changes.
func (e *Environment) collectDrops(ctx context.Context, breakKnown bool, breakX, breakY, breakZ float64) int {
	collector, ok := e.agent.(models.ItemCollector)
	if !ok {
		return 0
	}
	cctx, cancel := context.WithTimeout(ctx, collectDropsTimeout)
	n, err := collector.CollectNearbyItems(cctx, collectDropsRadius)
	cancel()
	if err != nil && ctx.Err() == nil {
		log.Printf("rlenv: collecting drops after a mine step: %v", err)
	}
	if n > 0 || !breakKnown {
		return n
	}
	collectorAt, ok := e.agent.(models.ItemCollectorAt)
	if !ok {
		return n
	}
	bctx, bcancel := context.WithTimeout(ctx, collectDropsTimeout)
	defer bcancel()
	n2, err2 := collectorAt.CollectNearbyItemsAt(bctx, models.V3{X: breakX, Y: breakY, Z: breakZ}, collectDropsRadius)
	if err2 != nil && ctx.Err() == nil {
		log.Printf("rlenv: collecting drops near the break position after a mine step: %v", err2)
	}
	return n2
}

// collectDropsRadius is how far around the bot collectDrops looks for drops:
// a block's drop lands within a block or two of it, and the bot stands next
// to the block.
const collectDropsRadius = 6.0

// chainActive reports whether this episode is a multi-step chain episode.
func (e *Environment) chainActive() bool { return e.cfg.ChainStage > 0 }

// chainObs is the chain block of the observation from the cached state.
func (e *Environment) chainObs() chainObs {
	if !e.chainActive() {
		return chainObs{}
	}
	return chainObs{logs: e.chainInv.logs, planks: e.chainInv.planks, tables: e.chainInv.tables, placed: e.chainTablePlaced}
}

// chainCraftTarget is what ActionCraft crafts right now in a chain episode
// ("" if nothing useful can be), from the cached inventory.
func (e *Environment) chainCraftTarget() string {
	return nextChainCraft(e.cfg.ChainStage, e.cfg.CraftTargetItem, e.cfg.CraftGoalCount, e.chainInv, e.chainTablePlaced, e.chainTableReachable)
}

// refreshChain re-reads the inventory counts the chain cares about and
// whether the table this episode placed is still there.
func (e *Environment) refreshChain() {
	if !e.chainActive() {
		return
	}
	e.chainInv = chainInventory{
		logs:   e.agent.InventoryCount(chainLog),
		planks: e.agent.InventoryCount(chainPlanks),
		sticks: e.agent.InventoryCount(chainStick),
		tables: e.agent.InventoryCount(chainTable),
	}
	if e.cfg.CraftTargetItem != "" {
		e.chainInv.goals = e.agent.InventoryCount(e.cfg.CraftTargetItem)
	}
	if e.cfg.ChainStage >= ChainPlace && e.placeAttempted {
		e.recordPlacedTable() // every table beside the bot, for removal at Reset
	}
	e.chainTablePlaced = e.placedAt != nil && e.agent.BlockNameAt(e.placedAt.x, e.placedAt.y, e.placedAt.z) == chainTable
	if !e.chainTablePlaced && e.placeAttempted && e.chainInv.tables == 0 {
		// Not where we recorded it (or never recorded), and none in hand: a
		// table the bot's view was slow to show when it was placed may be in
		// sight by now (only after a place action: see placeAttempted).
		if x, y, z, found, err := e.agent.FindVisibleBlock(context.Background(), chainTable, chainTableSearchRadius); err == nil && found {
			e.notePlacedTable(farSeededBlock{int(math.Floor(x)), int(math.Floor(y)), int(math.Floor(z))})
			e.chainTablePlaced = true
		}
	}
	// Only stage >= ChainUse ever needs this (nextChainCraft's goal-item
	// branch is the only consumer), so skip the extra FindVisibleBlock call
	// for earlier stages, where a table existing is already enough.
	e.chainTableReachable = e.chainTablePlaced && e.cfg.ChainStage >= ChainUse && e.chainTableWithinReach()
}

// chainTableWithinReach reports whether a crafting table is currently
// visible within craftTableReachRadius - mirrors agent.CraftItem's own real
// requirement for the goal item (too large for the 2x2 inventory grid, so
// it always goes through agent.openCraftingTable's FindVisibleBlock, same
// radius). See nextChainCraft's doc comment for why chainTablePlaced alone
// (a plain "does a table exist somewhere" check) isn't enough.
func (e *Environment) chainTableWithinReach() bool {
	_, _, _, found, err := e.agent.FindVisibleBlock(context.Background(), chainTable, craftTableReachRadius)
	return err == nil && found
}

// craftTableReachRadius must track agent/craft.go's own craftTableSearchRadius
// (unexported there, so not reusable directly) - the real radius CraftItem
// searches within for any recipe too large for the 2x2 inventory grid.
const craftTableReachRadius = 32

// chainTableSearchRadius is how far refreshChain looks for a placed table
// that it has no record of.
const chainTableSearchRadius = 6

// recordPlacedTable finds the tables beside the bot (a place step chooses
// its own cell and reports only success) and remembers them, so they are
// seen as placed and removed at the next Reset. refreshChain runs it every
// step, so a table is found even when the step that placed it saw nothing.
func (e *Environment) recordPlacedTable() {
	if !e.chainActive() {
		return
	}
	pos, _, _, ok := e.agent.GetPosition()
	if !ok {
		return
	}
	bx, by, bz := models.StandingCell(pos)
	for _, c := range models.PlacementCandidates(bx, by, bz) {
		x, y, z := int(c.Cell.X), int(c.Cell.Y), int(c.Cell.Z)
		if e.agent.BlockNameAt(x, y, z) == chainTable {
			e.notePlacedTable(farSeededBlock{x, y, z})
		}
	}
}

// notePlacedTable remembers a table in the world: the first is "the" placed
// table (what tablePlaced tracks), and every one is queued for removal at
// the next Reset - a second table (a placement whose success the bot's view
// was slow to show, then repeated) must not be left standing.
func (e *Environment) notePlacedTable(b farSeededBlock) {
	if e.placedAt == nil {
		e.placedAt = &b
	}
	for _, s := range e.farSeeded {
		if s == b {
			return
		}
	}
	e.farSeeded = append(e.farSeeded, b)
}

// seedChain prepares a chain episode at (x, y, z), the cell two blocks beyond
// the goto target: an empty inventory, no stray drops, and a tree (a column
// of logs tall enough for the chain plus a spare) standing there for the bot
// to find.
func (e *Environment) seedChain(ctx context.Context, far FarSeedAgent, x, y, z int) error {
	chain, ok := e.agent.(ChainSeedAgent)
	if !ok {
		return errChainSeedRequiresChainSeedAgent
	}
	if err := chain.ClearInventory(ctx); err != nil {
		return fmt.Errorf("clearing the inventory for a chain episode: %w", err)
	}
	if err := chain.ClearDroppedItems(ctx, x, y, z, chainDropClearRadius); err != nil {
		return fmt.Errorf("clearing stray drops at the tree: %w", err)
	}
	columns := ChainTreeColumns(ChainTreeLogs(e.cfg.ChainStage, e.cfg.CraftTargetItem, e.cfg.CraftGoalCount))
	height := columns[0] // the first column is always the tallest
	// Wipe the ground-level space around the tree first. A previous episode's
	// table is normally removed at Reset, but one this instance never
	// recorded (a crash or restart between episodes, a placement whose
	// success it could not see) would still be standing where the bot is
	// about to work, and right-clicking beside it opens its crafting screen
	// instead of placing anything. Found live.
	if clearer, ok := e.agent.(AreaClearer); ok {
		if err := clearer.ClearAir(ctx, x-chainSeedClearRadius, y, z-chainSeedClearRadius, x+chainSeedClearRadius, y+height+1, z+chainSeedClearRadius); err != nil {
			log.Printf("rlenv: clearing the chain work area around (%d,%d,%d): %v", x, y, z, err)
		}
	}
	// One column per ChainTreeColumns entry, so a tree for several goal
	// items (Config.CraftGoalCount) stays within reach from the ground.
	for c, h := range columns {
		dx, dz := chainTreeColumnOffset(c)
		for i := 0; i < h; i++ {
			if err := far.SeedBlockAt(ctx, e.cfg.MineTargetBlock, x+dx, y+i, z+dz); err != nil {
				return fmt.Errorf("seeding the chain tree: %w", err)
			}
			e.farSeeded = append(e.farSeeded, farSeededBlock{x + dx, y + i, z + dz})
		}
	}
	e.chainAnchor = &farSeededBlock{x, y, z}
	return nil
}

// chainSeedClearRadius is how far around the tree base seedChain clears.
const chainSeedClearRadius = 4

// chainDropClearRadius is how far around the tree, and around the bot's
// previous position, stray drops are cleared.
const chainDropClearRadius = 16

// clearChainDrops removes what the previous chain episode left lying about:
// drops near where the bot stood and near the tree. Best effort.
func (e *Environment) clearChainDrops(ctx context.Context) {
	chain, ok := e.agent.(ChainSeedAgent)
	if !ok || (e.chainAnchor == nil && !e.chainActive()) {
		return
	}
	if pos, _, _, ok := e.agent.GetPosition(); ok {
		if err := chain.ClearDroppedItems(ctx, int(math.Floor(pos.X)), int(math.Floor(pos.Y)), int(math.Floor(pos.Z)), chainDropClearRadius); err != nil {
			log.Printf("rlenv: clearing drops around the bot: %v", err)
		}
	}
	if a := e.chainAnchor; a != nil {
		if err := chain.ClearDroppedItems(ctx, a.x, a.y, a.z, chainDropClearRadius); err != nil {
			log.Printf("rlenv: clearing drops at the tree: %v", err)
		}
	}
}

// compositeGotoTask reports whether this episode is "go to the target, then
// mine/craft/use-vault/clear-spawner there": the goto task active
// alongside another real task. Reaching the target doesn't end such an
// episode. goToTargetActive(), not the raw !GoToTargetDisabled this used
// before buried-target exploration existed: mine_buried/chain_mine's
// target is always configured (MineTargetBlock/ChainMineTargetBlock), so
// this now also covers the buried-search window, giving it the same
// "arriving doesn't end the episode" treatment any other goto-then-mine
// task already had.
//
// UnlockVaultSearchRadius/TrialSpawnerSearchRadius generalize this same
// treatment to unlock_vault/trial_spawner_clear[_ominous] (docs/plans/
// 32-cross-task-exploration-and-search.md, mc-rsi-trainer, local/
// untracked) - found live writing this generalization's own test:
// without this, arriving at the vault's resolved position (or an
// unexplored quadrant corner) fell through to the plain "goto" branch
// below and ended the episode outright, before the bot ever got a chance
// to actually use the vault or let combat clear the spawner.
func (e *Environment) compositeGotoTask() bool {
	return e.goToTargetActive() && (e.cfg.MineTargetBlock != "" || e.cfg.CraftTargetItem != "" ||
		e.cfg.UnlockVaultSearchRadius > 0 || e.cfg.TrialSpawnerSearchRadius > 0)
}

// taskActionReady reports whether the mine or craft this episode's target is
// for can be done right now: the block is visible, or the craft is ready.
// taskActionReady reports whether the mine or craft this episode's target
// is for can be done right now: the block is visible, or the craft is
// ready. Once buriedTargetActive() (a buried target is this episode's
// current task — mine_buried from the start, or chain_mine once
// craftedGoal is true), only mine-readiness is consulted, ignoring
// craftReady entirely — found live writing this wiring's own test:
// chainCraftTarget() stays "ready" after the chain's goal item is crafted
// whenever enough ingredients remain for a second one (nextChainCraft has
// no "already done" check, only an ingredient-sufficiency one), which
// otherwise disabled ActionGoToTarget via the rule below for a reason
// that has nothing to do with the actual ore search.
func (e *Environment) taskActionReady() bool {
	mineReady := e.cfg.MineTargetBlock != "" && e.mineVisible
	if e.buriedTargetActive() {
		return mineReady
	}
	return mineReady || (e.cfg.CraftTargetItem != "" && e.craftReady)
}

// seedAtGoal reports whether this episode's mine block / crafting table go
// next to the goto target (Config.SeedAtGoal on a composite episode).
func (e *Environment) seedAtGoal() bool {
	return e.cfg.SeedAtGoal && e.compositeGotoTask()
}

// farSeededBlock is a block seedFarTargets placed.
type farSeededBlock struct{ x, y, z int }

// farSeedOffset leaves a full block of horizontal clearance between the goto
// target and a seeded block. A one-block offset is reachable, but a player
// navigating to the target can still enter the seeded block's collision box.
const farSeedOffset = 2

// seedFarTargets places this composite episode's mine block and/or crafting
// table (and the craft ingredients) next to the goto target, on the cell two
// blocks +X of it, so the bot must travel to find them without being spawned
// inside the placement. Placed blocks are recorded and removed at the next
// Reset.
func (e *Environment) seedFarTargets(ctx context.Context) error {
	return e.seedFarTargetsAt(ctx, e.targetX, e.targetY, e.targetZ)
}

// seedFarTargetsAt is seedFarTargets against an explicit goto target
// rather than e.targetX/Y/Z - used by seedSubgoals, which seeds for a
// task other than the one whose target e.targetX/Y/Z holds.
func (e *Environment) seedFarTargetsAt(ctx context.Context, tx, ty, tz float64) error {
	far, ok := e.agent.(FarSeedAgent)
	if !ok {
		return errFarSeedRequiresFarSeedAgent
	}
	x, y, z := int(math.Floor(tx))+farSeedOffset, int(math.Floor(ty)), int(math.Floor(tz))
	if e.cfg.ChainStage > 0 {
		return e.seedChain(ctx, far, x, y, z)
	}
	if e.cfg.MineTargetBlock != "" {
		if err := far.SeedBlockAt(ctx, e.cfg.MineTargetBlock, x, y, z); err != nil {
			return fmt.Errorf("seeding mine target at the goto target: %w", err)
		}
		e.farSeeded = append(e.farSeeded, farSeededBlock{x, y, z})
	}
	if e.cfg.CraftTargetItem != "" {
		seed := far.SeedCraftIngredientsAt
		if counted, ok := e.agent.(CountedCraftSeedAgent); ok && e.cfg.CraftGoalCount > 1 {
			seed = func(ctx context.Context, itemName string, x, y, z int) error {
				return counted.SeedCraftIngredientsAtFor(ctx, itemName, e.cfg.CraftGoalCount, x, y, z)
			}
		}
		if err := seed(ctx, e.cfg.CraftTargetItem, x, y, z); err != nil {
			return fmt.Errorf("seeding craft ingredients at the goto target: %w", err)
		}
		e.farSeeded = append(e.farSeeded, farSeededBlock{x, y, z})
	}
	return nil
}

// removeFarSeeded clears the blocks the previous episode's seedFarTargets
// placed (best effort; see BlockRestorer). They are outside the reach of
// Config.ClearAreaRadius, so without this they would pile up across the map.
func (e *Environment) removeFarSeeded(ctx context.Context) {
	blocks := e.farSeeded
	e.farSeeded = nil
	restorer, ok := e.agent.(BlockRestorer)
	if !ok {
		return
	}
	for _, b := range blocks {
		if err := restorer.RestoreBlock(ctx, b.x, b.y, b.z, "minecraft:air"); err != nil {
			log.Printf("rlenv: removing far-seeded block at (%d,%d,%d): %v", b.x, b.y, b.z, err)
		}
	}
}
