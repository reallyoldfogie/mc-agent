package rlenv

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"time"
)

// Config configures an Environment. There is deliberately no notion of a
// task *type* here (see doc.go): TargetOffset is the one task this
// environment knows how to pose, "reach a point offset from wherever Reset
// found the bot."
type Config struct {
	// TargetOffset is added to the bot's position at Reset to produce this
	// episode's target (Environment.targetX/Y/Z). Using an offset from the
	// live position, rather than a fixed absolute world coordinate, is a
	// deliberate workaround for not having a real reset/teleport mechanism
	// yet (RSI_TRAINING_PLAN.md item 2, "Episode reset strategy" — still
	// unverified whether mc-agent's RCON dependency is wired up for this):
	// every Reset poses a reachable, bot-relative task without needing to
	// move the bot anywhere.
	TargetOffset [3]float64

	// ArrivalThreshold is the distance (in blocks) within which the bot
	// counts as having reached a target.
	ArrivalThreshold float64

	// StepTimeout bounds how long one Step waits for a dispatched
	// movement action's models.Completion to resolve before giving up on
	// *this step* (see environment.go's Step doc comment). The dispatched
	// action may still be running in the background past this deadline —
	// StepTimeout bounds one Step call, not the action itself.
	StepTimeout time.Duration

	// MineTargetBlock, if set, is the block name (e.g. "minecraft:stone")
	// this episode's mining task targets — enables ActionMine, following
	// TargetOffset's "environment poses the task" pattern
	// (docs/plans/RL_ACTION_SPACE_EXPANSION.md Phase 2a option (a)). Empty
	// (the default) means this Environment instance doesn't pose a mining
	// task: ActionMine becomes a safe no-op, the same way ActionWait always
	// is, rather than an error — see action.go's resolveDispatch.
	MineTargetBlock string

	// MineSearchRadius bounds FindVisibleBlock's search when locating the
	// nearest visible MineTargetBlock instance, in blocks. Ignored if
	// MineTargetBlock is empty. <= 0 defers to FindVisibleBlock's own
	// built-in default (8 blocks, see agent/actions.go) rather than being
	// validated here. Also bounds UseMineTargetMemory's fallback, below.
	MineSearchRadius int

	// UseMineTargetMemory, if true, fills the gap live FindVisibleBlock
	// leaves the instant line-of-sight on MineTargetBlock is lost: the
	// policy's own "known target" signal (mineKnownX/Y/Z/mineEverSeen,
	// which backs ActionGoToTarget's dig-there navigation once a target
	// has been seen even once) goes dark today the moment that happens,
	// even if the persistent world-memory store
	// (docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md) remembers exactly
	// where that block type was last seen. With this set, losing live LOS
	// falls back to the nearest remembered, unreserved, non-container
	// sighting of MineTargetBlock (via rlenv.MineTargetMemoryAgent), still
	// bounded by MineSearchRadius so memory can't send the policy
	// arbitrarily far outside this task's working area.
	//
	// Deliberately feeds only mineKnownX/Y/Z/mineEverSeen, never
	// mineDx/Dy/Dz/mineVisible directly (revised 2026-11-25 - originally
	// this set both identically, reusing mineDx/Dy/Dz/mineVisible as-is
	// rather than needing new observation dims the way
	// UseCraftIngredientMemory/UsePlaceIngredientMemory each did): a live
	// sighting being visible already implies the bot's own digging exposed
	// it, so treating it as directly mineable (ActionMine's own dispatch
	// coordinates) is safe - a remembered one carries no such guarantee,
	// and for a buried target is very often still fully encased in undug
	// stone. Routing it through mineKnownX/mineEverSeen instead sends the
	// bot on the same safe, incremental dig-there approach a live sighting
	// lost from view already gets, rather than a direct approach-and-mine
	// attempt against a target it may not be able to reach at all (found
	// live, 2026-11-24/25: see ApproachOptions.SkipUnreachableFallback's
	// own doc comment). See rejectMineKnownMemory (environment.go) for the
	// companion safeguard this requires: a stale or deliberately-wrong
	// memory (mc-rsi-trainer's own MemorySeedInaccurateProb) must not
	// leave the bot permanently parked at a dead end once it arrives and
	// finds nothing. false (the default) means zero behavior change.
	UseMineTargetMemory bool

	// MineRequiredTool, if set, is an item name (e.g.
	// "minecraft:wooden_pickaxe") DefaultEpisodeSeeder ensures is in the
	// bot's inventory before this episode's mining task starts (via
	// SeedGiveItem) — see docs/plans/14-buried-block-mining-and-memory-map.md
	// (mc-rsi-trainer) "Part 3": mc-agent's own mining code has no tool-tier
	// gating, but the live server does, and the generic "mined" completion
	// check alone can't tell a correctly-tooled success from a bare-handed
	// one that drops nothing. Ignored if MineTargetBlock is empty, and only
	// meaningful if the seeder in use actually implements ToolSeedAgent
	// (DefaultEpisodeSeeder does; a seeder that doesn't is free to ignore
	// this field entirely rather than fail the episode over it).
	MineRequiredTool string

	// MineRequiredToolEnchantments, if non-empty, asks DefaultEpisodeSeeder
	// to give MineRequiredTool pre-enchanted (via SeedGiveEnchantedItem)
	// instead of plain (SeedGiveItem) — keys are enchantment IDs (e.g.
	// "efficiency" or "minecraft:efficiency" — normalized the same
	// lenient way item names already are), values their level. Exists
	// because a
	// live validation run found digging through solid ground is
	// dominated by movement/pathing overhead, not break time, but a
	// faster break time is still free, safe, and compounds with any later
	// fix to that overhead — see
	// docs/plans/14-buried-block-mining-and-memory-map.md's follow-up
	// notes (mc-rsi-trainer). Ignored if MineRequiredTool is empty, or if
	// the seeder/agent in use doesn't implement EnchantedToolSeedAgent
	// (DefaultEpisodeSeeder then falls back to ToolSeedAgent's plain
	// SeedGiveItem, exactly as if this field were unset — never fails the
	// episode just because enchanting isn't available).
	MineRequiredToolEnchantments map[string]int

	// MineTargetBuried, if true, tells DefaultEpisodeSeeder that
	// MineTargetBlock is already present somewhere in the world (e.g.
	// baked into a shared clone-reset template's underground stone band —
	// docs/plans/14-buried-block-mining-and-memory-map.md, mc-rsi-trainer)
	// rather than something it needs to place. Caught live, against a
	// real server: without this, DefaultEpisodeSeeder's default behavior
	// (SeedNearbyBlock, which places a visible instance beside the bot
	// whenever FindVisibleBlock doesn't already see one) placed a second,
	// immediately-visible instance right next to the bot every episode —
	// the buried instance is never visible by design, so it always looked
	// "missing" — defeating burial entirely. This mirrors the composite
	// SeedAtGoal episode's own fix for the identical problem one level up
	// (Environment.resetAttempt already blanks MineTargetBlock/
	// CraftTargetItem before calling Seeder for exactly this reason), but
	// expressed as its own flag since a buried mine task isn't a
	// composite goto episode. Ignored if MineTargetBlock is empty; has no
	// effect on MineRequiredTool's own seeding, which still runs.
	MineTargetBuried bool

	// MineBuriedExploreDepth is how many blocks below the mine-search
	// anchor (Environment.mineSearchAnchorY) buried-search exploration
	// waypoints use for their Y — observationUnknownDirection /
	// markExploredQuadrant / currentGoToTarget while
	// buriedTargetUnresolved(). Decouples vertical explore depth from
	// MineSearchRadius (which is a horizontal/LOS search bound): the
	// historical formula anchorY - MineSearchRadius/2 sent bots to Y-8
	// when radius was 16 while template ore often lived only 2–4 deep.
	// This field is a pure knob — the trainer/curriculum owns the value
	// for the run's ore band; rlenv never hardcodes a distribution.
	// <= 0 keeps the legacy MineSearchRadius/2 behavior for back-compat.
	// Generalized (docs/plans/32-cross-task-exploration-and-search.md,
	// mc-rsi-trainer, local/untracked): the <= 0 fallback now reads
	// blindSearchRadius() instead of MineSearchRadius directly, so
	// unlock_vault/trial_spawner_clear[_ominous] episodes (which have no
	// MineSearchRadius of their own) also get a usable depth - in
	// practice 0 for them (no UnlockVaultSearchRadius/
	// TrialSpawnerSearchRadius-derived depth formula exists), which is
	// the right default: stay at the search anchor's own Y, since neither
	// task is about digging downward the way buried ore is.
	MineBuriedExploreDepth int

	// MineBuriedExploreRadius is how far from the mine-search anchor
	// (Environment.mineSearchAnchorX/Z) buried-search exploration's
	// quadrant corners sit (half this value in each horizontal direction,
	// same shape MineSearchRadius itself already had) —
	// observationUnknownDirection / markExploredQuadrant / currentGoToTarget
	// while buriedTargetUnresolved(). Decouples the blind-exploration
	// patrol's horizontal footprint from MineSearchRadius, which also
	// bounds FindVisibleBlock's literal "can the bot see an already-exposed
	// instance" detection distance — found live, 2026-11-09
	// (mc-rsi-trainer): at MineSearchRadius 16, the quadrant corners sat
	// only ±8 blocks from the anchor, a 16x16 total patrol box far smaller
	// than the area ore was actually seeded across (65x65 at
	// -clone-area-radius 32), so the bot's blind search routinely never
	// covered any of the ore the run seeded elsewhere in its own working
	// area — a bot spectated live would patrol what looked like a single
	// chunk and give up without the ore ever being in reach. Raising
	// MineSearchRadius itself to compensate would also widen
	// FindVisibleBlock's detection distance, making "can see an exposed
	// block" easier than intended; this field lets the patrol box scale
	// independently. <= 0 keeps the legacy MineSearchRadius/2 behavior for
	// back-compat, same convention as MineBuriedExploreDepth above.
	// Generalized (docs/plans/32-cross-task-exploration-and-search.md,
	// mc-rsi-trainer, local/untracked): the <= 0 fallback now reads
	// blindSearchRadius() instead of MineSearchRadius directly, so
	// unlock_vault/trial_spawner_clear[_ominous] episodes also get a
	// usable patrol radius, derived from their own
	// UnlockVaultSearchRadius/TrialSpawnerSearchRadius field.
	MineBuriedExploreRadius int

	// SleepSearchRadius, if > 0, enables ActionSleep: FindNearestBed
	// searches this many blocks for a bed to sleep in. Unlike
	// MineTargetBlock/CraftTargetItem, there is no companion "target
	// name" field — a bed isn't identified by name (it comes in 16
	// colors, see models.BlockShapeManager.IsBed), so SleepSearchRadius
	// alone both enables the capability and bounds the search, following
	// MineSearchRadius's own shape. <= 0 (the default) means this
	// Environment instance doesn't pose a sleep task: ActionSleep becomes
	// a safe no-op, the same way ActionMine/ActionCraft do when
	// unconfigured — see action.go's resolveDispatch/actionLegal. Because
	// ActionSleep is structurally always available (unlike ActionMine/
	// ActionCraft, which additionally need a non-empty target field),
	// this single field is what makes the whole feature inert everywhere
	// until something explicitly turns it on — see
	// docs/plans/SLEEP_ACTION_PLAN.md (local/untracked).
	SleepSearchRadius int

	// PortalSearchRadius, if > 0, enables ActionUsePortal:
	// FindNearestPortal searches this many blocks for a
	// nether_portal/end_portal/end_gateway block to walk into. Same shape
	// as SleepSearchRadius's own doc comment: no companion "target name"
	// field (a portal isn't identified by name — any of the three counts),
	// so this single field both enables the capability and bounds the
	// search. <= 0 (the default) means this Environment instance doesn't
	// pose a dimension-transfer task: ActionUsePortal becomes a safe
	// no-op, the same way ActionMine/ActionCraft/ActionSleep do when
	// unconfigured. Note that reward.go's portalRewardBonus is
	// deliberately NOT gated on this field (mirrors sleptThroughNightBonus's
	// own lack of a Config gate) — a dimension change is rewarded whenever
	// observed, whether or not this instance posed it as the task, same
	// "judge from world-state deltas" philosophy as every other reward in
	// this package.
	PortalSearchRadius int

	// LightPortalSearchRadius, if > 0, enables ActionLightPortal:
	// FindPortalFrame searches this many blocks for an unlit nether
	// portal frame (any vanilla size, 2x3 to 21x21 interior) to ignite.
	// Same shape as PortalSearchRadius's own doc comment: no companion
	// "target name" field, since a frame isn't identified by name either.
	// <= 0 (the default) means this Environment instance doesn't pose a
	// portal-lighting task: ActionLightPortal becomes a safe no-op.
	// Unlike PortalSearchRadius/SleepSearchRadius's reward (deliberately
	// NOT Config-gated), reward.go's lightPortalRewardBonus IS
	// effectively gated by this field: the frame it judges "did this
	// ignite" against (Environment.portalFrame) is only ever tracked
	// while this is > 0 (see refreshPortalFrameTarget) — there's no
	// frame-identifying signal to compare against otherwise, unlike
	// GetDimension()/GetTimeOfDay(), which are always trackable.
	LightPortalSearchRadius int

	// UnlockVaultSearchRadius, if > 0, enables ActionUseVault:
	// FindVisibleBlock searches this many blocks for a minecraft:vault
	// block to unlock. Same shape as PortalSearchRadius's own doc
	// comment: no companion "target name" field, a vault isn't
	// identified by name. <= 0 (the default) means this Environment
	// instance doesn't pose a vault-unlocking task: ActionUseVault
	// becomes a safe no-op. Unlike PortalSearchRadius's reward
	// (deliberately NOT Config-gated), reward.go's vaultRewardBonus IS
	// effectively gated by this field, the same way
	// LightPortalSearchRadius gates lightPortalRewardBonus: the
	// vault_state value it compares before/after (Environment.vaultState)
	// is only ever tracked while this is > 0 (see refreshVaultTarget) -
	// there's no vault-identifying signal to compare against otherwise.
	// docs/plans/28-trial-chamber-readiness.md (local to mc-rsi-trainer,
	// untracked), gap 3.
	UnlockVaultSearchRadius int

	// CraftTargetItem, if set, is the item name (e.g. "minecraft:stick")
	// this episode's crafting task targets — enables ActionCraft, following
	// MineTargetBlock's exact "environment poses the task" pattern
	// (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 1a). Empty (the default)
	// means this Environment instance doesn't pose a crafting task:
	// ActionCraft becomes a safe no-op, not an error — see action.go's
	// resolveDispatch. Independent of MineTargetBlock/TargetOffset: one
	// instance can pose a move-to target, a mine task, and a craft task
	// simultaneously.
	CraftTargetItem string

	// CraftGoalCount is how many of CraftTargetItem the crafting task
	// asks for: the task succeeds once the bot holds this many more than
	// it did when the episode (or, under SubgoalControlled, the
	// activation) started. For a chain episode (ChainStage ChainUse or
	// ChainMine) it is how many goal items to hold before the stage's
	// goal-crafted milestone - the seeded tree grows to cover the extra
	// planks and sticks. Ingredient seeding for a plain craft task scales
	// with it too. 0 or 1 means one, the behaviour before this existed.
	// Found needed live, 2026-12-28: chain_mine's single wooden pickaxe
	// (59 uses) often broke before the buried ore was reached.
	CraftGoalCount int

	// CraftSearchRadius, if > 0, makes the craft task need a crafting table
	// within this many blocks: the craftReady observation feature (and so
	// ActionCraft's mask) is true only while a table is visible that close,
	// on top of the ingredients being held. It is the crafting counterpart of
	// MineSearchRadius gating ActionMine, and exists for the same reason:
	// mc-agent's craft action searches 32 blocks for a table and walks there
	// itself, so without this gate a table 20 blocks away is crafted at
	// without the policy ever travelling. Only meaningful for a recipe that
	// needs a table; for one that fits the 2x2 inventory grid no table is
	// ever seeded and the craft would never become ready. <= 0 (the default)
	// applies no table condition. Ignored if CraftTargetItem is empty.
	CraftSearchRadius int

	// UseCraftIngredientMemory, if true, makes the craft task consult the
	// agent's persistent world-memory store (see
	// docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md) for a remembered, not-
	// yet-reserved location of CraftTargetItem's own missing-ingredient
	// chain whenever craftReady is false — see the observation's own
	// craftIngredientDx/Dy/Dz/Valid doc comment (observation.go). false
	// (the default) means these features are always zero, exactly as if
	// the agent had never seen anything: per the plan's "new vector items
	// default to 0/nil until explicitly turned on" requirement, this is a
	// deliberate opt-in a training run takes, not something that changes
	// an existing run's observation values just by upgrading. Ignored if
	// CraftTargetItem is empty, or if the live agent doesn't implement
	// IngredientMemoryAgent.
	UseCraftIngredientMemory bool

	// PickupTargetItem, if set, is the item name (e.g. "minecraft:stick")
	// this episode's item-pickup task targets — enables ActionPickUpItem,
	// following MineTargetBlock's exact "environment poses the task"
	// pattern (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 2). Empty
	// (the default) means this Environment instance doesn't pose a pickup
	// task: ActionPickUpItem becomes a safe no-op, not an error — see
	// action.go's resolveDispatch. Unlike MineTargetBlock, there's no
	// position-based reward check possible here (the item entity simply
	// disappears once collected — there's no "did this position's content
	// change" the way a mined block's position still exists, now as air):
	// reward is judged from an InventoryCount increase instead, the same
	// shape CraftTargetItem's own reward already uses.
	PickupTargetItem string

	// PickupSearchRadius bounds FindNearestVisibleItemOfType's search when
	// locating the nearest visible PickupTargetItem instance, in blocks.
	// Ignored if PickupTargetItem is empty. <= 0 means unbounded (mirrors
	// FindNearestVisibleItemOfType's own "maxDistance <= 0 disables the
	// limit" convention, unlike MineSearchRadius's "<=0 defers to a built-in
	// default" — FindNearestVisibleItemOfType has no such built-in default
	// to defer to) — see DefaultConfig's own default for a reasonable value.
	PickupSearchRadius int

	// PickupAnyItem, if true (and PickupTargetItem is empty), poses the
	// pickup task as "collect whatever's nearest, regardless of content" —
	// the generalized form of the "pickupnearbyitem" chat command, mirroring
	// FindNearestVisibleItem's own unfiltered search (the predecessor
	// FindNearestVisibleItemOfType was built on top of — see
	// docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 1). Mutually
	// exclusive with PickupTargetItem in practice: if both are set,
	// PickupTargetItem's name-filtered resolution takes precedence (see
	// refreshPickupTarget).
	PickupAnyItem bool

	// PlaceTargetItem, if set, is the item name (e.g. "minecraft:dirt")
	// this episode's standalone placement task targets — enables
	// ActionPlace outside a chain episode, following MineTargetBlock's
	// exact "environment poses the task" pattern. Ignored while
	// ChainStage > 0, which keeps its own existing hardcoded-crafting-table
	// behavior unchanged (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item
	// 2). Empty (the default, and the only option outside a chain episode
	// before this field existed) means no standalone placement task.
	PlaceTargetItem string

	// UsePlaceIngredientMemory, if true, makes the standalone-placement
	// task consult the agent's persistent world-memory store (see
	// docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md) for a remembered,
	// not-yet-reserved location of PlaceTargetItem itself whenever
	// placeStandaloneReady() is false — see the observation's own
	// placeIngredientDx/Dy/Dz/Valid doc comment (observation.go). Same
	// "defaults off, explicit opt-in" shape as UseCraftIngredientMemory,
	// for the same reason — see that field's own doc comment. Ignored
	// while ChainStage > 0 or PlaceTargetItem is empty, or if the live
	// agent doesn't implement IngredientMemoryAgent.
	UsePlaceIngredientMemory bool

	// PillarUpTargetItem, if set, is the item name (e.g. "minecraft:dirt")
	// ActionPillarUp places into the cell it just vacated — enables
	// ActionPillarUp, following EquipTargetItem's exact "environment poses
	// the task" pattern. Unlike every other *TargetItem field, this isn't a
	// dedicated episode's sole goal: agent.PillarUp (docs/plans/
	// PILLAR_JUMP_PLAN.md's Option B) exists specifically as a general-
	// purpose vertical-stuck-recovery move usable *during* another task
	// (mine_buried/chain_mine most of all — see that plan doc's own
	// motivating incident, a bot that fell into an old mined-out hole with
	// no way back up). So unlike ActionCraft/ActionEquip/ActionPlace/etc.,
	// a successful pillar does NOT end the episode or carry its own reward
	// bonus (see action.go's resolveDispatch/actionLegal and reward.go's
	// own note on why) — the Y gain it produces is already captured by
	// whatever generic distance/depth reward term this episode's actual
	// task already pays for moving toward its goal, the same way
	// ActionGoToTarget's own movement is never separately rewarded beyond
	// that delta. Empty (the default) means this Environment instance
	// doesn't pose a pillar-up task: the action becomes a safe no-op via
	// actionLegal, same as every unconfigured *TargetItem action.
	PillarUpTargetItem string

	// FlyTargetOffset is added to the bot's position at Reset to produce
	// this episode's elytra-flight target (Environment.flyTargetX/Y/Z) —
	// the flight-task analogue of TargetOffset, but a genuine 3D offset
	// (altitude included). Only the X/Z components ever drive arrival
	// (see FlyArrivalRadius): agent.FlyTo's own landing behavior ignores
	// the Y it's given — elytra flight can't hover, so it always lands on
	// the ground under the requested X/Z — and Environment's own arrival
	// check mirrors that. Ignored unless FlyTargetActive is also true.
	FlyTargetOffset [3]float64

	// FlyTargetActive enables the flight task — ActionFlyTo becomes legal
	// (once an elytra is equipped) when true, a permanent no-op when
	// false (the default). A separate explicit flag, not "FlyTargetOffset
	// != zero": a zero offset is itself a legitimate configuration (the
	// target is wherever the bot took off from) — the identical ambiguity
	// TargetOffset's own doc comment already documents and
	// GoToTargetDisabled was added to resolve. Flight starts with this
	// lesson already applied rather than repeating it
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 3).
	FlyTargetActive bool

	// FlyArrivalRadius bounds how close, horizontally (X/Z only, matching
	// FlyTo's own landing behavior), the bot must land to count as
	// "arrived." <= 0 defers to FlyTo's own built-in arrival radius; see
	// DefaultConfig's own default for the exact value it mirrors.
	FlyArrivalRadius float64

	// RideVehicleType, if set, is the entity type name (e.g.
	// "minecraft:horse") this episode's mob-riding task targets — enables
	// ActionMount/ActionDismount/ActionVehicleJump, following
	// MineTargetBlock's exact "environment poses the task" pattern
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 4). Empty (the
	// default) means no riding task: all three actions become safe
	// no-ops — see action.go's resolveDispatch.
	RideVehicleType string

	// RideSearchRadius bounds FindNearestVisibleEntityOfType's search when
	// locating the nearest visible RideVehicleType instance, in blocks
	// (also the radius SeedVehicle checks before summoning one — see
	// DefaultEpisodeSeeder). Ignored if RideVehicleType is empty. <= 0
	// means unbounded. No existing chat-command default to mirror here —
	// unlike mine/pickup, "mount <entityType>" (MountNearest) has no
	// radius concept of its own at all — see DefaultConfig's own default
	// for the value chosen instead.
	RideSearchRadius int

	// CombatTargetMobType, if set, is the entity type name (e.g.
	// "minecraft:zombie") this episode's combat task targets — enables
	// ActionCombat, following MineTargetBlock's exact "environment poses
	// the task" pattern (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md
	// Phase 5). Empty (the default) means no combat task. Bot death is
	// already handled generically regardless of this field — see
	// reward.go's computeReward (diedThisStep ends every episode with
	// deathPenalty) — Combat doesn't need, and doesn't add, any
	// special-cased death handling of its own.
	CombatTargetMobType string

	// CombatRadius bounds both FindNearestVisibleEntityOfType's search
	// when locating the nearest visible CombatTargetMobType instance
	// (also the radius SeedCombatMob checks before summoning one) and the
	// radius ActionCombat's own "runcombatwithpolicy <radius> ..."
	// dispatch passes through to agent.RunCombatWithPolicy. <= 0 defers
	// to DefaultConfig's own default, which matches actions/commands.go's
	// own runCombat default radius (16).
	CombatRadius float64

	// CombatIncludePlayers, if true, lets ActionCombat target real
	// connected players as well as hostile mobs
	// (combat.TargetPolicy.IncludePlayers) — see that type's own doc
	// comment ("Players are opt-in so callers do not accidentally enable
	// friendly fire"). Default false: a trained policy must never be able
	// to attack real players unless an episode explicitly asks for it —
	// this is a product/safety decision, not an engineering one (docs/
	// plans/RL_ACTION_SPACE_EXPANSION_III.md's own "Deferred" section,
	// closed out once the user made this call explicitly — see commit
	// history around 2026-10-24).
	CombatIncludePlayers bool

	// CombatIncludeNeutral, if true, lets ActionCombat target neutral
	// mobs (e.g. enderman, wolf) unprovoked, not just hostile ones
	// (combat.TargetPolicy.IncludeNeutral) — mirrors
	// actions/commands.go's own "runcombat [radius] [includeNeutral]"
	// parameter, which this field now also drives. Default false: no
	// safety concern on CombatIncludePlayers' level, but still an
	// explicit opt-in rather than a surprise behavior change for any
	// episode that already configures Config.CombatTargetMobType.
	CombatIncludeNeutral bool

	// CombatSecondary, if true, suppresses ActionCombat's own
	// one-kill-ends-the-episode behavior the same way
	// TrialSpawnerSearchRadius > 0 already does (see that field's own
	// doc comment for the live-confirmed bug it fixed) - generalized
	// here, docs/plans/31-cross-task-mob-reactivity.md (local to
	// mc-rsi-trainer, untracked) Part 2's resolved design, so a future
	// Kind pairing that wants "combat as a secondary, layered-over-
	// another-task capability" doesn't need its own one-off exclusion
	// added to Environment.Step's combat-kill block the way
	// TrialSpawnerSearchRadius's own check originally was. Deliberately
	// additive, not a replacement: trial_spawner_clear[_ominous] keeps
	// relying on TrialSpawnerSearchRadius > 0 for this exact purpose
	// unchanged (Step's own check ORs the two together) rather than
	// requiring every existing caller to also start setting this field -
	// see Step's own comment at the combat-kill block for why. Default
	// false: a plain combat task's own one-kill contract is unaffected.
	CombatSecondary bool

	// TrialSpawnerSearchRadius, if > 0, tracks the nearest visible
	// minecraft:trial_spawner block's own trial_spawner_state blockstate
	// property (FindVisibleBlock, see refreshTrialSpawnerTarget) for the
	// wave-clearing task kind — docs/plans/28-trial-chamber-readiness.md
	// (local to mc-rsi-trainer, untracked), gap 1. Doesn't gate or
	// replace ActionCombat/CombatTargetMobType's own dispatch at all: a
	// trial spawner's own waves are cleared by ordinary combat against
	// whatever CombatTargetMobType that same episode already configures
	// — refreshCombatTarget already re-resolves the nearest visible
	// instance every single refresh (Reset and every Step), which is
	// exactly the "re-target nearest living hostile each refresh, not
	// sticky to one entity ID" loop the plan's own "Resolved design"
	// section calls for, with zero changes needed to combat's own
	// dispatch machinery. It DOES gate one side effect of a kill,
	// found live and fixed alongside this comment: combatKilledThisStep
	// pays combatRewardBonus per kill either way (every kill, not just
	// one), but only ENDS the episode (done=true, doneReason="combat")
	// when this field is <= 0 - a plain combat task's own one-kill
	// contract. With it set, a kill mid-encounter must NOT end the
	// episode (confirmed live: it did, unconditionally, before this
	// fix - every trial_spawner_clear episode terminated on its very
	// first kill, trial_spawner_state still "active," long before a
	// trial spawner's later waves could ever spawn let alone clear).
	// This field's own read-only signal (and reward.go's
	// trialSpawnerClearRewardBonus) is what actually ends the episode
	// instead, once trial_spawner_state reaches "cooldown" - the fight
	// succeeded, not merely "an entity died." <= 0 (the default) means
	// this Environment instance doesn't track one at all, and combat
	// keeps its original one-kill-ends-it behavior unchanged.
	TrialSpawnerSearchRadius int

	// SeedTrialOmenSeconds, if > 0, seeds minecraft:trial_omen onto the
	// bot for this many seconds every episode reset
	// (docs/plans/28-trial-chamber-readiness.md, local to mc-rsi-trainer
	// and untracked, gap 5) — the one genuinely new piece that section's
	// own "Resolved design" calls for: a nearby trial spawner turns
	// ominous only once it detects a player carrying this effect
	// (TrialSpawnerData.java's findPlayerWithOmen, source-confirmed),
	// which otherwise never happens in training (nothing else grants
	// it). Orthogonal to TrialSpawnerSearchRadius/CombatTargetMobType
	// above: it only controls whether the *encounter itself* is the
	// harder ominous variant, not how wave-clearing success is detected
	// or rewarded — both already work identically either way, since
	// trial_spawner_state's cooldown transition (this field's sibling
	// above) doesn't distinguish ominous from normal. <= 0 (the
	// default) means no episode-start seeding at all, so existing
	// trial_spawner_clear episodes that never set this are unaffected.
	SeedTrialOmenSeconds int

	// AvoidTargetMobType names the hostile mob type an avoid episode
	// tracks (docs/plans/27-stealth-avoidance-task-kind.md, local to
	// mc-rsi-trainer and untracked) - the kind's own mirror of
	// CombatTargetMobType, but singular and unaccompanied by include-
	// players/include-neutral flags: avoid targets one explicit mob type
	// per episode, not a ranked category of nearby entities the way
	// combat's own target selection works. Empty (the default) means no
	// avoid task. Danger geometry (safe radius, whether cover helps) is
	// looked up per mob type from avoidProfiles (avoid_profiles.go), not
	// configured here - an intrinsic property of the mob type, not
	// something a curriculum run should have to specify per episode.
	//
	// Unlike CombatTargetMobType/CombatSecondary above, there is
	// deliberately no "secondary, don't end the episode" suppression for
	// this field's own avoid_failure/avoid_success done-reasons -
	// docs/plans/31-cross-task-mob-reactivity.md (local to
	// mc-rsi-trainer, untracked) Part 3's resolved design: if this field
	// is ever set alongside another Kind's own fields (a "mixed"
	// episode), a hit from the tracked mob should still end the whole
	// episode regardless of that other task's own progress, the same as
	// it does for a plain avoid episode today. Reasoning: avoidProfiles'
	// FailureOnThreatState mechanism (29's gap 3) already treats a
	// Flee-classified mob's hit as near-lethal/one-shot-equivalent for
	// the mobs that matter most here (the Warden) - letting it end the
	// episode is the correct behavior, not a bug to route around the way
	// CombatSecondary had to for combat (where surviving a kill is
	// supposed to let a multi-wave encounter continue). Revisit only if
	// live testing shows mixed episodes getting cut short by trivial,
	// non-lethal Flee-classified encounters often enough to matter -
	// same "no code until a live run demonstrates it" posture 29's gap 5
	// already established.
	AvoidTargetMobType string

	// AvoidRadius bounds FindNearestVisibleEntityOfType's search when
	// locating the nearest visible AvoidTargetMobType instance (also the
	// radius SeedAvoidMob checks before summoning one). <= 0 defers to
	// DefaultConfig's own default. Separate from avoidProfiles'
	// per-mob-type SafeRadius: this is how far the environment looks for
	// the mob at all, not the distance Φ/failure treat as safe.
	AvoidRadius float64

	// AvoidSurviveSteps is the step budget a pure-survival avoid episode
	// (GoToTargetDisabled true alongside AvoidTargetMobType - see that
	// field's own doc comment) must survive without ever triggering
	// avoidFailurePenalty to succeed, earning avoidSurvivalBonus and
	// ending the episode (docs/plans/27-stealth-avoidance-task-kind.md's
	// "Resolved design" section, local to mc-rsi-trainer and untracked).
	// <= 0 disables this check entirely: the episode then runs until
	// failure or whatever else ends it (stuck timeout, disconnect, ...),
	// exactly like before this field existed. Ignored when GoToTargetDisabled
	// is false (the arrival-gated composed mode): success there is
	// reaching TargetOffset, same as a plain goto episode.
	AvoidSurviveSteps int

	// CreeperGunpowderActive, if true, enables
	// ActionKillCreeperForGunpowder — a complete, already-built encounter
	// (agent.KillCreeperForGunpowder) that fights the nearest creeper with
	// whatever melee weapon is already equipped and collects a gunpowder
	// drop if one appears, following MineTargetBlock's exact "environment
	// poses the task" pattern. Unlike CombatTargetMobType, there is no mob-
	// type field: the method itself is hardcoded to creepers by design
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 5). Empty/false
	// (the default) means no creeper-gunpowder task. Bot death is already
	// handled generically regardless of this field — same reasoning as
	// CombatTargetMobType's own doc comment.
	CreeperGunpowderActive bool

	// CreeperGunpowderRadius bounds FindNearestVisibleEntityOfType's
	// search for the nearest visible creeper (also the radius
	// SeedCreeperForGunpowder checks before summoning one). <= 0 defers to
	// DefaultConfig's own default — no existing chat-command default to
	// mirror (the real method's own search loop is unbounded, polling
	// until a creeper happens to be found), same reasoning as
	// RideSearchRadius's own doc comment.
	CreeperGunpowderRadius float64

	// SpearChargeTargetMobType, if set, is the entity type name this
	// episode's spear-charge task targets — enables
	// ActionSpearChargeWithApproach, following CombatTargetMobType's exact
	// "environment poses the task" pattern. Unlike CombatTargetMobType,
	// dispatch is at Environment's own already-resolved entity ID (mirrors
	// ActionMount's by-ID dispatch, not by-name — see ActionMine's own doc
	// comment on why): agent.SpearChargeAtWithApproach needs one specific
	// targetID, unlike RunCombat's own self-ranking loop. Empty (the
	// default) means no spear-charge task (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_III.md item 6). Bot death is already
	// handled generically regardless of this field — same reasoning as
	// CombatTargetMobType's own doc comment.
	SpearChargeTargetMobType string

	// SpearChargeRadius bounds both FindNearestVisibleEntityOfType's
	// search when locating the nearest visible SpearChargeTargetMobType
	// instance and the radius SeedSpearMob checks before summoning one.
	// <= 0 defers to DefaultConfig's own default — no existing
	// chat-command default to mirror, same reasoning as RideSearchRadius's
	// own doc comment.
	SpearChargeRadius float64

	// MaceSmashTargetMobType, if set, is the entity type name this
	// episode's mace-smash task targets — enables
	// ActionMaceSmashWithApproach, following SpearChargeTargetMobType's
	// exact "environment poses the task" pattern, same by-ID dispatch
	// reasoning (agent.MaceSmashAtWithApproach needs one specific
	// targetID too). Empty (the default) means no mace-smash task (docs/
	// plans/RL_ACTION_SPACE_EXPANSION_III.md item 7). Bot death is
	// already handled generically regardless of this field.
	MaceSmashTargetMobType string

	// MaceSmashRadius bounds both FindNearestVisibleEntityOfType's
	// search when locating the nearest visible MaceSmashTargetMobType
	// instance and the radius SeedMaceMob/SeedElevatedPlatform check
	// before summoning/building. <= 0 defers to DefaultConfig's own
	// default, same reasoning as SpearChargeRadius's own doc comment.
	MaceSmashRadius float64

	// FollowTargetPlayerName, if set, is the player name (not an entity
	// type/block to search for — agent.Follow's own target-selection only
	// resolves players by name, following/manager.go's Start(targetPlayerName
	// string)) this episode's following task targets — enables
	// ActionFollow/ActionStopFollow, following MineTargetBlock's exact
	// "environment poses the task" pattern. Empty (the default) means no
	// following task.
	//
	// Real precondition, not solvable by this package: a second real
	// connected player (or bot) with this name must already be in the
	// session. There is no RCON way to seed "another player exists" — see
	// docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 4 for the full
	// reasoning and why this isn't worked around.
	FollowTargetPlayerName string

	// EquipTargetItem, if set, is the item name (e.g. "minecraft:elytra")
	// this episode's equip task wants held (a tool/weapon) or worn (armor/
	// elytra) — enables ActionEquip and ActionUseItem, following
	// MineTargetBlock's exact "environment poses the task" pattern
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 1). Empty (the
	// default) means this Environment instance doesn't pose an equip task:
	// both actions become safe no-ops, the same way ActionMine/ActionCraft
	// already do for an unconfigured instance — see action.go's
	// resolveDispatch. ActionUseItem is gated on this field too, not given
	// its own independent enable flag: using an item only makes sense once
	// something is equipped to use, so this one field poses both halves of
	// the task (see that plan document's own note on why ActionUseItem gets
	// no standalone reward component).
	EquipTargetItem string

	// UseItemOffhand selects which hand ActionUseItem sends "useItem" for
	// — true dispatches "useitem offhand", false (the default) dispatches
	// "useitem" (main hand). Ignored if EquipTargetItem is empty.
	UseItemOffhand bool

	// Seeder, if set, is called once per Reset to prepare the world for
	// this episode's configured task(s) — see EpisodeSeeder's doc comment
	// (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 4) for exactly what this
	// does and doesn't cover. nil (the default) leaves Reset's existing
	// behavior unchanged. Requires the Environment's agent to also satisfy
	// SeedAgent — Reset returns an error if Seeder is set but it doesn't.
	Seeder EpisodeSeeder

	// NoWorldEdits, if true, makes the environment never edit the world or
	// the bot's inventory: for running a policy on a server it doesn't
	// own (no RCON, or RCON it must not use). Reset then skips the
	// previous episode's cleanup (restoring mined blocks, removing
	// far-seeded blocks, clearing chain drops, removing the ridden
	// vehicle or avoid mob), which on someone else's world would put back
	// ore the bot legitimately mined or kill a mob that isn't the
	// trainer's. Each episode starts wherever the bot stands.
	//
	// validate rejects it alongside anything that edits the world at
	// Reset (Seeder, ResetOrigin, CloneAreaFrom, ClearAreaRadius,
	// SubgoalSeedSelector, SubgoalGapFill), and Reset rejects an episode
	// whose TaskSelector override sets a ResetOrigin, so a contradiction
	// fails loudly instead of being half-applied.
	NoWorldEdits bool

	// ResetOrigin, if set, is where Environment.Reset teleports the bot
	// (via RCON — see ResetAgent) before capturing this episode's
	// origin/target, replacing TargetOffset's own doc comment's "wherever
	// Reset found the bot" workaround with an actual reset. nil (the
	// default) leaves that workaround in place, unchanged, for callers
	// without RCON wired up (e.g. unit tests, or a chat-command-driven
	// session). Requires the Environment's agent to also satisfy
	// ResetAgent — Reset returns an error if ResetOrigin is set but it
	// doesn't.
	//
	// Found necessary, not merely nice-to-have: without a real teleport, a
	// policy that converges on a non-progressing action has no way to
	// escape that spot across episode boundaries either — every Reset
	// just re-poses the same relative target from the same stuck
	// position, so the observation the policy sees never changes and
	// neither does its behavior. Traced live to a REINFORCE gradient
	// collapse (a collaborative debugging session with cRL-go, 2026-09-08)
	// — StuckTimeout below addresses the within-episode half of that,
	// this field addresses the across-episode half.
	ResetOrigin *[3]float64

	// StuckTimeout, if > 0, ends the current episode (Step returns
	// Done=true) once this many consecutive Steps have produced a
	// bit-for-bit identical observation vector to the previous Step's — a
	// generic, task-agnostic "no progress of any kind is happening"
	// signal (position, health/food, mine/craft state all unchanged).
	// Found necessary by the same debugging session ResetOrigin's doc
	// comment references: without this, a stalled policy could run an
	// entire episode producing a batch of identical (observation, action,
	// advantage) triples whose REINFORCE gradient contributions cancel to
	// the float32 noise floor. 0 (the default) disables the check,
	// matching the previous unbounded (episode_len-only) behavior.
	StuckTimeout int

	// MaxConsecutiveStepTimeouts, if > 0, ends the current episode once that
	// many dispatched Steps in a row either hit StepTimeout without their
	// action resolving, or had their action resolve with its own failure
	// (e.g. a pathfinding error) - see consecutiveStepTimeouts' own doc
	// comment for why a fast, repeated failure counts the same as a slow
	// one, not a separate budget: found live, 2026-11-07, a goto
	// dispatched to a genuinely unreachable target resolved instantly,
	// failing every single time, forever, and the original "only a real
	// timeout counts" version of this field had no way to ever catch that.
	// StuckTimeout can't catch a wedged bot whose position jitters by float
	// noise each step either (found live: a bot straddling the edge of a
	// slot it could never descend into, re-dispatching a craft that timed
	// out every step), so its episode ran the whole step budget - about 17
	// minutes at a 10s StepTimeout - while every other environment waited on
	// it at the epoch barrier. A step whose action resolves without error
	// resets the count; steps that dispatch nothing leave it unchanged. 0
	// (the default) disables the check.
	MaxConsecutiveStepTimeouts int

	// ClearAreaRadius, if > 0 (and ResetOrigin is set and the agent is an
	// AreaClearer), makes each Reset fill with air the box extending this
	// many blocks either side of ResetOrigin in X and Z, from ResetOrigin's
	// own Y (the bot's feet level, i.e. the first cell above the ground) up
	// ClearAreaHeight further blocks - leaving the ground itself untouched.
	// For flat training worlds; in real terrain it would delete trees and
	// hills. Keep (2r+1)^2 * (height+1) under 32,768 (vanilla's fill limit).
	// 0 (the default) disables it. Ignored if CloneAreaFrom is also set -
	// see its own doc comment for why that's the better choice when it's
	// available at all.
	ClearAreaRadius int
	// ClearAreaHeight is how many blocks above ResetOrigin's Y to clear;
	// 4 if left 0 while ClearAreaRadius is set.
	ClearAreaHeight int

	// CloneAreaFrom, if set (and ResetOrigin is set and the agent is an
	// AreaCloner), replaces ClearAreaRadius's "fill air above a boundary
	// computed from ResetOrigin" with "clone a known-good template region
	// onto this episode's working area" each Reset: a pristine reference
	// patch - ground layers and the air space above them - copied as one
	// rigid unit. This heals ground damage the same pass that clears
	// leftover placed-block debris, and - the actual point of it over
	// ClearAreaRadius - never computes a destroy/preserve boundary from a
	// live, possibly-imprecise position reading: CloneAreaFrom's own Y is
	// used for the destination too, unconditionally, never ResetOrigin's.
	// Found worth building live 2026-10-04: ClearAreaRadius's origin-Y
	// floor rounding (since fixed - see clearArea's history) ate through
	// an entire 3-block soil layer down to bedrock on two of ten bots over
	// several days; cloning removes that whole hazard class rather than
	// making one instance of it less likely.
	//
	// Same flat-world precondition ClearAreaRadius already documents,
	// stated more precisely here because this field's correctness depends
	// on it directly: every working area this episode's ResetOrigin could
	// ever land in must share CloneAreaFrom's own ground height exactly.
	// CloneAreaFrom's own X/Z must be a location no ResetOrigin (now or
	// after -parallel-envs scales up) will ever land a working area on or
	// near - e.g., mc-rsi-trainer's shared-server working areas
	// (pkg/parallelenv.WorkingAreaOffset) only ever move along X, so
	// anywhere on the Z axis is guaranteed untouched regardless of how
	// many environments get added later.
	CloneAreaFrom *[3]float64
	// CloneAreaRadius is CloneAreaFrom's half-width/depth in blocks (both
	// the source template and every destination working area use the same
	// radius); 0 (the default) falls back to ClearAreaRadius if that's
	// set, otherwise disables cloning.
	CloneAreaRadius int
	// CloneAreaHeight is how many blocks above CloneAreaFrom's own Y to
	// include - the air-clearing portion, same role as ClearAreaHeight; 4
	// if left 0 while CloneAreaFrom is set.
	CloneAreaHeight int
	// CloneAreaDepth is how many blocks below CloneAreaFrom's own Y to
	// include - the ground-healing portion ClearAreaRadius never had; 3
	// if left 0 while CloneAreaFrom is set (this run's own soil depth -
	// stop short of bedrock, which never changes so never needs healing).
	CloneAreaDepth int
	// CloneAreaJitter, if > 0, adds a uniform-random offset in
	// [-CloneAreaJitter, +CloneAreaJitter] to CloneAreaFrom's own X and Z
	// independently, drawn fresh every Reset from the same per-Environment
	// RNG Config.Jitter already uses (seeded from JitterSeed) - not a
	// separate source, so a run's existing reproducibility story covers
	// this too. 0 (the default) disables it, leaving CloneAreaFrom's X/Z
	// exactly as configured - unchanged existing behavior.
	//
	// Added 2026-11-07 (docs/plans/21-buried-mining-success.md):
	// Config.Jitter already exists because a fixed ResetOrigin/
	// TargetOffset pair, once a policy converges, replays the exact same
	// trajectory every episode (see Jitter's own doc comment) - but Jitter
	// only moves *where* the destination working area is placed, never
	// *which part* of the template gets cloned there. A clone preserves
	// relative block positions exactly, so the seeded ore's position
	// relative to the destination - and therefore relative to the bot's
	// own spawn - stays identical every single episode regardless of
	// Jitter, even though the absolute world coordinates move around.
	// Found live: an agent spectated mid-training mined the exact same
	// pattern in the exact same relative spot every single episode, a
	// strong sign of a memorized trajectory rather than genuinely
	// perception-driven search. CloneAreaJitter closes that gap by varying
	// which window of a larger, uniformly-seeded source template gets
	// cloned, not just where the clone lands.
	//
	// The caller is responsible for seeding ore densely enough across
	// CloneAreaRadius+CloneAreaJitter (not just CloneAreaRadius) that any
	// jittered window still has a solvable layout - this field only picks
	// where to clone *from*, it doesn't seed anything itself.
	CloneAreaJitter int
	// CloneAreaEvery sets how often Reset re-clones the working area from
	// CloneAreaFrom. 0 or 1 (the default): every Reset, unchanged
	// behavior. N > 1: every Nth Reset, starting with the first; the
	// Resets in between only put back what the previous episode changed -
	// the blocks it mined (BlockRestorer), the terrain its seeds
	// overwrote (SeedJournal) and the blocks seeded or placed on top of
	// the ground - which costs a few /setblock commands instead of a
	// clone of the whole working area. Negative: only the first Reset
	// clones. A clone that doesn't happen (its pre-paste lift failed) is
	// retried at the next Reset. Resets with TaskOverride.SkipAreaReset
	// don't count. The trade-off: between clones a bot sees the same
	// ore layout in its working area, since CloneAreaJitter only varies
	// it when a clone happens.
	CloneAreaEvery int

	// MemoryResetClearRadius, if > 0, makes each Reset (for an episode
	// where mineTargetMemoryEnabled() is true) invalidate every sighting
	// the agent's persistent world-memory store has recorded within this
	// many blocks of the episode's own working-area center, before this
	// episode's clone-area reshuffle. CloneAreaJitter's own doc comment
	// explains why a clone reshuffles which ore ends up at each
	// coordinate every episode even though the destination itself doesn't
	// move — but the world-memory store is explicitly never reset per
	// episode (memorystore's own package doc), so without this, a
	// sighting recorded last episode just sits there, now describing
	// whatever got cloned in THIS episode's completely different window,
	// not what's actually there. Requires the live agent to implement
	// MemoryEditAgent (memory_reset.go); silently skipped if it doesn't.
	// 0 (the default) disables this — unchanged existing behavior.
	//
	// Found live, 2026-11-24: mine_buried's success rate collapsed from
	// 92.8% to 2.0% within hours of widening CloneAreaRadius/the
	// seed-template's ore count (same episode-to-episode density,
	// confirmed by simulation) — spectating live agents showed them
	// standing still, chat flooding with ActionMineRemembered's "I don't
	// remember seeing X anywhere." A wider jittered reshuffle plausibly
	// made stale cross-episode memories (previously "close enough" under
	// the old, narrower reshuffle) actively wrong often enough to matter.
	MemoryResetClearRadius int

	// MemorySeedAccurateProb and MemorySeedInaccurateProb together drive a
	// random three-way split, redrawn fresh every Reset (for an episode
	// where mineTargetMemoryEnabled() is true), for whether this episode
	// starts with a seeded MineTargetBlock sighting already sitting in the
	// agent's memory store:
	//
	//   - MemorySeedAccurateProb of the time: a real, freshly-verified
	//     position (found by sampling the clone footprint for an actual
	//     MineTargetBlock instance — see findRealMineTargetPosition;
	//     silently skipped if none is found in the sample).
	//   - MemorySeedInaccurateProb of the time: a *wrong* position near
	//     that real one, offset by MemorySeedInaccurateOffset blocks along
	//     one randomly-chosen axis — deliberately plausible-but-false, so
	//     the policy can't learn to trust every memory blindly either.
	//   - The remaining probability (1 minus both, clamped at 0): no seed
	//     at all, leaving the episode exactly as an unseeded Reset already
	//     is today.
	//
	// Exists alongside MemoryResetClearRadius, not instead of it: clearing
	// alone doesn't help a policy that's never once had a genuinely useful
	// memory to act on in the first place (see that field's own "found
	// live" note — the collapse observed live was agents with *nothing*
	// remembered, not agents acting on stale memories) — there's no
	// experience to learn "use memory when it's there, don't trust it
	// blindly otherwise" from unless some episodes actually hand it both
	// a real hit and a false one to tell apart. Both 0 (the default)
	// disables this entirely. Requires MemoryEditAgent, same as
	// MemoryResetClearRadius.
	MemorySeedAccurateProb   float64
	MemorySeedInaccurateProb float64
	// MemorySeedInaccurateOffset is how far, in blocks, the seeded
	// sighting in MemorySeedInaccurateProb's case is moved from the real
	// position it was based on, along one randomly-chosen axis in a
	// randomly-chosen direction. <= 0 while MemorySeedInaccurateProb > 0
	// falls back to 8.
	MemorySeedInaccurateOffset int

	// TimePenalty is the reward subtracted every step, independent of outcome
	// (see reward.go's timePenalty for what it's for). 0 means the built-in
	// default, 0.01. The default is too small to matter next to a +10 success
	// bonus: a policy that wastes ten steps loses 0.1, so nothing pushes it
	// to be efficient (found live: 38-70% of all steps were the Wait action,
	// and mine_far episodes took ~10.7 steps where ~3 suffice). Must not be
	// negative.
	TimePenalty float32

	// BuriedDigBonus is the reward paid per confirmed block break during a
	// buried-target search (mine_buried, and chain_mine's mining stage). 0
	// means the built-in default, 1.5 (reward.go's digProgressBonus). Must
	// not be negative.
	BuriedDigBonus float32
	// BuriedDigBonusCap is the most blocks per episode BuriedDigBonus is
	// paid for; breaks past it earn nothing, so further digging only costs
	// TimePenalty. 0 means no cap. Found live (mc-rsi-trainer, 2026-12-30):
	// uncapped, 200 steps of digging without ever mining the target earned
	// ~250 against ~150 for a success, and one bot ran out the clock on a
	// fifth of its mine_buried episodes. Must not be negative.
	BuriedDigBonusCap int
	// BuriedMineSuccessBonus replaces the mine bonus (reward.go's
	// mineRewardBonus, or mineRememberedRewardBonus via
	// ActionMineRemembered) when a MineTargetBuried episode mines its
	// target. 0 means the built-in default, 10. Ordinary mine and chain_mine
	// episodes keep the built-in bonus. Must not be negative.
	BuriedMineSuccessBonus float32

	// NormalizeObservation scales every observation feature to roughly
	// [-1, 1] (see NormalizedObservation), instead of handing the policy raw
	// blocks and degrees. A network fed raw values (yaw up to +-180, distances
	// of tens of blocks) against ~0.1-magnitude weights saturates its first
	// layer immediately, which with a learning rate that isn't tiny kills the
	// ReLU units outright - one such run had every second-layer unit dead after
	// two generations and never learned again. Off by default so a policy
	// trained on the raw layout keeps working; a checkpoint trained with it on
	// must be run with it on.
	NormalizeObservation bool

	// ChainStage, if non-zero, makes this a multi-step crafting-chain
	// episode (chain.go): 1 gather a log, 2 ... craft planks and a table,
	// 3 ... place the table, 4 ... craft CraftTargetItem (a chainGoals item)
	// at the placed table, 5 (ChainMine) ... then find and mine
	// ChainMineTargetBlock. Enables ActionPlace, makes ActionCraft craft the
	// next missing link toward the stage's goal instead of CraftTargetItem
	// directly, replaces the mine and craft bonuses with milestone rewards,
	// and adds the inventory-count features to the observation. Needs
	// MineTargetBlock (the tree's log), SeedAtGoal and a Seeder whose agent
	// implements ChainSeedAgent and FarSeedAgent (the tree is seeded out of
	// sight, and the inventory and stray drops cleared each episode).
	ChainStage int

	// ChainMineTargetBlock, meaningful only at ChainStage ChainMine, is the
	// block name (e.g. "minecraft:coal_ore") the chain switches to tracking
	// once its goal item (a pickaxe) is actually crafted — see
	// Environment.mineTargetBlockInUse. Kept separate from MineTargetBlock,
	// which the gather stage keeps using for the tree's log throughout, so
	// a chain_buried_mining episode's two mine targets (log, then buried
	// block) don't collide (docs/plans/14-buried-block-mining-and-memory-map.md,
	// mc-rsi-trainer).
	ChainMineTargetBlock string

	// CollectDrops makes mining also collect the drop it produced, and -
	// this is the stricter half, added once a mine task's own "success"
	// turned out to mean only "the block broke," not "the bot has it":
	// found live on mine_buried, 2026-11-04, roughly half the time -
	// requires that collection to have actually happened before Step
	// credits mineRewardBonus/doneReason="mine" (or, for chain_mine,
	// advances past its ore-mining milestone). A mining task that broke its
	// target but never kept the drop hasn't gathered anything; this is the
	// flag a task sets to mean that, not the default - a task that only
	// cares about the block being gone (no inventory consequence at all)
	// leaves this false and keeps today's instant-on-break behavior.
	//
	// Triggered off mined itself (world state: the target's block state
	// actually changed this step), not off which action was dispatched -
	// a goto step that mines through blocks along its own path drops items
	// exactly as a dedicated mine step does, and both need collecting
	// equally; gating on the dispatched action name alone silently skipped
	// collection whenever the break happened mid-goto, which is exactly how
	// the live gap above went unnoticed.
	//
	// Breaking a block leaves an item entity on the ground that the bot
	// only auto-collects if it happens to be within about a block of where
	// it lands (drops land up to a block and a half away, and cannot be
	// collected for half a second of server time); collectDrops instead
	// walks to within pickup range and waits, so a task whose next step
	// needs the mined item - crafting planks from a log - no longer fails
	// at random either. If that walk-and-wait still can't collect anything
	// (unreachable, or times out) the step simply doesn't credit success -
	// nothing else is owed back, and (since the target block is already
	// gone) there's no later step this could retry on.
	// Needs an agent implementing models.ItemCollector; without one it is a
	// no-op (collected always 0, so a caller that sets this on an agent
	// without that capability will never see mine/minedBuried succeed -
	// leave it false for such an agent).
	CollectDrops bool

	// SeedAtGoal is Config's copy of TaskOverride.SeedAtGoal (set per
	// episode by Config.TaskSelector; may also be set statically).
	SeedAtGoal bool

	// Jitter adds a uniform-random offset in [-Jitter[i], +Jitter[i]] to
	// axis i of both ResetOrigin (if set) and TargetOffset, drawn fresh
	// every Reset — see JitterSeed for the source. [3]float64{} (the
	// default) disables jitter entirely: every axis stays exactly as
	// configured, matching pre-Jitter behavior bit-for-bit.
	//
	// Found necessary, not merely nice-to-have, by the same debugging
	// session ResetOrigin/StuckTimeout's own doc comments reference: fixing
	// the across-episode "stuck forever" bug (ResetOrigin) and the
	// within-episode one (StuckTimeout) turned out not to be sufficient for
	// a policy to actually learn anything. A fixed ResetOrigin/TargetOffset
	// pair, once the policy converges toward a single dominant action, has
	// every episode replay the *exact* same trajectory — still an
	// exact-repeat, gradient-cancelling batch every epoch, just now bounded
	// instead of unbounded. Jitter closes that gap: even a fully
	// deterministic policy now sees a genuinely different (origin, target)
	// pair, and therefore a genuinely different observation, every episode
	// — confirmed live: without Jitter, GradientNorm stayed pinned at the
	// float32 noise floor for 1999 of 2000 epochs even with ResetOrigin and
	// StuckTimeout both configured.
	Jitter [3]float64

	// JitterSeed seeds Jitter's random source (one per Environment,
	// created in New). Zero is a perfectly valid, deterministic seed
	// (matches math/rand.NewSource(0)) — not a sentinel for "disabled";
	// Jitter's own zero value ([3]float64{}) is what disables jitter, not
	// this field. A fixed JitterSeed makes a training run's episode
	// starting conditions reproducible run to run, the same way
	// cRL-go/crlconfig's own Train.Seed does for the policy side.
	JitterSeed int64

	// GoToTargetDisabled, if true, makes ActionGoToTarget illegal this
	// episode (Environment.actionLegal, ActionMask, resolveDispatch),
	// mirroring how an empty MineTargetBlock/CraftTargetItem already makes
	// ActionMine/ActionCraft illegal. Unlike those two, ActionGoToTarget has
	// no natural "unset" representation on TargetOffset itself — TargetOffset's
	// own doc comment already establishes that its zero value ([3]float64{})
	// is a legitimate, intentional configuration ("the target is the bot's
	// own Reset position"), not a sentinel for "no goto task" — so this
	// needed its own explicit field rather than overloading TargetOffset.
	// Named so its zero value (false) preserves today's behavior exactly:
	// every existing caller that never sets this field keeps
	// ActionGoToTarget unconditionally legal, unchanged. See TaskSelector
	// below for the mechanism that actually sets this per episode.
	GoToTargetDisabled bool

	// ArriveSneaking, if true, makes ActionGoToTarget dispatch
	// "movetoandsneakquiet" instead of "movetoquiet" — the bot ends the
	// movement sneaking at the destination, instead of standing normally.
	// Purely a dispatch-time choice: arrival detection itself (Step's own
	// distance-based check) is unaffected either way, so there's no
	// separate reward for this (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
	// item 3). False (the default) preserves today's behavior exactly.
	ArriveSneaking bool

	// SubgoalControlled, if true, suppresses the episode-ending side
	// effect of goto/mine (and mine_buried/mine_far, which share the same
	// "mined" block - see Environment.Step)/craft/chain_mine's own
	// completion - the same generalized-suppression shape
	// Config.CombatSecondary already established for combat
	// (docs/plans/31-cross-task-mob-reactivity.md Part 2, local to
	// mc-rsi-trainer, untracked), extended here to the task Kinds
	// docs/plans/37-hierarchical-rl-task-autonomy.md's meta-controller
	// needs to be able to complete without ending the whole episode - see
	// that plan for why: a meta-controller choosing which Kind is active
	// every few steps needs "this Kind just succeeded" to be survivable,
	// not terminal, so it can pick the next one instead. Reward still
	// pays exactly as it does today; only the episode-ending side effect
	// is suppressed; the success is reported through
	// Environment.SubgoalTermination instead, once per activation.
	// Callers start each new activation mid-episode with
	// Environment.BeginSubgoalActivation (subgoal_activation.go), which
	// applies the task and sets up its target and state, since Reset
	// itself only ever runs once per episode. Default false: every existing
	// Kind's own one-success-ends-the-episode contract is unaffected.
	SubgoalControlled bool

	// SubgoalSeedSelector, if set, is called once per Reset (after
	// TaskSelector, with the same episode index and rng) and returns one
	// TaskOverride per task a subgoal meta-controller might activate
	// mid-episode. For each one that seeds world features at its goal
	// (SeedAtGoal on a composite goto task - e.g. chain_mine's tree), Reset
	// resolves a goto target for it from the reset position and seeds it
	// there, whatever task TaskSelector drew as the base task. A later
	// Environment.BeginSubgoalActivation for a matching task (same
	// ChainStage/MineTargetBlock/ChainMineTargetBlock/CraftTargetItem) then
	// targets those features instead of drawing a fresh target with
	// nothing there. A task matching the base task is skipped (the base
	// task's own seeding already covers it). docs/plans/
	// 37-hierarchical-rl-task-autonomy.md (mc-rsi-trainer, untracked),
	// addendum change M4. Nil (the default) seeds nothing extra.
	SubgoalSeedSelector func(episode int, rng *rand.Rand) []TaskOverride

	// SubgoalGapFill turns on the activation-time gap detector (docs/plans/
	// 37-hierarchical-rl-task-autonomy.md, option (iv)): every
	// BeginSubgoalActivation checks what the new task needs right now
	// (its mine tool, a visible mine target, a placed crafting table, its
	// craft ingredients) and fills the gaps SubgoalProducible says no
	// subgoal can produce. A placed crafting table is always filled. Every
	// fill is additive - nothing the bot gathered is removed. Off (the
	// default) leaves activations exactly as before.
	SubgoalGapFill bool

	// SubgoalProducible reports whether some task in the active subgoal set
	// can produce item (by crafting, mining, or gathering it), so the gap
	// detector must leave acquiring it to the policy. Nil means nothing is
	// producible: every detected gap is filled.
	SubgoalProducible func(item string) bool

	// TaskSelector, if set, is called once per Reset (after any
	// Config.ResetOrigin teleport, before this episode's target/jitter is
	// computed) to choose which task(s) are active this specific episode,
	// promoting docs/plans/RL_TRAINING_LOOP_PLAN.md's live-verified
	// newAlternatingMineOrCraftSeeder proof-of-concept
	// (../mc-rsi-trainer/docs/plans/01-curriculum-generator.md item 4) into
	// a reusable capability: its TaskOverride return value's five fields
	// (GoToTargetDisabled, TargetOffset, MineTargetBlock, MineSearchRadius,
	// CraftTargetItem) overwrite this Config's own same-named fields for the
	// rest of that episode — every other field (ArrivalThreshold,
	// StepTimeout, Seeder, ResetOrigin, StuckTimeout, Jitter, JitterSeed,
	// TaskSelector itself) is untouched, so a TaskSelector only has to
	// describe what varies, not repeat every mechanics field it doesn't
	// care about. nil (the default) leaves Reset's existing static-Config
	// behavior completely unchanged — see Environment.Reset.
	//
	// Deliberately mutates this Environment's own Config in place at Reset
	// rather than computing a separate "effective" config alongside it: the
	// original static values passed to New are not meant to be recovered
	// once a TaskSelector starts choosing per-episode — the whole point is
	// that it fully owns task selection from that point on — and every
	// other read site in this package already reads Config's task fields
	// directly (e.g. Environment.actionLegal, refreshMineTarget), so this
	// way nothing else needed to change to pick up per-episode overrides.
	TaskSelector TaskSelector
}

// TaskSelector chooses which task(s) are active for one episode. episode
// is the 0-indexed count of Reset calls made against this Environment so
// far (0 for the very first episode); rng is this Environment's own
// jitter random source (Config.JitterSeed), shared rather than given a
// separate seed so a fixed JitterSeed still makes an entire run's episode
// conditions — task selection included — reproducible end to end. See
// Config.TaskSelector's own doc comment for exactly how the returned
// TaskOverride is applied.
type TaskSelector func(episode int, rng *rand.Rand) TaskOverride

// TaskOverride is TaskSelector's return value: the subset of Config that
// can vary per episode. Leaving a field at its zero value disables that
// task for the episode — GoToTargetDisabled: false is the one exception,
// since false already means "not disabled" (see its own doc comment on
// Config); a TaskSelector that wants GoToTarget active this episode must
// set TargetOffset to a real value AND leave GoToTargetDisabled false,
// exactly mirroring how MineTargetBlock/CraftTargetItem must be
// explicitly non-empty to enable their tasks.
type TaskOverride struct {
	// CollectDrops is Config.CollectDrops for this episode.
	CollectDrops bool

	// ChainStage is Config.ChainStage for this episode.
	ChainStage int

	// ChainMineTargetBlock is Config.ChainMineTargetBlock for this episode.
	ChainMineTargetBlock string

	// SeedAtGoal, for a composite episode (goto active alongside mine or
	// craft), places the mine block or crafting table next to the goto
	// target instead of beside the bot, so the bot has to travel to find
	// it. Ignored unless the goto task and a mine or craft task are both
	// active. See Environment.seedFarTargets.
	SeedAtGoal bool

	GoToTargetDisabled bool
	// ArriveSneaking is Config.ArriveSneaking for this episode.
	ArriveSneaking               bool
	TargetOffset                 [3]float64
	MineTargetBlock              string
	MineSearchRadius             int
	MineRequiredTool             string
	MineRequiredToolEnchantments map[string]int
	MineTargetBuried             bool
	// MineBuriedExploreDepth is Config.MineBuriedExploreDepth for this episode.
	MineBuriedExploreDepth int
	// MineBuriedExploreRadius is Config.MineBuriedExploreRadius for this episode.
	MineBuriedExploreRadius int
	// UseMineTargetMemory is Config.UseMineTargetMemory for this episode.
	UseMineTargetMemory     bool
	SleepSearchRadius       int
	PortalSearchRadius      int
	LightPortalSearchRadius int
	// UnlockVaultSearchRadius is Config.UnlockVaultSearchRadius for this episode.
	UnlockVaultSearchRadius int
	CraftTargetItem         string
	CraftSearchRadius       int
	// CraftGoalCount is Config.CraftGoalCount for this episode.
	CraftGoalCount int

	// EquipTargetItem is Config.EquipTargetItem for this episode.
	EquipTargetItem string

	// PickupTargetItem is Config.PickupTargetItem for this episode.
	PickupTargetItem string
	// PickupSearchRadius is Config.PickupSearchRadius for this episode.
	PickupSearchRadius int
	// PickupAnyItem is Config.PickupAnyItem for this episode.
	PickupAnyItem bool

	// PlaceTargetItem is Config.PlaceTargetItem for this episode.
	PlaceTargetItem string

	// PillarUpTargetItem is Config.PillarUpTargetItem for this episode.
	PillarUpTargetItem string

	// FlyTargetOffset is Config.FlyTargetOffset for this episode.
	FlyTargetOffset [3]float64
	// FlyTargetActive is Config.FlyTargetActive for this episode.
	FlyTargetActive bool
	// FlyArrivalRadius is Config.FlyArrivalRadius for this episode.
	FlyArrivalRadius float64

	// RideVehicleType is Config.RideVehicleType for this episode.
	RideVehicleType string
	// RideSearchRadius is Config.RideSearchRadius for this episode.
	RideSearchRadius int

	// CombatTargetMobType is Config.CombatTargetMobType for this episode.
	CombatTargetMobType string
	// CombatRadius is Config.CombatRadius for this episode.
	CombatRadius float64
	// CombatIncludePlayers is Config.CombatIncludePlayers for this episode.
	CombatIncludePlayers bool
	// CombatIncludeNeutral is Config.CombatIncludeNeutral for this episode.
	CombatIncludeNeutral bool
	// CombatSecondary is Config.CombatSecondary for this episode.
	CombatSecondary bool
	// SubgoalControlled is Config.SubgoalControlled for this episode.
	SubgoalControlled bool

	// EpisodeGoal marks a BeginSubgoalActivation override as the episode
	// goal itself (Environment.GoalOverride): the activation reuses
	// Reset's target, its success ends the episode, and its rewards count
	// toward TaskReward. See episode_goal.go. Ignored by Reset and
	// ApplyTaskOverride.
	EpisodeGoal bool

	// TrialSpawnerSearchRadius is Config.TrialSpawnerSearchRadius for
	// this episode.
	TrialSpawnerSearchRadius int
	// SeedTrialOmenSeconds is Config.SeedTrialOmenSeconds for this episode.
	SeedTrialOmenSeconds int

	// AvoidTargetMobType is Config.AvoidTargetMobType for this episode.
	AvoidTargetMobType string
	// AvoidRadius is Config.AvoidRadius for this episode.
	AvoidRadius float64
	// AvoidSurviveSteps is Config.AvoidSurviveSteps for this episode.
	AvoidSurviveSteps int

	// CreeperGunpowderActive is Config.CreeperGunpowderActive for this
	// episode.
	CreeperGunpowderActive bool
	// CreeperGunpowderRadius is Config.CreeperGunpowderRadius for this
	// episode.
	CreeperGunpowderRadius float64

	// SpearChargeTargetMobType is Config.SpearChargeTargetMobType for this
	// episode.
	SpearChargeTargetMobType string
	// SpearChargeRadius is Config.SpearChargeRadius for this episode.
	SpearChargeRadius float64

	// MaceSmashTargetMobType is Config.MaceSmashTargetMobType for this
	// episode.
	MaceSmashTargetMobType string
	// MaceSmashRadius is Config.MaceSmashRadius for this episode.
	MaceSmashRadius float64

	// FollowTargetPlayerName is Config.FollowTargetPlayerName for this
	// episode.
	FollowTargetPlayerName string

	// ResetOrigin is Config.ResetOrigin for this episode. nil means "use
	// Config's own base ResetOrigin" (every other field's zero value
	// already means "this task is inactive," but Config.ResetOrigin can
	// be legitimately unset too, so nil here can't double as "disable
	// it" - it means "no override, defer to Config" instead). Setting
	// this never mutates Config.ResetOrigin itself, only this one
	// episode's effective teleport target - a later episode whose
	// override leaves it nil still falls back to the bot's own normal
	// working area, not whatever the last override happened to set.
	// Exists for a TaskSelector that needs a *different* reset
	// destination for specific tasks within an otherwise shared-working-
	// area curriculum (e.g. a pool of real, generated structures a
	// subset of task kinds should visit) - see resetAttempt's own doc
	// comment for exactly where this is read.
	ResetOrigin *[3]float64

	// SkipAreaReset, if true, skips this episode's cloneArea/clearArea
	// call entirely - resetAttempt's own per-episode, non-sticky
	// override, the same shape as ResetOrigin above (false here never
	// disables Config.CloneAreaFrom/ClearAreaRadius for any OTHER
	// episode; a later episode whose override leaves this false runs
	// its clone/clear exactly as if this field didn't exist). Exists for
	// the same ResetOrigin override above: when a task's ResetOrigin
	// points somewhere that is NOT the normal clone-area-from working
	// area - a pool of real, generated structures elsewhere in the
	// world, say - cloneArea would paste the ore template straight onto
	// that structure, clearArea would fill-air over it. Neither should
	// ever run for that one episode; every other episode (ResetOrigin
	// left nil, or pointed back at the normal working area) is
	// unaffected and clones/clears exactly as before. false (the
	// default) preserves today's behavior unchanged for every caller
	// that never sets it.
	SkipAreaReset bool

	// SkipResetJitter, if true, skips resetAttempt's own
	// Config.Jitter[axis] random offset for this episode's ResetOrigin
	// teleport (own or overridden above) entirely - the same per-
	// episode, non-sticky shape as SkipAreaReset above. Exists for the
	// same ResetOrigin-override use case: Config.Jitter (set to a small
	// nonzero default by -auto-reset-origin) is meant to vary a generic
	// open working area so a policy can't memorize one fixed spawn
	// point, but a ResetOrigin override pointing at a specific, already-
	// precisely-computed destination - e.g. the one walkable tile next
	// to a real generated structure's own fixture, surrounded by solid
	// terrain on every other side - has no tolerance for that offset at
	// all: jitter can walk the teleport straight into the surrounding
	// terrain and suffocate the bot before the episode ever starts.
	// Found exactly this way live, 2026-12-14: a vaultApproachPos fix
	// (mc-rsi-trainer) correctly computed a single open approach tile,
	// but -auto-reset-origin's own default ±2-block Jitter still
	// perturbed the teleport off that tile often enough to keep causing
	// "suffocated in a wall" deaths. false (the default) preserves
	// today's behavior unchanged for every caller that never sets it;
	// every other episode (this field left false) still jitters exactly
	// as before.
	SkipResetJitter bool
}

// DefaultConfig returns reasonable production defaults; TargetOffset must
// still be set by the caller (there's no sensible default for "how far
// away should the goal be"). MineTargetBlock is left empty — set it
// explicitly to opt an Environment instance into posing a mining task.
func DefaultConfig() Config {
	return Config{
		ArrivalThreshold: 1.5,
		// Raised 10s->15s, 2026-12-17: craftConfirmTimeout/mineConfirmTimeout/
		// placeVerifyWait/seedSyncTimeout (agent/craft.go, agent/actions.go,
		// agent/place_block.go, agent/rl_seed.go) are all 10s - a bare 10s
		// StepTimeout here left zero margin above them, the exact shape of a
		// real, already-fixed incident: mc-rsi-trainer's own
		// docs/plans/13-training-levers-and-diagnostics.md documents a
		// 2026-10-02/10-03 case where StepTimeout sitting equal to these inner
		// confirm waits let a legitimately-slow-but-working craft/mine/place
		// lose the race and get miscounted as a wedged-bot timeout, causing
		// real spurious truncations - fixed there only by raising that run's
		// own config override, never backported to this bare default, so any
		// other caller relying on it unmodified was carrying the same latent
		// risk. 15s restores a 5s margin, matching the smallest margin that
		// incident's own fix established.
		StepTimeout: 15 * time.Second,
		// Matches actions/commands.go's own mineSearchRadius default for
		// the "mine <blockName>" chat command — kept as a separate literal
		// here since that constant is unexported.
		MineSearchRadius: 32,
		// Matches actions/commands.go's own pickUpItemDefaultMaxDistance
		// default for the "pickUpItem <itemName>" chat command — same
		// reasoning as MineSearchRadius above.
		PickupSearchRadius: 8,
		// Matches agent.FlyTo's own internal arrivalRadius constant
		// (agent/flight.go) — same reasoning as MineSearchRadius above.
		FlyArrivalRadius: 5,
		// No existing chat-command default to mirror (see
		// RideSearchRadius's own doc comment) — chosen generously for a
		// vehicle-sized target, larger than a block/item's own defaults.
		RideSearchRadius: 16,
		// Matches actions/commands.go's own runCombat default radius —
		// same reasoning as MineSearchRadius above.
		CombatRadius: 16,
		AvoidRadius:  16,
		// No existing chat-command default to mirror (see
		// CreeperGunpowderRadius's own doc comment) — matches CombatRadius's
		// own default, a reasonable search distance for a hostile mob.
		CreeperGunpowderRadius: 16,
		// No existing chat-command default to mirror (see
		// SpearChargeRadius's own doc comment) — matches CombatRadius's
		// own default, same reasoning.
		SpearChargeRadius: 16,
		// No existing chat-command default to mirror (see
		// MaceSmashRadius's own doc comment) — matches CombatRadius's own
		// default, same reasoning.
		MaceSmashRadius: 16,
	}
}

func (c Config) validate() error {
	if c.ArrivalThreshold <= 0 {
		return errArrivalThreshold
	}
	if c.StepTimeout <= 0 {
		return errStepTimeout
	}
	if c.TimePenalty < 0 {
		return errTimePenalty
	}
	if c.BuriedDigBonus < 0 || c.BuriedDigBonusCap < 0 || c.BuriedMineSuccessBonus < 0 {
		return errBuriedReward
	}
	if c.ChainStage < 0 || c.ChainStage > ChainMine {
		return errChainStage
	}
	if c.ResetOrigin != nil {
		for _, v := range c.ResetOrigin {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return errResetOriginNotANumber
			}
		}
	}
	if c.NoWorldEdits {
		var edits []string
		if c.Seeder != nil {
			edits = append(edits, "Seeder")
		}
		if c.ResetOrigin != nil {
			edits = append(edits, "ResetOrigin")
		}
		if c.CloneAreaFrom != nil {
			edits = append(edits, "CloneAreaFrom")
		}
		if c.ClearAreaRadius > 0 {
			edits = append(edits, "ClearAreaRadius")
		}
		if c.SubgoalSeedSelector != nil {
			edits = append(edits, "SubgoalSeedSelector")
		}
		if c.SubgoalGapFill {
			edits = append(edits, "SubgoalGapFill")
		}
		if len(edits) > 0 {
			return fmt.Errorf("%w: %s", errNoWorldEditsConflict, strings.Join(edits, ", "))
		}
	}
	return nil
}
