package rlenv_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/reallyoldfogie/mc-agent/combat"
	"github.com/reallyoldfogie/mc-agent/models"
)

// fakeAgent is a minimal, in-memory models.CommandAgent + models.HealthProvider
// for testing rlenv.Environment without a live server, per
// RL_POLICY_INTEGRATION_PLAN.md's verification requirement ("unit-testable
// without a live server"). MoveTo is the only method Environment's tests
// actually exercise the effect of (via ActionGoToTarget's "movetoquiet"
// dispatch — see rlenv/action.go); every other CommandAgent
// method exists solely so fakeAgent satisfies the interface
// actions.NewRegistry()'s real actions (in particular actions.MoveToQuiet)
// require, matching how the real dispatch path is exercised end to end in
// environment_test.go rather than mocking the registry away.
type fakeAgent struct {
	mu                  sync.Mutex
	name                string // Name() returns "fakeAgent" if this is unset - see Name's own doc comment
	x, y, z             float64
	yaw, pitch          float64
	posKnown            bool
	health              float32
	food                int32
	saturation          float32
	healthKnown         bool
	moveToWithChatErr   error
	moveToWithChatDelay time.Duration // if set, MoveToWithChat sleeps this long before returning
	moveToCanceled      bool          // set when a delayed MoveTo observed its context being canceled
	moveToWithChatCalls int
	// moveVia, if set, is a path MoveTo walks through before arriving (or
	// failing), dwelling moveViaDwell at each point (goal_approach_test.go).
	moveVia      []models.V3
	moveViaDwell time.Duration
	// moveToErrFor, if set, is MoveTo's error for a given target (nil to
	// arrive), overriding moveToWithChatErr.
	moveToErrFor func(x, y, z float64) error

	// Sleep/time-of-day simulation: bedX/Y/Z/bedFound is what
	// FindNearestBed reports; timeOfDayTicks/timeOfDayKnown is what
	// GetTimeOfDay reports (see TimeOfDayAgent). sleepErr, if set, is
	// what SleepInBed returns instead of succeeding - lets a test drive
	// the "position never snapped into the bed" rejection path without
	// a real server. sleepCalls/wakeUpCalls just count invocations.
	bedX, bedY, bedZ float64
	bedFound         bool
	sleepErr         error
	sleepCalls       int
	wakeUpCalls      int
	timeOfDayTicks   int64

	// Portal simulation: portalX/Y/Z/portalFound is what FindNearestPortal
	// reports; usePortalAtErr, if set, is what UsePortalAt returns instead
	// of succeeding (simulating the dimension never changing) -
	// usePortalAtCalls just counts invocations. Mirrors bed/sleep's own
	// shape exactly.
	portalX, portalY, portalZ float64
	portalFound               bool
	usePortalAtErr            error
	usePortalAtCalls          int

	// Snowball-throw simulation (docs/plans/29-ancient-city-readiness.md,
	// local to mc-rsi-trainer and untracked, gap 4): throwProjectileAtCalls
	// just counts invocations; lastThrowProjectileType/X/Y/Z record the
	// most recent call's own arguments so a test can confirm
	// ActionThrowSnowball dispatched at the right target (the real visible
	// position, or the heard-bearing fallback - never the raw tracked
	// position). Mirrors usePortalAtErr/usePortalAtCalls' own shape.
	throwProjectileAtErr               error
	throwProjectileAtCalls             int
	lastThrowProjectileType            models.ProjectileType
	lastThrowX, lastThrowY, lastThrowZ float64

	// feetBlockName, when non-empty, is what BlockNameAt returns for every
	// coordinate - docs/plans/29-ancient-city-readiness.md (local to
	// mc-rsi-trainer and untracked) gap 2's wool-muffling test support.
	// Unconditional rather than keyed to a specific position (unlike
	// mineBlockName/frameInteriorBlockName above): every test that sets
	// this one only cares about "the bot's own feet block," wherever the
	// bot happens to be, not a specific world layout.
	feetBlockName string

	// Vault simulation: vaultBlockFound/X/Y/Z is what FindVisibleBlock
	// reports for blockName=="minecraft:vault" - its own dedicated
	// branch, not the shared mineBlockName fallback, mirroring
	// tableVisible's own dedicated crafting-table branch (both FindVisibleBlock
	// callers that shouldn't collide with a test's separately-configured
	// mine target). blockProperties, keyed by integer coordinates, is
	// what GetBlockPropertiesAt reports (vault_state and anything else a
	// test wants to simulate); unlockVaultAtErr, if set, is what
	// UnlockVaultAt returns instead of succeeding; unlockVaultAtCalls
	// records every pos passed. Mirrors UsePortalAt's own shape.
	vaultBlockFound          bool
	vaultBlockX, vaultBlockY float64
	vaultBlockZ              float64
	blockProperties          map[[3]int]map[string]string
	unlockVaultAtErr         error
	unlockVaultAtCalls       []models.V3

	// Trial spawner simulation: trialSpawnerBlockFound/X/Y/Z is what
	// FindVisibleBlock reports for blockName=="minecraft:trial_spawner" -
	// its own dedicated branch, mirroring vaultBlockFound's own above.
	// Its trial_spawner_state value is read via the same shared
	// blockProperties map (keyed by position, not by which block kind it
	// is), docs/plans/28-trial-chamber-readiness.md gap 1.
	trialSpawnerBlockFound                 bool
	trialSpawnerBlockX, trialSpawnerBlockY float64
	trialSpawnerBlockZ                     float64

	// Portal frame simulation: frame/frameFound is what FindPortalFrame
	// reports; lightPortalFrameErr, if set, is what LightPortalFrame
	// returns instead of succeeding (simulating the ignition never
	// confirming) - lightPortalFrameCalls just counts invocations. Mirrors
	// portal/UsePortalAt's own shape exactly.
	frame                  models.PortalFrame
	frameFound             bool
	lightPortalFrameErr    error
	lightPortalFrameCalls  int
	frameInteriorBlockName string

	// dimensionTypeID/dimensionName/dimensionInitialized back GetDimension
	// - defaults to the zero value (Overworld, uninitialized), settable so
	// a test can simulate a dimension change.
	dimensionTypeID      int32
	dimensionName        string
	dimensionInitialized bool
	timeOfDayKnown       bool

	// Mine simulation: a single block instance at (mineBlockX,Y,Z) whose
	// name is mineBlockName ("" means nothing is there). FindVisibleBlock
	// only reports it found when the queried name matches; MineBlockAt
	// "breaks" it by setting mineBlockName to "minecraft:air", so
	// Environment's before/after BlockNameAt diff (see environment.go's
	// Step) sees a real change, the same way MoveToWithChat's fake actually
	// moves the tracked position rather than just recording the call.
	mineBlockName  string
	restoredBlocks []restoredBlock
	// replacedBlocks is what TakeReplacedBlocks hands Reset (rlenv.SeedJournal).
	replacedBlocks                     []models.ReplacedBlock
	clearedBoxes                       []clearedBox
	clonedAreas                        []clonedArea
	seedBlockAtCalls                   []farSeedCall
	seedCraftAtCalls                   []farSeedCall
	mineBlockX, mineBlockY, mineBlockZ float64
	mineBlockAtErr                     error
	mineBlockAtCalls                   int
	// mineBlockHidden, when true, makes FindVisibleBlock report
	// mineBlockName as not found even though BlockNameAt still reports it
	// at its real coordinates - simulates losing line-of-sight to a block
	// that's still physically there (as opposed to setMineBlock("", ...),
	// which simulates it no longer existing at all), for exercising the
	// mine-target "memory" (docs/plans/14-buried-block-mining-and-memory-map.md,
	// mc-rsi-trainer).
	mineBlockHidden   bool
	collectDropsCalls int
	// collectNearbyItemsFail makes CollectNearbyItems report nothing
	// collected (0, nil - CollectNearbyItems's own doc comment: finding/
	// collecting nothing is not itself an error) - simulates a drop that
	// couldn't be reached in time, for proving Config.CollectDrops
	// withholds mine/minedBuried's success on that outcome rather than
	// crediting the break alone.
	collectNearbyItemsFail bool

	// silentPickupItem/silentPickupCount, when silentPickupItem is set,
	// simulate vanilla's own passive item pickup beating CollectNearbyItems
	// to a drop: InventoryCount(silentPickupItem) jumps by silentPickupCount
	// the moment CollectNearbyItems is called (whether or not
	// collectNearbyItemsFail is also set), modeling a step where the real
	// collection already happened outside of collectDrops' own
	// entity-chasing — see rlenv.Environment.Step's own inventory-delta
	// fallback (the collectDrops call site) for why Step needs to detect
	// this case. silentPickupCount applies only once, the first time
	// CollectNearbyItems is called after it's set.
	silentPickupItem  string
	silentPickupCount int
	silentPickupHeld  int // bumped by silentPickupCount, once, on first CollectNearbyItems call

	// collectAtWantAnchor/collectAtResult, when collectAtWantAnchor is
	// non-nil, make fakeAgent satisfy models.ItemCollectorAt:
	// CollectNearbyItemsAt records each call (collectAtCalls) and returns
	// collectAtResult only when the given anchor exactly matches
	// collectAtWantAnchor, 0 otherwise - simulates
	// rlenv.Environment.collectDrops' own break-position fallback finding
	// a drop the bot-anchored search (CollectNearbyItems, which
	// collectNearbyItemsFail governs) could not, because the bot moved on
	// past the break by the time Step checks (see collectDrops' own doc
	// comment). Left nil, fakeAgent still satisfies the interface (the
	// method is always defined below) but always reports nothing, so
	// every existing test not expecting this fallback still sees no
	// behavior change from its introduction.
	collectAtWantAnchor *models.V3
	collectAtResult     int
	collectAtCalls      int

	// Chain simulation (chain_test's env tests): when chainInv is non-nil the
	// fake models a tiny world of blocks and an inventory with the real
	// recipes, instead of the single mine block / craft target above.
	chainInv    map[string]int
	chainBlocks map[[3]int]string
	// chainBlocksHidden mirrors mineBlockHidden's own role (see its doc
	// comment), but for the chainBlocks-backed FindVisibleBlock path: a
	// block can be present in chainBlocks (so BlockNameAt/MineBlockAt
	// still resolve it) while this makes FindVisibleBlock report it as
	// not found, simulating a buried target that hasn't been glimpsed yet.
	chainBlocksHidden bool
	chainDrops        int
	clearedInventory  int
	clearedDropAreas  [][4]int
	failNextPlace     bool
	// placeThenFail places the block but reports failure once: the world
	// changed, the caller was not told (the bot's view lagged).
	placeThenFail         bool
	findVisibleBlockCalls int

	// Crafting table simulation: FindVisibleBlock reports a table (at the
	// origin) only while tableVisible is set, and records the radius asked.
	tableVisible     bool
	tableSearchRadii []int

	// Craft simulation: a single target item, craftTargetName, whose
	// currently-held count is craftHeldCount. Craftable reports true only
	// once craftIngredientsReady is set (simulating "ingredients are in
	// inventory"), and CraftItem increments craftHeldCount by one when
	// called with a matching item name while ready — mirrors
	// mineBlockName's single-target simplicity (see its own doc comment)
	// and MineBlockAt's "actually mutates state" precedent, so
	// Environment's real craft dispatch/reward logic is exercised for real
	// rather than stubbed out (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 1).
	craftTargetName       string
	craftIngredientsReady bool
	craftHeldCount        int
	craftItemErr          error
	craftItemCalls        int

	// Seeding simulation (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 4):
	// records calls so tests can assert an EpisodeSeeder was actually
	// invoked with the expected arguments, and optionally returns
	// seedErr to exercise Reset's error path.
	seedNearbyBlockCalls      []seedNearbyBlockCall
	seedCraftIngredientsCalls []string
	seedGiveItemCalls         []seedGiveItemCall
	seedStatusEffectCalls     []seedStatusEffectCall
	seedErr                   error

	// Teleport simulation (rlenv.Config.ResetOrigin): records calls so
	// tests can assert Reset actually teleported, and optionally returns
	// teleportErr to exercise Reset's error path — same shape as
	// seedErr above. Unlike seedErr, a successful TeleportTo also mutates
	// x/y/z, mirroring MoveTo's "actually move the tracked position"
	// precedent (see this file's own top doc comment) rather than just
	// recording the call.
	teleportCalls []teleportCall
	teleportErr   error

	// teleportFailFirstN, if > 0, makes exactly that many leading
	// TeleportTo calls fail with a transient error before returning to
	// normal (successful) behavior - unlike teleportErr's permanent
	// failure, this simulates a one-off flaky teleport to exercise
	// Environment.Reset's own outer retry-on-attempt-failure loop (see
	// TestResetOuterRetryRecoversFromATransientTeleportFailure).
	teleportFailFirstN int

	// FindPath simulation (rlenv's reachability gate, walkability.go):
	// findPathUnreachable, if set, is called for every FindPath candidate
	// position — returning true simulates a real pathfinder failure ("no
	// path found") for exactly that position, independent of whether
	// findWalkableTarget's own standability check already accepted it.
	// nil (the default) means every position is reachable, matching
	// FindPath's behavior before this simulation existed. findPathCalls
	// records every (x,y,z) queried, so a test can assert exactly which
	// candidates the reachability gate tried, not just how many.
	findPathUnreachable func(x, y, z float64) bool
	findPathCalls       []models.V3

	// Equip/UseItem simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md
	// Phase 1): heldItem is whatever Equip was last called with — mirrors
	// mineBlockName's "actually mutates state" precedent, so Environment's
	// real equip dispatch/reward logic is exercised for real rather than
	// stubbed out. useItemCalls/useItemHands record every UseItem call so
	// tests can assert dispatch args reached it correctly.
	heldItem     string
	useItemCalls int
	useItemHands []models.Hand

	// Item Pickup simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md
	// Phase 2): a single target item, pickupTargetName, dropped at
	// (pickupItemX,Y,Z), visible while pickupItemPresent. MoveTo/
	// MoveToWithChat reaching within pickupRange of it "collects" it
	// (clears pickupItemPresent, increments pickupHeldCount) — mirrors
	// vanilla's own walk-near-it auto-collect behavior the real
	// PickUpItem/pickUpNearbyItem commands rely on, and mineBlockName's
	// "actually mutates state" precedent rather than a no-op stub.
	pickupTargetName                      string
	pickupItemX, pickupItemY, pickupItemZ float64
	pickupItemPresent                     bool
	pickupHeldCount                       int
	findItemOfTypeCalls                   int

	// gliding backs IsGliding — see FlyTo's own doc comment
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 3).
	gliding bool

	// Mob Riding simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md
	// Phase 4): a single target vehicle type, rideTargetType, visible at
	// (rideX,Y,Z) with entity ID rideEntityID while rideVisible.
	// MountEntity "mounts" it (mirrors mineBlockName's "actually mutates
	// state" precedent) only when given that exact entity ID — matching
	// ActionMount's own dispatch-by-resolved-ID contract, not by name.
	rideTargetType        string
	rideX, rideY, rideZ   float64
	rideEntityID          int32
	rideVisible           bool
	mounted               bool
	vehicleJumpCalls      int
	findEntityOfTypeCalls int

	// Combat simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md
	// Phase 5): a single target mob type, combatTargetType, visible at
	// (combatX,Y,Z) with entity ID combatEntityID and health combatHealth
	// while combatVisible. RunCombat "kills" it by setting combatHealth
	// to 0 (mirrors mineBlockName's "actually mutates state" precedent)
	// — see killCombatTarget.
	combatTargetType          string
	combatX, combatY, combatZ float64
	combatEntityID            int32
	combatHealth              float32
	combatVisible             bool
	runCombatCalls            []runCombatCall

	// Avoid simulation (docs/plans/27-stealth-avoidance-task-kind.md,
	// local to mc-rsi-trainer and untracked): a single target mob type,
	// avoidTargetType, visible at (avoidX,Y,Z) with entity ID
	// avoidEntityID while avoidVisible - mirrors combatTargetType/
	// combatX/Y/Z/combatEntityID/combatVisible's own shape exactly, for
	// FindNearestVisibleEntityOfType's LOS-gated path. avoidRawVisible is
	// separate and additionally simulates a raw (non-LOS)
	// FindNearestEntityByType hit via avoidTypeID - lets a test exercise
	// avoidDangerDistanceNow's VisibilityGated:false fallback even while
	// avoidVisible is false, which a real LOS-gated
	// FindNearestVisibleEntityOfType result alone could never model.
	avoidTargetType        string
	avoidX, avoidY, avoidZ float64
	avoidEntityID          int32
	avoidVisible           bool
	avoidRawVisible        bool
	avoidTypeID            int32

	// Phase B2 simulation (same plan doc, local/untracked): a simulated
	// Warden's anger/pose for whichever entity ID wardenEntityID names -
	// only one Warden is ever simulated at a time in these tests, so this
	// doesn't need combatHealth/spearHealth's own per-entity-ID keying -
	// and a simulated heard-sound "fix" at a fixed world position,
	// deliberately NOT keyed by entity ID at all, mirroring
	// agent.GetLastHeardWardenSound's own one-time-world-position shape.
	wardenEntityID   int32
	wardenAnger      int32
	wardenAngerKnown bool
	wardenPoseName   string
	wardenPoseKnown  bool
	heardWardenX     float64
	heardWardenY     float64
	heardWardenZ     float64
	heardWardenAge   float64
	heardWardenKnown bool

	// Plan 34 simulation (docs/plans/34-sudden-damage-interrupt.md,
	// local to mc-rsi-trainer and untracked): a simulated
	// agent.GetLastDamageEvent "fix", mirroring heardWardenX/Y/Z/Age/
	// Known's own shape, plus a directly test-settable damageSignalCh
	// (tests close it themselves to simulate onDamageEvent's
	// fireDamageSignal firing mid-wait - a nil channel here, the zero
	// value, blocks forever in a select exactly like "no damage yet"
	// should).
	lastDamageX           float64
	lastDamageZ           float64
	lastDamageHasPosition bool
	lastDamageHostile     bool
	lastDamageAge         float64
	lastDamageKnown       bool
	damageSignalCh        chan struct{}

	// lastMoveToX/Y/Z record MoveTo's most recent target, for tests that
	// check which point moveAwayFromDamage actually chose to flee to.
	lastMoveToX, lastMoveToY, lastMoveToZ float64

	// Gap 1 simulation (docs/plans/29-ancient-city-readiness.md, local to
	// mc-rsi-trainer and untracked): a simulated sculk-shriek sighting
	// and a simulated direct Warden nearby-warning sound, each with its
	// own sequence number so a test can simulate several distinct events
	// landing before one poll - see setSculkShriek/setSculkWarningSound
	// and agent.GetLastSculkShriek/GetLastSculkWarningSound's own doc
	// comments for why these are sequence-numbered.
	sculkShriekX, sculkShriekY, sculkShriekZ float64
	sculkShriekAge                           float64
	sculkShriekSeq                           uint64
	sculkShriekKnown                         bool
	sculkWarningLevel                        int
	sculkWarningAge                          float64
	sculkWarningSeq                          uint64
	sculkWarningKnown                        bool

	// Simulated bound-compass "fix" for GetHeldLodestoneTarget
	// (docs/plans/27-stealth-avoidance-task-kind.md gap 4, local to
	// mc-rsi-trainer and untracked) - one-time GlobalPos state, same
	// shape as the heardWarden fields above, not keyed by entity ID.
	lodestoneDimension string
	lodestoneX         int64
	lodestoneY         int64
	lodestoneZ         int64
	lodestoneTracked   bool
	lodestoneKnown     bool

	// Standalone Place simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
	// item 2): a single target item, placeTargetName, with held count
	// placeHeldCount — PlaceHeldBlock decrements it by one on a successful
	// placement when chainInv is nil (standalone mode; a chain episode
	// keeps using chainInv, unaffected by this).
	placeTargetName string
	placeHeldCount  int

	// PillarUp simulation (docs/plans/PILLAR_JUMP_PLAN.md's Option B): a
	// single target item, pillarUpTargetName, with held count
	// pillarUpHeldCount — PillarUp decrements it by one and raises y by
	// one on a successful call, mirroring placeTargetName/placeHeldCount's
	// exact shape (its own "chainInv wins if set" precedence too).
	pillarUpTargetName string
	pillarUpHeldCount  int

	// World-memory retrieval simulation
	// (docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md): mineRememberedBlockName/
	// mineRememberedFound control MineRememberedBlock's result; a
	// successful call increments mineTargetHeldCount, read back through
	// InventoryCount the same way a real mine+auto-pickup would increase
	// it — this is what minedRememberedThisStep's own InventoryCount-delta
	// reward check needs to see move. fetchRememberedFound controls
	// FetchRememberedItem's result; a successful call increments
	// placeHeldCount directly (ActionFetchRemembered is scoped to
	// Config.PlaceTargetItem specifically — see IngredientMemoryAgent's
	// own doc comment), the same count placedStandaloneThisStep already
	// decrements, so the two reward checks share one piece of state the
	// way the real implementation's InventoryCount(Config.PlaceTargetItem)
	// does.
	mineRememberedBlockName string
	mineRememberedFound     bool
	mineRememberedErr       error
	mineTargetHeldCount     int
	mineRememberedCalls     []string
	fetchRememberedFound    bool
	fetchRememberedCalls    []string

	// Sneak-on-arrival simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
	// item 3): sneaking backs StopSneaking's own no-op-when-not-sneaking
	// contract closely enough for tests; moveToAndSneakCalls/
	// stopSneakingCalls record call counts for dispatch assertions.
	sneaking            bool
	moveToAndSneakCalls int
	stopSneakingCalls   int

	// Follow simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item
	// 4): followablePlayerName is the one name FindPlayerByName resolves
	// (empty = nobody resolvable, the common "no second player" case this
	// task's own precondition describes); following backs IsFollowing.
	followablePlayerName string
	following            bool

	// Creeper-gunpowder simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
	// item 5): a single creeper, visible at (creeperX,Y,Z) with entity ID
	// creeperEntityID while creeperVisible. KillCreeperForGunpowder
	// "fights" it by clearing creeperVisible (mirrors killCombatTarget's
	// own "actually mutates state" precedent) and, if
	// creeperDropsGunpowder, increments gunpowderHeldCount — the real
	// method's own documented "no-drop encounter" is a valid outcome, so
	// this defaults to true rather than always dropping.
	creeperX, creeperY, creeperZ float64
	creeperEntityID              int32
	creeperVisible               bool
	creeperDropsGunpowder        bool

	// creeperIgnited/creeperIgnitedKnown simulate CreeperEntity's own
	// IGNITED metadata flag (docs/plans/31-cross-task-mob-reactivity.md
	// Part 5, local to mc-rsi-trainer and untracked) for whichever
	// creeper creeperEntityID names above - reused directly, since the
	// ambient scan this backs queries the exact same "minecraft:creeper"
	// FindNearestVisibleEntityOfType path the gunpowder simulation
	// already serves.
	creeperIgnited      bool
	creeperIgnitedKnown bool
	gunpowderHeldCount  int

	// Spear-charge simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
	// item 6): a single target mob type, spearTargetType, visible at
	// (spearX,Y,Z) with entity ID spearEntityID and health spearHealth
	// while spearVisible. SpearChargeAtWithApproach "charges" it by
	// setting spearHealth to 0 (mirrors killCombatTarget's own "actually
	// mutates state" precedent) — see killSpearTarget.
	spearTargetType        string
	spearX, spearY, spearZ float64
	spearEntityID          int32
	spearHealth            float32
	spearVisible           bool
	spearChargeCalls       []spearChargeCall

	// Mace-smash simulation (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
	// item 7): a single target mob type, maceTargetType, visible at
	// (maceX,Y,Z) with entity ID maceEntityID and health maceHealth while
	// maceVisible. MaceSmashAtWithApproach "smashes" it by setting
	// maceHealth to 0 — mirrors spearTargetType's own "actually mutates
	// state" precedent.
	maceTargetType      string
	maceX, maceY, maceZ float64
	maceEntityID        int32
	maceHealth          float32
	maceVisible         bool
	maceSmashCalls      []maceSmashCall
}

// maceSmashCall records one MaceSmashAtWithApproach call's args, so tests
// can assert rlenv's real dispatch reached it with the right values.
type maceSmashCall struct {
	targetID int32
	itemName string
}

// spearChargeCall records one SpearChargeAtWithApproach call's args, so
// tests can assert rlenv's real dispatch reached it with the right
// values.
type spearChargeCall struct {
	targetID               int32
	itemName               string
	hold, engaged, tired   time.Duration
	minSpeed, minAlignment float64
}

// setFollowablePlayer configures the simulated resolvable player — see
// followablePlayerName's own doc comment.
func (f *fakeAgent) setFollowablePlayer(name string) {
	f.mu.Lock()
	f.followablePlayerName = name
	f.mu.Unlock()
}

// setCreeperTarget configures the simulated creeper — see creeperX's own
// doc comment. dropsGunpowder controls whether a subsequent
// KillCreeperForGunpowder call yields a drop.
func (f *fakeAgent) setCreeperTarget(entityID int32, x, y, z float64, dropsGunpowder bool) {
	f.mu.Lock()
	f.creeperEntityID = entityID
	f.creeperX, f.creeperY, f.creeperZ = x, y, z
	f.creeperVisible = true
	f.creeperDropsGunpowder = dropsGunpowder
	f.mu.Unlock()
}

// setSpearTarget configures the simulated spear-charge target — see
// spearTargetType's own doc comment.
func (f *fakeAgent) setSpearTarget(entityType string, entityID int32, x, y, z float64, health float32) {
	f.mu.Lock()
	f.spearTargetType = entityType
	f.spearEntityID = entityID
	f.spearX, f.spearY, f.spearZ = x, y, z
	f.spearHealth = health
	f.spearVisible = true
	f.mu.Unlock()
}

// killSpearTarget mirrors killCombatTarget's own doc comment, for the
// spear-charge target.
func (f *fakeAgent) killSpearTarget() {
	f.mu.Lock()
	f.spearHealth = 0
	f.mu.Unlock()
}

// setMaceTarget configures the simulated mace-smash target — see
// maceTargetType's own doc comment.
func (f *fakeAgent) setMaceTarget(entityType string, entityID int32, x, y, z float64, health float32) {
	f.mu.Lock()
	f.maceTargetType = entityType
	f.maceEntityID = entityID
	f.maceX, f.maceY, f.maceZ = x, y, z
	f.maceHealth = health
	f.maceVisible = true
	f.mu.Unlock()
}

// killMaceTarget mirrors killCombatTarget's own doc comment, for the
// mace-smash target.
func (f *fakeAgent) killMaceTarget() {
	f.mu.Lock()
	f.maceHealth = 0
	f.mu.Unlock()
}

// setPlaceTarget configures the simulated standalone-placement target —
// see placeTargetName's own doc comment.
func (f *fakeAgent) setPlaceTarget(itemName string, count int) {
	f.mu.Lock()
	f.placeTargetName = itemName
	f.placeHeldCount = count
	f.mu.Unlock()
}

// setPillarUpTarget mirrors setPlaceTarget's exact shape, for PillarUp.
func (f *fakeAgent) setPillarUpTarget(itemName string, count int) {
	f.mu.Lock()
	f.pillarUpTargetName = itemName
	f.pillarUpHeldCount = count
	f.mu.Unlock()
}

// setMineRemembered configures MineRememberedBlock's simulated result —
// see mineRememberedBlockName's own doc comment.
func (f *fakeAgent) setMineRemembered(blockName string, found bool) {
	f.mu.Lock()
	f.mineRememberedBlockName = blockName
	f.mineRememberedFound = found
	f.mu.Unlock()
}

// setMineRememberedErr configures the error MineRememberedBlock returns
// once it's found something to attempt — see mineRememberedErr's own doc
// comment. Call after setMineRemembered(blockName, true).
func (f *fakeAgent) setMineRememberedErr(err error) {
	f.mu.Lock()
	f.mineRememberedErr = err
	f.mu.Unlock()
}

// setFetchRememberedFound configures FetchRememberedItem's simulated
// result — see fetchRememberedFound's own doc comment.
func (f *fakeAgent) setFetchRememberedFound(found bool) {
	f.mu.Lock()
	f.fetchRememberedFound = found
	f.mu.Unlock()
}

// MineRememberedBlock implements models.WorldMemoryAgent: reports
// found=true and simulates a successful mine (incrementing
// mineTargetHeldCount, read back through InventoryCount) iff blockName
// matches mineRememberedBlockName and mineRememberedFound is set — see
// that field's own doc comment.
func (f *fakeAgent) MineRememberedBlock(_ context.Context, blockName string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mineRememberedCalls = append(f.mineRememberedCalls, blockName)
	if !f.mineRememberedFound || blockName != f.mineRememberedBlockName {
		return false, nil
	}
	if f.mineRememberedErr != nil {
		return true, f.mineRememberedErr
	}
	f.mineTargetHeldCount++
	return true, nil
}

// NearestRememberedBlock implements rlenv.MineTargetMemoryAgent, driven
// by the exact same mineRememberedBlockName/mineRememberedFound fields
// MineRememberedBlock above already uses - the real agent backs both
// methods with the same underlying world-memory store, so the fake keeps
// them consistent too (actionLegal's ActionMineRemembered case now
// checks this one, not MineRememberedBlock, to decide legality; letting
// them drift would make existing setMineRemembered-based tests
// mask ActionMineRemembered off even when they've configured it to
// succeed). Position is a fixed placeholder - no test depends on it.
func (f *fakeAgent) NearestRememberedBlock(blockName string) (models.V3, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.mineRememberedFound || blockName != f.mineRememberedBlockName {
		return models.V3{}, false, nil
	}
	return models.V3{}, true, nil
}

// FetchRememberedItem implements models.WorldMemoryAgent: reports
// found=true and simulates a successful fetch (incrementing
// placeHeldCount, the same count placedStandaloneThisStep decrements)
// iff fetchRememberedFound is set — see that field's own doc comment.
func (f *fakeAgent) FetchRememberedItem(_ context.Context, itemName string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetchRememberedCalls = append(f.fetchRememberedCalls, itemName)
	if !f.fetchRememberedFound {
		return false, nil
	}
	f.placeHeldCount++
	return true, nil
}

// ResolveDependencies is a minimal stub for models.CommandAgent's fan-out
// requirement (docs/ADDING_NEW_ACTION.md step 1): no rlenv test currently
// exercises the real crafting-dependency walk through fakeAgent (that's
// agent-package-only logic, tested there directly against real recipe
// data — see agent/dependency_walk_test.go), so this only needs to exist
// and return something well-formed, not simulate anything.
func (f *fakeAgent) ResolveDependencies(itemName string, needed int) (models.DependencyNode, error) {
	return models.DependencyNode{Item: itemName, Needed: needed, Source: models.SourceUnknown}, nil
}

type runCombatCall struct {
	radius         float64
	includePlayers bool
	includeNeutral bool
}

// setRideVehicle configures the simulated Mob Riding target — see
// rideTargetType's own doc comment.
func (f *fakeAgent) setRideVehicle(entityType string, entityID int32, x, y, z float64) {
	f.mu.Lock()
	f.rideTargetType = entityType
	f.rideEntityID = entityID
	f.rideX, f.rideY, f.rideZ = x, y, z
	f.rideVisible = true
	f.mu.Unlock()
}

// setCombatTarget configures the simulated Combat target — see
// combatTargetType's own doc comment.
func (f *fakeAgent) setCombatTarget(entityType string, entityID int32, x, y, z float64, health float32) {
	f.mu.Lock()
	f.combatTargetType = entityType
	f.combatEntityID = entityID
	f.combatX, f.combatY, f.combatZ = x, y, z
	f.combatHealth = health
	f.combatVisible = true
	f.mu.Unlock()
}

// setAvoidTarget configures the simulated avoid target as LOS-visible at
// (x,y,z) with the given entity ID — the avoid-task analogue of
// setCombatTarget, same shape, no health (avoid has none to track).
func (f *fakeAgent) setAvoidTarget(entityType string, entityID int32, x, y, z float64) {
	f.mu.Lock()
	f.avoidTargetType = entityType
	f.avoidEntityID = entityID
	f.avoidX, f.avoidY, f.avoidZ = x, y, z
	f.avoidVisible = true
	f.mu.Unlock()
}

// moveAvoidTarget updates the simulated avoid target's position without
// otherwise changing its visibility/raw-trackability flags - for a test
// that needs the target to move between two Steps (e.g. a Φ-shaping delta
// check) without re-declaring everything setAvoidTarget/
// setAvoidRawOnlyTarget already set up.
func (f *fakeAgent) moveAvoidTarget(x, y, z float64) {
	f.mu.Lock()
	f.avoidX, f.avoidY, f.avoidZ = x, y, z
	f.mu.Unlock()
}

// clearAvoidVisible makes the simulated avoid target no longer
// LOS-visible (FindNearestVisibleEntityOfType stops reporting it) while
// leaving avoidTargetType/avoidX/Y/Z untouched - for exercising a
// VisibilityGated:false mob type's raw fallback path together with
// setAvoidRawOnlyTarget.
func (f *fakeAgent) clearAvoidVisible() {
	f.mu.Lock()
	f.avoidVisible = false
	f.mu.Unlock()
}

// setAvoidRawOnlyTarget configures the simulated avoid target as
// raw-trackable (FindNearestEntityByType/GetEntityTypeID) at (x,y,z) with
// the given entity type ID, WITHOUT making it LOS-visible — models a
// VisibilityGated:false mob type's "not visible, but still dangerous
// behind a wall" case (avoidDangerDistanceNow's own fallback path), which
// a real LOS-gated FindNearestVisibleEntityOfType result could never
// itself produce.
func (f *fakeAgent) setAvoidRawOnlyTarget(entityType string, typeID int32, x, y, z float64) {
	f.mu.Lock()
	f.avoidTargetType = entityType
	f.avoidTypeID = typeID
	f.avoidX, f.avoidY, f.avoidZ = x, y, z
	f.avoidRawVisible = true
	f.avoidVisible = false
	f.mu.Unlock()
}

// setWardenAnger simulates the Warden identified by entityID currently
// reporting the given CLIENT_ANGER_LEVEL — Phase B2 (docs/plans/
// 27-stealth-avoidance-task-kind.md, local to mc-rsi-trainer and
// untracked).
func (f *fakeAgent) setWardenAnger(entityID int32, anger int32) {
	f.mu.Lock()
	f.wardenEntityID = entityID
	f.wardenAnger = anger
	f.wardenAngerKnown = true
	f.mu.Unlock()
}

// setWardenPose simulates the Warden identified by entityID currently
// having the given Pose name (e.g. "roaring").
func (f *fakeAgent) setWardenPose(entityID int32, poseName string) {
	f.mu.Lock()
	f.wardenEntityID = entityID
	f.wardenPoseName = poseName
	f.wardenPoseKnown = true
	f.mu.Unlock()
}

// setHeardWardenSound simulates a just-recognized Warden roar/sonic-boom/
// attack-impact sound at (x, y, z), secondsAgo seconds ago.
func (f *fakeAgent) setHeardWardenSound(x, y, z, secondsAgo float64) {
	f.mu.Lock()
	f.heardWardenX, f.heardWardenY, f.heardWardenZ = x, y, z
	f.heardWardenAge = secondsAgo
	f.heardWardenKnown = true
	f.mu.Unlock()
}

// setSculkShriek simulates a newly-recognized sculk-shriek world event at
// (x, y, z), secondsAgo seconds ago - advances the sequence number each
// call, so a test can simulate several distinct shrieks.
func (f *fakeAgent) setSculkShriek(x, y, z, secondsAgo float64) {
	f.mu.Lock()
	f.sculkShriekX, f.sculkShriekY, f.sculkShriekZ = x, y, z
	f.sculkShriekAge = secondsAgo
	f.sculkShriekSeq++
	f.sculkShriekKnown = true
	f.mu.Unlock()
}

// setSculkWarningSound simulates a newly-recognized direct Warden
// nearby-warning sound announcing level, secondsAgo seconds ago -
// advances the sequence number each call.
func (f *fakeAgent) setSculkWarningSound(level int, secondsAgo float64) {
	f.mu.Lock()
	f.sculkWarningLevel = level
	f.sculkWarningAge = secondsAgo
	f.sculkWarningSeq++
	f.sculkWarningKnown = true
	f.mu.Unlock()
}

// setLodestoneTarget simulates a currently held/offhand compass bound to
// the given GlobalPos.
func (f *fakeAgent) setLodestoneTarget(dimension string, x, y, z int64, tracked bool) {
	f.mu.Lock()
	f.lodestoneDimension = dimension
	f.lodestoneX, f.lodestoneY, f.lodestoneZ = x, y, z
	f.lodestoneTracked = tracked
	f.lodestoneKnown = true
	f.mu.Unlock()
}

// killCombatTarget simulates RunCombat landing a killing blow: zeroes the
// target's health, matching GetEntityHealth's "health <= 0 counts as
// dead" contract (it stays "found", mirroring a kill the server hasn't
// yet confirmed via removal — see that method's own doc comment on why
// either signal counts).
func (f *fakeAgent) killCombatTarget() {
	f.mu.Lock()
	f.combatHealth = 0
	f.mu.Unlock()
}

// pickupRange is how close MoveTo must land to the simulated pickup item
// to "collect" it — mirrors vanilla's actual pickup-range generosity
// (collects without landing exactly on the drop's cell).
const pickupRange = 1.5

// setPickupItem configures the simulated Item Pickup target — see
// pickupTargetName's own doc comment.
func (f *fakeAgent) setPickupItem(name string, x, y, z float64) {
	f.mu.Lock()
	f.pickupTargetName = name
	f.pickupItemX, f.pickupItemY, f.pickupItemZ = x, y, z
	f.pickupItemPresent = true
	f.mu.Unlock()
}

type seedNearbyBlockCall struct {
	blockName string
	radius    int
}

type seedGiveItemCall struct {
	itemName string
	count    int
}

type seedStatusEffectCall struct {
	effectName      string
	durationSeconds int
	amplifier       int
}

type teleportCall struct {
	x, y, z float64
}

func newFakeAgent(x, y, z float64) *fakeAgent {
	return &fakeAgent{x: x, y: y, z: z, posKnown: true}
}

func (f *fakeAgent) setPosition(x, y, z float64) {
	f.mu.Lock()
	f.x, f.y, f.z = x, y, z
	f.mu.Unlock()
}

func (f *fakeAgent) setHealth(health float32, food int32, saturation float32) {
	f.mu.Lock()
	f.health, f.food, f.saturation, f.healthKnown = health, food, saturation, true
	f.mu.Unlock()
}

// setMineBlock places a simulated block instance of the given name at
// (x,y,z) — see mineBlockName's doc comment. name == "" means nothing is
// there (FindVisibleBlock never finds it, matching the zero-value default).
func (f *fakeAgent) setMineBlock(name string, x, y, z float64) {
	f.mu.Lock()
	f.mineBlockName = name
	f.mineBlockX, f.mineBlockY, f.mineBlockZ = x, y, z
	f.mu.Unlock()
}

// setMineBlockHidden toggles mineBlockHidden — see its own doc comment.
func (f *fakeAgent) setMineBlockHidden(hidden bool) {
	f.mu.Lock()
	f.mineBlockHidden = hidden
	f.mu.Unlock()
}

// setCraftTarget configures the simulated craft target — see
// craftTargetName's doc comment. ingredientsReady controls Craftable's
// result; initialHeldCount seeds craftHeldCount (0 for "the bot holds none
// of the target item yet").
func (f *fakeAgent) setCraftTarget(name string, ingredientsReady bool, initialHeldCount int) {
	f.mu.Lock()
	f.craftTargetName = name
	f.craftIngredientsReady = ingredientsReady
	f.craftHeldCount = initialHeldCount
	f.mu.Unlock()
}

// --- models.HealthProvider ---

func (f *fakeAgent) Health() (health float32, food int32, saturation float32, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.health, f.food, f.saturation, f.healthKnown
}

// --- models.Position (embedded in models.MovementAgent) ---

func (f *fakeAgent) UpdatePosition(pos models.V3, yaw, pitch float64) {
	f.mu.Lock()
	f.x, f.y, f.z = pos.X, pos.Y, pos.Z
	f.yaw, f.pitch = yaw, pitch
	f.posKnown = true
	f.mu.Unlock()
}

func (f *fakeAgent) GetPosition() (pos models.V3, yaw, pitch float64, initialized bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return models.V3{X: f.x, Y: f.y, Z: f.z}, f.yaw, f.pitch, f.posKnown
}

func (f *fakeAgent) GetPositionSimple() (pos models.V3, initialized bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return models.V3{X: f.x, Y: f.y, Z: f.z}, f.posKnown
}

// --- models.ChatOperations ---

func (f *fakeAgent) SendChat(string) error { return nil }

// --- models.MovementAgent (beyond Position) ---

func (f *fakeAgent) GetVelocity() (x, y, z float64, ok bool) { return 0, 0, 0, false }
func (f *fakeAgent) IsGliding() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gliding
}

func (f *fakeAgent) IsSneaking() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sneaking
}

func (f *fakeAgent) SetStandingSneak(bool) {}

func (f *fakeAgent) MoveForward(context.Context, float64) error    { return nil }
func (f *fakeAgent) MoveUp(context.Context, float64) error         { return nil }
func (f *fakeAgent) MoveUpAndSneak(context.Context, float64) error { return nil }

// MoveToAndSneak moves the tracked position to (x, y, z) and marks the bot
// sneaking — mirrors MoveTo's own "actually mutates state" precedent, so
// rlenv's real ActionGoToTarget dispatch (Config.ArriveSneaking,
// docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 3) is exercised for
// real rather than stubbed out.
func (f *fakeAgent) MoveToAndSneak(_ context.Context, x, y, z float64) error {
	f.mu.Lock()
	f.x, f.y, f.z = x, y, z
	f.sneaking = true
	f.moveToAndSneakCalls++
	f.mu.Unlock()
	return nil
}
func (f *fakeAgent) LineToAndSneak(context.Context, float64, float64, float64) error {
	return nil
}
func (f *fakeAgent) StartSneaking() error {
	f.mu.Lock()
	f.sneaking = true
	f.mu.Unlock()
	return nil
}
func (f *fakeAgent) StopSneaking() error {
	f.mu.Lock()
	f.sneaking = false
	f.stopSneakingCalls++
	f.mu.Unlock()
	return nil
}
func (f *fakeAgent) FindPath(_ context.Context, x, y, z float64) (*models.Path, error) {
	f.mu.Lock()
	f.findPathCalls = append(f.findPathCalls, models.V3{X: x, Y: y, Z: z})
	unreachable := f.findPathUnreachable
	f.mu.Unlock()
	if unreachable != nil && unreachable(x, y, z) {
		return nil, errors.New("fakeAgent: no path found")
	}
	return &models.Path{Found: true}, nil
}
func (f *fakeAgent) ExecutePath(context.Context, *models.Path) error         { return nil }
func (f *fakeAgent) LookAt(context.Context, float64, float64, float64) error { return nil }

// Follow "starts" following — mirrors mineBlockName's own "actually
// mutates state" precedent, so rlenv's real ActionFollow dispatch/reward
// logic is exercised for real (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
// item 4).
func (f *fakeAgent) Follow(_ context.Context, _ string) error {
	f.mu.Lock()
	f.following = true
	f.mu.Unlock()
	return nil
}
func (f *fakeAgent) StopFollow(_ context.Context) error {
	f.mu.Lock()
	f.following = false
	f.mu.Unlock()
	return nil
}
func (f *fakeAgent) FollowStatus(context.Context) string { return "" }

// --- models.CommandAgent (beyond MovementAgent/ChatOperations) ---

// MoveTo simulates instant arrival: production movement is real
// pathfinding over many ticks, but this fake only needs to prove
// rlenv.Environment reacts correctly to *some* position change reaching the
// target, not to simulate pathfinding itself. notifyChat is ignored (this
// fake never sends real chat) — it exists only so fakeAgent satisfies
// models.CommandAgent's full MoveTo/MoveToWithChat pair. The
// moveToWithChat* fields/counter are shared by both entry points, mirroring
// how the real *agent's MoveToWithChat is just MoveTo(ctx,x,y,z,true) —
// see rlenv/action.go's ActionGoToTarget, which dispatches through the
// quiet path (actions.MoveToQuiet) exactly like production rlenv training
// does.
func (f *fakeAgent) MoveTo(ctx context.Context, x, y, z float64, _ bool) error {
	f.mu.Lock()
	f.moveToWithChatCalls++
	f.lastMoveToX, f.lastMoveToY, f.lastMoveToZ = x, y, z
	err := f.moveToWithChatErr
	if f.moveToErrFor != nil {
		err = f.moveToErrFor(x, y, z)
	}
	delay := f.moveToWithChatDelay
	via, dwell := f.moveVia, f.moveViaDwell
	f.mu.Unlock()

	{
		for _, p := range via {
			f.setPosition(p.X, p.Y, p.Z)
			select {
			case <-time.After(dwell):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			f.mu.Lock()
			f.moveToCanceled = true
			f.mu.Unlock()
			return ctx.Err()
		}
	}

	if err == nil {
		f.mu.Lock()
		f.x, f.y, f.z = x, y, z
		if f.pickupItemPresent {
			dx, dy, dz := x-f.pickupItemX, y-f.pickupItemY, z-f.pickupItemZ
			if dx*dx+dy*dy+dz*dz <= pickupRange*pickupRange {
				f.pickupItemPresent = false
				f.pickupHeldCount++
			}
		}
		f.mu.Unlock()
	}
	return err
}

func (f *fakeAgent) MoveToWithChat(ctx context.Context, x, y, z float64) error {
	return f.MoveTo(ctx, x, y, z, true)
}

func (f *fakeAgent) LineTo(context.Context, float64, float64, float64, bool) error {
	return nil
}
func (f *fakeAgent) TestMove()              {}
func (f *fakeAgent) TestPath()              {}
func (f *fakeAgent) StartTracking()         {}
func (f *fakeAgent) StopTracking()          {}
func (f *fakeAgent) HasFollowManager() bool { return true }
func (f *fakeAgent) IsFollowing() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.following
}
func (f *fakeAgent) IsSprinting() bool { return false }
func (f *fakeAgent) PlanStatus(context.Context) models.PlanStatus {
	return models.PlanStatus{}
}
func (f *fakeAgent) StopPlan(context.Context) error { return nil }
func (f *fakeAgent) FireBow(context.Context) error  { return nil }
func (f *fakeAgent) FireBowAt(context.Context, float64, float64, float64, ...models.ProjectileHitCallback) ([]models.TrajectoryPoint, error) {
	return nil, nil
}

// ThrowProjectileAt records the call (type and target, for a test to
// confirm ActionThrowSnowball dispatched at the right place) and returns
// throwProjectileAtErr if the test configured one, nil otherwise - mirrors
// UsePortalAt's own shape. Not part of models.CommandAgent (see
// actions.ThrowSnowballAt's own doc comment) - this satisfies that
// command's local type-assertion interface the same way fakeAgent's
// ThrowTridentAt-shaped methods would, if any test needed them.
func (f *fakeAgent) ThrowProjectileAt(ctx context.Context, projectileType models.ProjectileType, x, y, z float64, callbacks ...models.ProjectileHitCallback) ([]models.TrajectoryPoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.throwProjectileAtCalls++
	f.lastThrowProjectileType = projectileType
	f.lastThrowX, f.lastThrowY, f.lastThrowZ = x, y, z
	return nil, f.throwProjectileAtErr
}

// MountEntity "mounts" entityID if it matches the simulated ride target —
// mirrors mineBlockName's "actually mutates state" precedent (see
// rideTargetType's own doc comment).
func (f *fakeAgent) MountEntity(_ context.Context, entityID int32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rideTargetType == "" || !f.rideVisible || entityID != f.rideEntityID {
		return fmt.Errorf("entity %d not found", entityID)
	}
	f.mounted = true
	return nil
}
func (f *fakeAgent) MountNearest(context.Context, string) error { return nil }
func (f *fakeAgent) DismountEntity() error {
	f.mu.Lock()
	f.mounted = false
	f.mu.Unlock()
	return nil
}
func (f *fakeAgent) JumpVehicle(context.Context, int32) error {
	f.mu.Lock()
	f.vehicleJumpCalls++
	f.mu.Unlock()
	return nil
}

// Equip "equips" itemName by recording it as heldItem — see heldItem's own
// doc comment for why this mutates state rather than being a no-op stub.
func (f *fakeAgent) Equip(_ context.Context, itemName string) error {
	f.mu.Lock()
	f.heldItem = itemName
	f.mu.Unlock()
	return nil
}

// UseItem records the call and which hand it was sent for, so tests can
// assert ActionUseItem's dispatch reached it with the right args.
func (f *fakeAgent) UseItem(_ context.Context, hand models.Hand) error {
	f.mu.Lock()
	f.useItemCalls++
	f.useItemHands = append(f.useItemHands, hand)
	f.mu.Unlock()
	return nil
}

// FindNearestVisibleEntityOfType reports the simulated ride vehicle's
// position/ID only when its type matches and it's still present — mirrors
// FindNearestVisibleItemOfType's own contract (docs/plans/
// RL_ACTION_SPACE_EXPANSION_II.md Phase 4).
func (f *fakeAgent) FindNearestVisibleEntityOfType(_ context.Context, entityTypeName string, _ float64) (entityID int32, x, y, z float64, found bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.findEntityOfTypeCalls++
	if f.rideVisible && f.rideTargetType != "" && entityTypeName == f.rideTargetType {
		return f.rideEntityID, f.rideX, f.rideY, f.rideZ, true, nil
	}
	if f.combatVisible && f.combatTargetType != "" && entityTypeName == f.combatTargetType {
		return f.combatEntityID, f.combatX, f.combatY, f.combatZ, true, nil
	}
	if f.avoidVisible && f.avoidTargetType != "" && entityTypeName == f.avoidTargetType {
		return f.avoidEntityID, f.avoidX, f.avoidY, f.avoidZ, true, nil
	}
	if f.creeperVisible && entityTypeName == "minecraft:creeper" {
		return f.creeperEntityID, f.creeperX, f.creeperY, f.creeperZ, true, nil
	}
	if f.spearVisible && f.spearTargetType != "" && entityTypeName == f.spearTargetType {
		return f.spearEntityID, f.spearX, f.spearY, f.spearZ, true, nil
	}
	if f.maceVisible && f.maceTargetType != "" && entityTypeName == f.maceTargetType {
		return f.maceEntityID, f.maceX, f.maceY, f.maceZ, true, nil
	}
	return 0, 0, 0, 0, false, nil
}

// GetEntityTypeID reports avoidTypeID when entityName matches
// avoidTargetType — found=false otherwise, matching
// models.PlanAgent.GetEntityTypeID's own contract. Only the avoid
// simulation needs this today.
func (f *fakeAgent) GetEntityTypeID(entityName string) (int32, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.avoidTargetType != "" && entityName == f.avoidTargetType {
		return f.avoidTypeID, true
	}
	return 0, false
}

// FindNearestEntityByType reports the simulated avoid target's raw
// (non-LOS) position/distance when entityType matches avoidTypeID and
// avoidRawVisible is set — found=false otherwise, matching
// models.Agent.FindNearestEntityByType's own contract. honorPerceptionEffects
// is accepted but ignored: no test here needs to distinguish it.
func (f *fakeAgent) FindNearestEntityByType(entityType int32, x, y, z float64, _ bool) (entityID int32, distance float64, found bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.avoidRawVisible && entityType == f.avoidTypeID {
		dx, dy, dz := f.avoidX-x, f.avoidY-y, f.avoidZ-z
		return f.avoidEntityID, math.Sqrt(dx*dx + dy*dy + dz*dz), true
	}
	return 0, 0, false
}

// GetWardenAnger reports the simulated Warden's anger when entityID
// matches wardenEntityID — known=false otherwise, matching
// agent.GetWardenAnger's own contract.
func (f *fakeAgent) GetWardenAnger(entityID int32) (anger int32, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.wardenAngerKnown && entityID == f.wardenEntityID {
		return f.wardenAnger, true
	}
	return 0, false
}

// GetEntityPoseName reports the simulated Warden's pose when entityID
// matches wardenEntityID — known=false otherwise, matching
// agent.GetEntityPoseName's own contract.
func (f *fakeAgent) GetEntityPoseName(entityID int32) (poseName string, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.wardenPoseKnown && entityID == f.wardenEntityID {
		return f.wardenPoseName, true
	}
	return "", false
}

// GetCreeperIgnited reports the simulated creeper's ignited flag when
// entityID matches creeperEntityID — known=false otherwise, matching
// agent.GetCreeperIgnited's own contract.
func (f *fakeAgent) GetCreeperIgnited(entityID int32) (ignited bool, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.creeperIgnitedKnown && entityID == f.creeperEntityID {
		return f.creeperIgnited, true
	}
	return false, false
}

// GetLastHeardWardenSound reports the simulated heard-sound "fix" —
// known=false if none was ever set, matching
// agent.GetLastHeardWardenSound's own contract.
func (f *fakeAgent) GetLastHeardWardenSound() (x, y, z, secondsAgo float64, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.heardWardenKnown {
		return 0, 0, 0, 0, false
	}
	return f.heardWardenX, f.heardWardenY, f.heardWardenZ, f.heardWardenAge, true
}

// setLastDamageEvent simulates a just-recorded onDamageEvent - known=false
// if never called, matching agent.GetLastDamageEvent's own contract.
func (f *fakeAgent) setLastDamageEvent(x, z float64, hasPosition, hostile bool, secondsAgo float64) {
	f.mu.Lock()
	f.lastDamageX, f.lastDamageZ = x, z
	f.lastDamageHasPosition = hasPosition
	f.lastDamageHostile = hostile
	f.lastDamageAge = secondsAgo
	f.lastDamageKnown = true
	f.mu.Unlock()
}

// GetLastDamageEvent reports the simulated damage-event "fix" set by
// setLastDamageEvent — known=false if never set, matching
// agent.GetLastDamageEvent's own contract (y is always 0 — see that
// method's own doc comment on why y is never resolved).
func (f *fakeAgent) GetLastDamageEvent() (x, y, z float64, hasPosition, hostile bool, secondsAgo float64, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.lastDamageKnown {
		return 0, 0, 0, false, false, 0, false
	}
	return f.lastDamageX, 0, f.lastDamageZ, f.lastDamageHasPosition, f.lastDamageHostile, f.lastDamageAge, true
}

// DamageSignal reports the test-settable damageSignalCh directly - tests
// close it themselves (after assigning a fresh chan struct{} to it) to
// simulate onDamageEvent's fireDamageSignal firing mid-Step; the zero
// value (nil) blocks forever in a select, matching "no damage yet."
func (f *fakeAgent) DamageSignal() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.damageSignalCh
}

// armDamageSignal gives DamageSignal a fresh, open channel to return -
// call before a test's own fireDamageSignal so awaitStep's watcher
// goroutine has something live to select on.
func (f *fakeAgent) armDamageSignal() {
	f.mu.Lock()
	f.damageSignalCh = make(chan struct{})
	f.mu.Unlock()
}

// fireDamageSignal closes the current damageSignalCh (simulating
// onDamageEvent's own agent.fireDamageSignal) - armDamageSignal must be
// called first in these tests, since DamageSignal here is a direct field
// read, not the real agent's lazy-allocate-on-first-call shape.
func (f *fakeAgent) fireDamageSignal() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.damageSignalCh != nil {
		close(f.damageSignalCh)
		f.damageSignalCh = nil
	}
}

// GetLastSculkShriek reports the simulated sculk-shriek sighting -
// known=false if setSculkShriek was never called, matching
// agent.GetLastSculkShriek's own contract.
func (f *fakeAgent) GetLastSculkShriek() (x, y, z, secondsAgo float64, seq uint64, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.sculkShriekKnown {
		return 0, 0, 0, 0, 0, false
	}
	return f.sculkShriekX, f.sculkShriekY, f.sculkShriekZ, f.sculkShriekAge, f.sculkShriekSeq, true
}

// GetLastSculkWarningSound reports the simulated direct warning-sound
// reading - known=false if setSculkWarningSound was never called,
// matching agent.GetLastSculkWarningSound's own contract.
func (f *fakeAgent) GetLastSculkWarningSound() (level int, secondsAgo float64, seq uint64, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.sculkWarningKnown {
		return 0, 0, 0, false
	}
	return f.sculkWarningLevel, f.sculkWarningAge, f.sculkWarningSeq, true
}

// GetHeldLodestoneTarget reports the simulated bound-compass "fix" —
// known=false if setLodestoneTarget was never called, matching
// agent.GetHeldLodestoneTarget's own contract.
func (f *fakeAgent) GetHeldLodestoneTarget() (dimension string, x, y, z int64, tracked, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.lodestoneKnown {
		return "", 0, 0, 0, false, false
	}
	return f.lodestoneDimension, f.lodestoneX, f.lodestoneY, f.lodestoneZ, f.lodestoneTracked, true
}

// GetEntityHealth reports the simulated combat target's health when
// entityID matches — found=false otherwise (not tracked), matching
// agent.GetEntityHealth's own contract.
func (f *fakeAgent) GetEntityHealth(entityID int32) (health float32, found bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.combatVisible && entityID == f.combatEntityID {
		return f.combatHealth, true
	}
	if f.spearVisible && entityID == f.spearEntityID {
		return f.spearHealth, true
	}
	if f.maceVisible && entityID == f.maceEntityID {
		return f.maceHealth, true
	}
	// The simulated pickup item has no meaningful health — only "found"
	// matters for Config.PickupAnyItem's own reward check (see
	// pickupItemEntityID's own doc comment).
	if f.pickupItemPresent && entityID == pickupItemEntityID {
		return 0, true
	}
	return 0, false
}

// RunCombat "fights" the simulated combat target by killing it (see
// killCombatTarget) — mirrors MineBlockAt's "actually mutates state"
// precedent so rlenv's real ActionCombat dispatch/reward logic is
// exercised for real (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 5).
// A no-op (recording the call only) if nothing is currently configured as
// the combat target, matching a real empty-radius runCombat call that
// simply finds nothing to fight.
func (f *fakeAgent) RunCombat(_ context.Context, radius float64, includeNeutral bool) error {
	f.mu.Lock()
	f.runCombatCalls = append(f.runCombatCalls, runCombatCall{radius: radius, includeNeutral: includeNeutral})
	if f.combatVisible {
		f.combatHealth = 0
	}
	f.mu.Unlock()
	return nil
}

// RunCombatWithPolicy mirrors RunCombat's own "actually mutates state"
// precedent — rlenv's real ActionCombat dispatch now exclusively targets
// "runcombatwithpolicy" (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md's
// "Deferred" section, closed out once the user explicitly decided
// Config.CombatIncludePlayers should be opt-in/default-false), so this is
// what ActionCombat's own tests actually exercise now; RunCombat above
// stays in place unused by any current rlenv test, mirroring how
// agent.RunCombat itself is just a convenience wrapper around
// agent.RunCombatWithPolicy in production.
func (f *fakeAgent) RunCombatWithPolicy(_ context.Context, radius float64, policy combat.TargetPolicy) error {
	f.mu.Lock()
	f.runCombatCalls = append(f.runCombatCalls, runCombatCall{radius: radius, includePlayers: policy.IncludePlayers, includeNeutral: policy.IncludeNeutral})
	if f.combatVisible {
		f.combatHealth = 0
	}
	f.mu.Unlock()
	return nil
}

// KillCreeperForGunpowder "fights" the simulated creeper by clearing
// creeperVisible and, if creeperDropsGunpowder, incrementing
// gunpowderHeldCount — mirrors RunCombat's own "actually mutates state"
// precedent so rlenv's real ActionKillCreeperForGunpowder dispatch/reward
// logic is exercised for real (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
// item 5). Errors if nothing is currently configured as the creeper
// target, matching the real method's own "not found" contract rather than
// a silent no-op (unlike RunCombat, this method always resolves one
// specific creeper, so there is no "empty radius" equivalent).
func (f *fakeAgent) KillCreeperForGunpowder(_ context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.creeperVisible {
		return false, errors.New("kill creeper: creeper not found")
	}
	f.creeperVisible = false
	if f.creeperDropsGunpowder {
		f.gunpowderHeldCount++
		return true, nil
	}
	return false, nil
}

// SpearChargeAtWithApproach "charges" the simulated spear target by
// zeroing its health (mirrors killCombatTarget's own "actually mutates
// state" precedent) — see spearTargetType's own doc comment. A no-op
// (recording the call only) if nothing is currently configured as the
// spear target, matching a real call against an untracked/vanished
// target.
func (f *fakeAgent) SpearChargeAtWithApproach(_ context.Context, targetID int32, itemName string, hold, engaged, tired time.Duration, minSpeed, minAlignment float64) error {
	f.mu.Lock()
	f.spearChargeCalls = append(f.spearChargeCalls, spearChargeCall{targetID, itemName, hold, engaged, tired, minSpeed, minAlignment})
	if f.spearVisible && targetID == f.spearEntityID {
		f.spearHealth = 0
	}
	f.mu.Unlock()
	return nil
}

// MaceSmashAtWithApproach "smashes" the simulated mace target by zeroing
// its health — mirrors SpearChargeAtWithApproach's own "actually mutates
// state" precedent. A no-op (recording the call only) if nothing is
// currently configured as the mace target, matching a real call against
// an untracked/vanished target.
func (f *fakeAgent) MaceSmashAtWithApproach(_ context.Context, targetID int32, itemName string) error {
	f.mu.Lock()
	f.maceSmashCalls = append(f.maceSmashCalls, maceSmashCall{targetID: targetID, itemName: itemName})
	if f.maceVisible && targetID == f.maceEntityID {
		f.maceHealth = 0
	}
	f.mu.Unlock()
	return nil
}

// IsMounted reports the simulated mount state — see MountEntity/
// DismountEntity's own doc comments.
func (f *fakeAgent) IsMounted() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mounted
}

// IsEquipped reports whether itemName matches heldItem — mirrors the real
// implementation's "worn or held" contract closely enough for this
// package's equip-task tests, which only ever equip one item at a time.
func (f *fakeAgent) IsEquipped(itemName string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heldItem != "" && f.heldItem == itemName
}

// FlyTo "flies" by moving the tracked position directly to (x, y, z) and
// marking the bot as gliding — mirrors MoveTo's own "actually mutates
// state" precedent (see this file's top doc comment) rather than a no-op
// stub, so rlenv's real ActionFlyTo dispatch/arrival/reward logic is
// exercised for real (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 3).
func (f *fakeAgent) FlyTo(_ context.Context, x, y, z float64) error {
	f.mu.Lock()
	f.x, f.y, f.z = x, y, z
	f.gliding = true
	f.mu.Unlock()
	return nil
}
func (f *fakeAgent) NearestPlayerInfo(context.Context, bool) (models.NearestPlayerInfo, bool) {
	return models.NearestPlayerInfo{}, false
}

// FindPlayerByName reports the simulated resolvable player only when the
// queried name matches followablePlayerName — mirrors the real contract
// deliberately: returns an error (not found=false) when the name doesn't
// resolve, matching agent.FindPlayerByName's own "not found" behavior,
// since Environment.refreshFollowTarget is specifically built to treat
// that as routine rather than fatal (docs/plans/
// RL_ACTION_SPACE_EXPANSION_III.md item 4).
func (f *fakeAgent) FindPlayerByName(_ context.Context, name string) (x, y, z float64, found bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.followablePlayerName == "" || name != f.followablePlayerName {
		return 0, 0, 0, false, errors.New("player not found")
	}
	return 0, 0, 0, true, nil
}
func (f *fakeAgent) GetPlayerAbilities() (models.PlayerAbilities, bool) {
	return models.PlayerAbilities{}, false
}
func (f *fakeAgent) GetGameMode() (models.GameMode, bool) {
	return models.GameModeSurvival, false
}
func (f *fakeAgent) SetFlying(context.Context, bool) error { return nil }

func (f *fakeAgent) StartCamFollow(context.Context, string, float64) error { return nil }
func (f *fakeAgent) StopCamFollow() error                                  { return nil }

// FindNearestBed reports the simulated bed's position, same simple
// contract as the mine-block simulation fields above - one instance,
// visible exactly when the test configured it to be.
func (f *fakeAgent) FindNearestBed(context.Context, int) (models.V3, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.bedFound {
		return models.V3{}, false, nil
	}
	return models.V3{X: f.bedX, Y: f.bedY, Z: f.bedZ}, true, nil
}

// SleepInBed records the call and returns sleepErr if the test configured
// one (simulating the server rejecting/never confirming the attempt),
// nil otherwise (simulating a successful sleep with no further state
// change - this fake has no notion of "currently sleeping" to track).
func (f *fakeAgent) SleepInBed(context.Context, models.V3) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sleepCalls++
	return f.sleepErr
}

// WakeUp just records the call - nothing downstream of it needs
// WakeUp's own effect simulated yet (there is no ActionWakeUp; see
// action.go's own doc comment on why).
func (f *fakeAgent) WakeUp(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wakeUpCalls++
	return nil
}

// GetTimeOfDay implements rlenv.TimeOfDayAgent for tests that need direct
// control over simulated time-of-day (the sleep legality gate, the
// night-to-morning reward) without a real server's own clock.
func (f *fakeAgent) GetTimeOfDay() (int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.timeOfDayTicks, f.timeOfDayKnown
}

// FindVisibleBlock reports the simulated mine block's position only when
// its current name matches blockName — mirrors the real implementation's
// contract (finds the nearest visible instance of that specific block name)
// closely enough for rlenv.Environment's dispatch/observation logic to
// exercise for real, without needing a live server.
func (f *fakeAgent) FindVisibleBlock(_ context.Context, blockName string, radius int) (x, y, z float64, found bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.findVisibleBlockCalls++
	if blockName == "minecraft:vault" {
		if !f.vaultBlockFound {
			return 0, 0, 0, false, nil
		}
		return f.vaultBlockX, f.vaultBlockY, f.vaultBlockZ, true, nil
	}
	if blockName == "minecraft:trial_spawner" {
		if !f.trialSpawnerBlockFound {
			return 0, 0, 0, false, nil
		}
		return f.trialSpawnerBlockX, f.trialSpawnerBlockY, f.trialSpawnerBlockZ, true, nil
	}
	if blockName == "minecraft:crafting_table" {
		// Handled before the chainBlocks/chainBlocksHidden branch below,
		// deliberately: chainBlocksHidden only ever simulates the chain's
		// ORE target becoming unresolved, for blind-exploration tests (see
		// TestChainMineGoToExploresBeforeOreSeenThenHomesInOnceSeen, which
		// sets it true right before the pickaxe-craft loop that this
		// FindVisibleBlock call is now also part of - added alongside
		// rlenv.Environment's own chainTableReachable, 2026-11-17). A
		// solid, already-placed table has nothing to do with the ore
		// becoming hidden, so it stays findable in chainBlocks (written by
		// PlaceBlockAt) regardless of that flag; chainBlocks==nil falls
		// back to the plain tableVisible toggle other tests already use.
		f.tableSearchRadii = append(f.tableSearchRadii, radius)
		if f.chainBlocks != nil {
			for pos, name := range f.chainBlocks {
				if name == blockName {
					return float64(pos[0]), float64(pos[1]), float64(pos[2]), true, nil
				}
			}
			return 0, 0, 0, false, nil
		}
		return 0, 0, 0, f.tableVisible, nil
	}
	if f.chainBlocks != nil {
		if !f.chainBlocksHidden {
			for pos, name := range f.chainBlocks {
				if name == blockName {
					return float64(pos[0]), float64(pos[1]), float64(pos[2]), true, nil
				}
			}
		}
		return 0, 0, 0, false, nil
	}
	if f.mineBlockHidden || f.mineBlockName == "" || f.mineBlockName != blockName {
		return 0, 0, 0, false, nil
	}
	return f.mineBlockX, f.mineBlockY, f.mineBlockZ, true, nil
}

// MineBlockAt "breaks" the simulated mine block if pos matches its current
// position, setting its name to "minecraft:air" — see mineBlockName's doc
// comment for why this actually mutates state rather than just recording
// the call.
func (f *fakeAgent) MineBlockAt(_ context.Context, pos models.V3, _ models.BlockFace) error {
	f.mu.Lock()
	f.mineBlockAtCalls++
	if f.chainBlocks != nil {
		key := [3]int{int(pos.X), int(pos.Y), int(pos.Z)}
		// Removing whatever's tracked there, not just oak_log, so a
		// ChainMine-stage episode's buried block (docs/plans/14-buried-
		// block-mining-and-memory-map.md, mc-rsi-trainer) can be "mined"
		// in this simulation too. chainDrops increments for any block, not
		// just oak_log: once Config.CollectDrops started gating mine/
		// minedBuried's own success on collected > 0 (not just the break),
		// the buried ore needed a drop to collect exactly as a log does,
		// or a ChainMine test using CollectDrops could never reach success
		// at all.
		if _, ok := f.chainBlocks[key]; ok {
			delete(f.chainBlocks, key)
			f.chainDrops++
		}
		f.mu.Unlock()
		return nil
	}
	err := f.mineBlockAtErr
	if err == nil && int(pos.X) == int(f.mineBlockX) && int(pos.Y) == int(f.mineBlockY) && int(pos.Z) == int(f.mineBlockZ) {
		f.mineBlockName = "minecraft:air"
	}
	f.mu.Unlock()
	return err
}

// BlockNameAt returns the simulated mine block's name if (ix,iy,iz) matches
// its position, "minecraft:air" otherwise — matches the real
// implementation's contract of never erroring, just reporting air for
// anywhere nothing of interest is tracked.
// Name satisfies rlenv.LiveAgent; tests that don't care which agent a log
// line names can leave f.name unset and get a fixed, recognizable value.
func (f *fakeAgent) Name() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.name == "" {
		return "fakeAgent"
	}
	return f.name
}

func (f *fakeAgent) BlockNameAt(ix, iy, iz int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.feetBlockName != "" {
		return f.feetBlockName
	}
	if f.chainBlocks != nil {
		if name, ok := f.chainBlocks[[3]int{ix, iy, iz}]; ok {
			return name
		}
		return "minecraft:air"
	}
	if f.mineBlockName != "" && ix == int(f.mineBlockX) && iy == int(f.mineBlockY) && iz == int(f.mineBlockZ) {
		return f.mineBlockName
	}
	if f.frameInteriorBlockName != "" && ix == int(f.frame.InteriorMin.X) && iy == int(f.frame.InteriorMin.Y) && iz == int(f.frame.InteriorMin.Z) {
		return f.frameInteriorBlockName
	}
	return "minecraft:air"
}

// CraftItem "crafts" the simulated target item by incrementing
// craftHeldCount by one, if itemName matches craftTargetName and
// craftIngredientsReady is set — mirrors MineBlockAt's "actually mutates
// state" precedent (see mineBlockName's doc comment) rather than being a
// no-op stub, since Environment's craft dispatch is now exercised for real
// by rlenv's own tests (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 1).
func (f *fakeAgent) CraftItem(_ context.Context, itemName string) error {
	f.mu.Lock()
	f.craftItemCalls++
	if f.chainInv != nil {
		defer f.mu.Unlock()
		return f.craftChainLocked(itemName)
	}
	err := f.craftItemErr
	if err == nil && f.craftTargetName != "" && itemName == f.craftTargetName && f.craftIngredientsReady {
		f.craftHeldCount++
	}
	f.mu.Unlock()
	return err
}

// InventoryCount returns the simulated held count of the craft target item
// if itemName matches craftTargetName, 0 otherwise — mirrors the real
// implementation's "0 for anything not tracked" contract.
func (f *fakeAgent) InventoryCount(itemName string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.chainInv != nil {
		return f.chainInv[itemName]
	}
	if f.silentPickupItem != "" && itemName == f.silentPickupItem {
		return f.silentPickupHeld
	}
	if f.craftTargetName != "" && itemName == f.craftTargetName {
		return f.craftHeldCount
	}
	if f.pickupTargetName != "" && itemName == f.pickupTargetName {
		return f.pickupHeldCount
	}
	if f.placeTargetName != "" && itemName == f.placeTargetName {
		return f.placeHeldCount
	}
	if f.pillarUpTargetName != "" && itemName == f.pillarUpTargetName {
		return f.pillarUpHeldCount
	}
	if f.mineRememberedBlockName != "" && itemName == f.mineRememberedBlockName {
		return f.mineTargetHeldCount
	}
	if itemName == "minecraft:gunpowder" {
		return f.gunpowderHeldCount
	}
	return 0
}

// Craftable reports craftIngredientsReady if itemName matches
// craftTargetName, false otherwise — mirrors the real implementation's
// "false for anything not tracked/no known recipe" contract.
func (f *fakeAgent) Craftable(itemName string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.craftTargetName != "" && itemName == f.craftTargetName && f.craftIngredientsReady
}

func (f *fakeAgent) FindAllVisibleEntitiesInSphere(context.Context, float64) ([]models.VisibleEntityInfo, error) {
	return nil, nil
}

// FindNearestVisibleItem reports the simulated pickup item regardless of
// its name — the unfiltered counterpart to FindNearestVisibleItemOfType,
// used by Config.PickupAnyItem's own tests (docs/plans/
// RL_ACTION_SPACE_EXPANSION_III.md item 1).
func (f *fakeAgent) FindNearestVisibleItem(_ context.Context, _ float64) (entityID int32, x, y, z float64, found bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.pickupItemPresent {
		return 0, 0, 0, 0, false, nil
	}
	return pickupItemEntityID, f.pickupItemX, f.pickupItemY, f.pickupItemZ, true, nil
}

// FindNearestVisibleItemOfType reports the simulated pickup item's position
// only when its name matches and it's still present — mirrors
// FindVisibleBlock's "finds the nearest visible instance of that specific
// name" contract closely enough to exercise rlenv's real dispatch/
// observation logic without a live server.
func (f *fakeAgent) FindNearestVisibleItemOfType(_ context.Context, itemName string, _ float64) (entityID int32, x, y, z float64, found bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.findItemOfTypeCalls++
	if !f.pickupItemPresent || f.pickupTargetName == "" || itemName != f.pickupTargetName {
		return 0, 0, 0, 0, false, nil
	}
	return pickupItemEntityID, f.pickupItemX, f.pickupItemY, f.pickupItemZ, true, nil
}

// pickupItemEntityID is the fixed simulated entity ID FindNearestVisibleItem/
// FindNearestVisibleItemOfType report for the simulated pickup item — also
// recognized by GetEntityHealth, so Config.PickupAnyItem's reward check
// (which asks "is this entity ID still tracked") works against the fake the
// same way it does against the real agent.
const pickupItemEntityID = 1

// --- rlenv.SeedAgent (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 4) ---

func (f *fakeAgent) SeedNearbyBlock(_ context.Context, blockName string, radius int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedNearbyBlockCalls = append(f.seedNearbyBlockCalls, seedNearbyBlockCall{blockName: blockName, radius: radius})
	return f.seedErr
}

func (f *fakeAgent) SeedCraftIngredients(_ context.Context, itemName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedCraftIngredientsCalls = append(f.seedCraftIngredientsCalls, itemName)
	return f.seedErr
}

func (f *fakeAgent) SeedStatusEffect(_ context.Context, effectName string, durationSeconds int, amplifier int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedStatusEffectCalls = append(f.seedStatusEffectCalls, seedStatusEffectCall{
		effectName: effectName, durationSeconds: durationSeconds, amplifier: amplifier,
	})
	return f.seedErr
}

// --- rlenv.ToolSeedAgent (docs/plans/14-buried-block-mining-and-memory-map.md, mc-rsi-trainer) ---

func (f *fakeAgent) SeedGiveItem(_ context.Context, itemName string, count int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedGiveItemCalls = append(f.seedGiveItemCalls, seedGiveItemCall{itemName: itemName, count: count})
	return f.seedErr
}

// fakeEnchantedToolAgent wraps fakeAgent to additionally satisfy
// rlenv.EnchantedToolSeedAgent — a separate type, not a method directly on
// fakeAgent, so existing tests using plain fakeAgent keep exercising
// DefaultEpisodeSeeder's fallback path (an agent that only implements
// ToolSeedAgent) rather than silently gaining the enchanted capability too.
type fakeEnchantedToolAgent struct {
	*fakeAgent
	seedGiveEnchantedItemCalls []seedGiveEnchantedItemCall
}

type seedGiveEnchantedItemCall struct {
	itemName     string
	enchantments map[string]int
	count        int
}

// fakeEntitySeedAgent wraps fakeAgent to additionally satisfy
// rlenv.EntitySeedAgent — same reason as fakeEnchantedToolAgent:
// existing tests using plain fakeAgent keep exercising clearRideVehicle's/
// clearAvoidMob's own "agent doesn't support this capability" no-op path
// (environment.go). Only ClearEntitiesOfType is recorded here: nothing in
// rlenv/environment_test.go currently exercises SeedEntity directly
// (Combat/Mob-Riding episode seeding goes through SeedCombatMob/
// SeedVehicle instead), so it's a minimal no-op rather than unused
// recording machinery.
type fakeEntitySeedAgent struct {
	*fakeAgent
	clearEntitiesOfTypeCalls []clearEntitiesOfTypeCall
}

type clearEntitiesOfTypeCall struct {
	x, y, z, radius int
	mobType         string
}

func (f *fakeEntitySeedAgent) SeedEntity(context.Context, string, int, string) (int32, error) {
	return 0, nil
}

func (f *fakeEntitySeedAgent) ClearEntitiesOfType(_ context.Context, x, y, z, radius int, mobType string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clearEntitiesOfTypeCalls = append(f.clearEntitiesOfTypeCalls, clearEntitiesOfTypeCall{x: x, y: y, z: z, radius: radius, mobType: mobType})
	return nil
}

// fakeBuriedTargetAgent wraps fakeAgent to additionally satisfy
// rlenv.BuriedTargetAgent — a separate type for the same reason
// fakeEnchantedToolAgent is: existing tests using plain fakeAgent keep
// exercising refreshMineBuriedExistence's own "agent doesn't support this
// capability" no-op path. exists is mutable directly by the test (not
// computed from any simulated world state) so a test can flip it mid-
// episode to simulate the buried target being destroyed.
type fakeBuriedTargetAgent struct {
	*fakeAgent
	exists                   bool
	blockExistsInRadiusCalls []blockExistsInRadiusCall
}

// fakeIngredientMemoryAgent wraps fakeAgent to additionally satisfy
// rlenv.IngredientMemoryAgent — same reason as fakeBuriedTargetAgent:
// existing tests using plain fakeAgent keep exercising
// refreshCraftIngredientMemory's own "agent doesn't support this
// capability" no-op path. pos/found/err are mutable directly by the test
// (not computed from any simulated world state) so a test can control
// exactly what NearestIngredientLocation reports.
type fakeIngredientMemoryAgent struct {
	*fakeAgent
	pos                            models.V3
	found                          bool
	err                            error
	nearestIngredientLocationCalls []string
}

func (f *fakeIngredientMemoryAgent) NearestIngredientLocation(itemName string) (models.V3, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nearestIngredientLocationCalls = append(f.nearestIngredientLocationCalls, itemName)
	return f.pos, f.found, f.err
}

// fakeMineTargetMemoryAgent wraps fakeAgent to additionally satisfy
// rlenv.MineTargetMemoryAgent — same reason as fakeIngredientMemoryAgent:
// existing tests using plain fakeAgent keep exercising
// rememberedMineTarget's own "agent doesn't support this capability"
// no-op path. pos/found/err are mutable directly by the test.
type fakeMineTargetMemoryAgent struct {
	*fakeAgent
	pos                         models.V3
	found                       bool
	err                         error
	nearestRememberedBlockCalls []string
}

func (f *fakeMineTargetMemoryAgent) NearestRememberedBlock(blockName string) (models.V3, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nearestRememberedBlockCalls = append(f.nearestRememberedBlockCalls, blockName)
	return f.pos, f.found, f.err
}

type blockExistsInRadiusCall struct {
	x, y, z   float64
	blockName string
	radius    int
}

func (f *fakeBuriedTargetAgent) BlockExistsInRadius(_ context.Context, x, y, z float64, blockName string, radius int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blockExistsInRadiusCalls = append(f.blockExistsInRadiusCalls, blockExistsInRadiusCall{x: x, y: y, z: z, blockName: blockName, radius: radius})
	return f.exists, nil
}

// fakeBlocksMinedAgent wraps fakeAgent to additionally satisfy
// rlenv.BlocksMinedCounter — same reason as fakeBuriedTargetAgent: existing
// tests using plain fakeAgent keep exercising the digProgressBonus "agent
// doesn't support this capability" no-op path. count is mutable directly
// by the test (not derived from any simulated mining action) so a test can
// bump it to simulate confirmed block breaks between Step calls.
type fakeBlocksMinedAgent struct {
	*fakeAgent
	count int64
}

func (f *fakeBlocksMinedAgent) BlocksMinedCount() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count
}

// fakeBrokenBlocksAgent wraps fakeAgent to additionally satisfy
// rlenv.BrokenBlocksReporter - same reason as fakeBuriedTargetAgent/
// fakeBlocksMinedAgent: existing tests using plain fakeAgent keep
// exercising the exact-coordinate fallback's "agent doesn't support this
// capability" no-op path. pending is appended to directly by the test
// (not derived from any simulated mining action) to queue up broken
// blocks for the next DrainBrokenBlocks call; drainCalls counts how many
// times Step actually drained, so a test can confirm draining happens
// every Step regardless of task, not just while buriedTargetActive().
type fakeBrokenBlocksAgent struct {
	*fakeAgent
	pending    []models.BrokenBlock
	drainCalls int
}

func (f *fakeBrokenBlocksAgent) DrainBrokenBlocks() []models.BrokenBlock {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drainCalls++
	drained := f.pending
	f.pending = nil
	return drained
}

// fakeRevealedBlocksAgent wraps fakeAgent to additionally satisfy
// rlenv.RevealedBlocksReporter - same reason and shape as
// fakeBrokenBlocksAgent: pending is appended to directly by the test (not
// derived from any simulated mining action) to queue up revealed blocks
// for the next DrainRevealedBlocks call; drainCalls counts how many times
// Step actually drained, so a test can confirm draining happens every
// Step regardless of task.
type fakeRevealedBlocksAgent struct {
	*fakeAgent
	pending    []models.BrokenBlock
	drainCalls int
}

func (f *fakeRevealedBlocksAgent) DrainRevealedBlocks() []models.BrokenBlock {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drainCalls++
	drained := f.pending
	f.pending = nil
	return drained
}

func (f *fakeEnchantedToolAgent) SeedGiveEnchantedItem(_ context.Context, itemName string, enchantments map[string]int, count int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedGiveEnchantedItemCalls = append(f.seedGiveEnchantedItemCalls, seedGiveEnchantedItemCall{itemName: itemName, enchantments: enchantments, count: count})
	return f.seedErr
}

// --- rlenv.ResetAgent (Config.ResetOrigin) ---

func (f *fakeAgent) TeleportTo(_ context.Context, x, y, z float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.teleportCalls = append(f.teleportCalls, teleportCall{x: x, y: y, z: z})
	if f.teleportFailFirstN > 0 {
		f.teleportFailFirstN--
		return errors.New("fakeAgent: forced transient TeleportTo failure")
	}
	if f.teleportErr != nil {
		return f.teleportErr
	}
	f.x, f.y, f.z = x, y, z
	f.posKnown = true
	return nil
}

// SendCommand satisfies models.CommandAgent (which rlenv's ResetAgent/
// seeding paths now require); the fake never needs to observe commands.
func (f *fakeAgent) SendCommand(string) error { return nil }

// restoredBlock records one RestoreBlock call.
type restoredBlock struct {
	x, y, z int
	name    string
}

// RestoreBlock satisfies rlenv.BlockRestorer, recording each call.
func (f *fakeAgent) RestoreBlock(_ context.Context, x, y, z int, blockName string) error {
	f.mu.Lock()
	f.restoredBlocks = append(f.restoredBlocks, restoredBlock{x, y, z, blockName})
	if f.chainBlocks != nil {
		if blockName == "minecraft:air" {
			delete(f.chainBlocks, [3]int{x, y, z})
		} else {
			f.chainBlocks[[3]int{x, y, z}] = blockName
		}
	}
	f.mu.Unlock()
	return nil
}

// clearedBox records one ClearAir call.
type clearedBox struct{ x1, y1, z1, x2, y2, z2 int }

// ClearAir satisfies rlenv.AreaClearer, recording each call.
func (f *fakeAgent) ClearAir(_ context.Context, x1, y1, z1, x2, y2, z2 int) error {
	f.mu.Lock()
	f.clearedBoxes = append(f.clearedBoxes, clearedBox{x1, y1, z1, x2, y2, z2})
	f.mu.Unlock()
	return nil
}

// clonedArea records one CloneArea call.
type clonedArea struct{ srcX1, srcY1, srcZ1, srcX2, srcY2, srcZ2, dstX1, dstY1, dstZ1 int }

// CloneArea satisfies rlenv.AreaCloner, recording each call.
func (f *fakeAgent) CloneArea(_ context.Context, srcX1, srcY1, srcZ1, srcX2, srcY2, srcZ2, dstX1, dstY1, dstZ1 int) error {
	f.mu.Lock()
	f.clonedAreas = append(f.clonedAreas, clonedArea{srcX1, srcY1, srcZ1, srcX2, srcY2, srcZ2, dstX1, dstY1, dstZ1})
	f.mu.Unlock()
	return nil
}

// farSeedCall records one SeedBlockAt / SeedCraftIngredientsAt call.
type farSeedCall struct {
	name    string // block or item
	x, y, z int
}

// SeedBlockAt and SeedCraftIngredientsAt satisfy rlenv.FarSeedAgent.
func (f *fakeAgent) SeedBlockAt(_ context.Context, blockName string, x, y, z int) error {
	f.mu.Lock()
	f.seedBlockAtCalls = append(f.seedBlockAtCalls, farSeedCall{blockName, x, y, z})
	if f.chainBlocks != nil {
		f.chainBlocks[[3]int{x, y, z}] = blockName
	}
	f.mu.Unlock()
	return nil
}

func (f *fakeAgent) SeedCraftIngredientsAt(_ context.Context, itemName string, x, y, z int) error {
	f.mu.Lock()
	f.seedCraftAtCalls = append(f.seedCraftAtCalls, farSeedCall{itemName, x, y, z})
	f.mu.Unlock()
	return nil
}

// CollectNearbyItems makes fakeAgent a models.ItemCollector; it only records
// that a collect was asked for.
func (f *fakeAgent) CollectNearbyItems(context.Context, float64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collectDropsCalls++
	if f.silentPickupItem != "" && f.silentPickupCount != 0 {
		f.silentPickupHeld += f.silentPickupCount
		f.silentPickupCount = 0
	}
	if f.collectNearbyItemsFail {
		return 0, nil
	}
	if f.chainInv != nil {
		n := f.chainDrops
		f.chainInv["minecraft:oak_log"] += n
		f.chainDrops = 0
		return n, nil
	}
	return 1, nil
}

// CollectNearbyItemsAt makes fakeAgent a models.ItemCollectorAt - see
// collectAtWantAnchor's own doc comment for what it simulates.
func (f *fakeAgent) CollectNearbyItemsAt(_ context.Context, anchor models.V3, _ float64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collectAtCalls++
	if f.collectAtWantAnchor == nil {
		return 0, nil
	}
	want := *f.collectAtWantAnchor
	if anchor.X == want.X && anchor.Y == want.Y && anchor.Z == want.Z {
		return f.collectAtResult, nil
	}
	return 0, nil
}

// craftChainLocked applies the real recipes the chain uses; the caller holds mu.
func (f *fakeAgent) craftChainLocked(item string) error {
	take := func(name string, n int) bool {
		if f.chainInv[name] < n {
			return false
		}
		f.chainInv[name] -= n
		return true
	}
	switch item {
	case "minecraft:oak_planks":
		if !take("minecraft:oak_log", 1) {
			return errors.New("missing ingredient: log")
		}
		f.chainInv[item] += 4
	case "minecraft:crafting_table":
		if !take("minecraft:oak_planks", 4) {
			return errors.New("missing ingredient: planks")
		}
		f.chainInv[item]++
	case "minecraft:stick":
		if !take("minecraft:oak_planks", 2) {
			return errors.New("missing ingredient: planks")
		}
		f.chainInv[item] += 4
	case "minecraft:bowl", "minecraft:chest", "minecraft:wooden_pickaxe":
		if !f.chainTablePlacedLocked() {
			return errors.New("no crafting table found within 32 blocks")
		}
		cost := map[string]int{"minecraft:bowl": 3, "minecraft:chest": 8, "minecraft:wooden_pickaxe": 3}[item]
		if item == "minecraft:wooden_pickaxe" && f.chainInv["minecraft:stick"] < 2 {
			return errors.New("missing ingredient: sticks")
		}
		if !take("minecraft:oak_planks", cost) {
			return errors.New("missing ingredient: planks")
		}
		if item == "minecraft:wooden_pickaxe" {
			f.chainInv["minecraft:stick"] -= 2
		}
		f.chainInv[item]++
	default:
		return errors.New("unknown recipe " + item)
	}
	return nil
}

func (f *fakeAgent) chainTablePlacedLocked() bool {
	for _, name := range f.chainBlocks {
		if name == "minecraft:crafting_table" {
			return true
		}
	}
	return false
}

// PlaceHeldBlock makes fakeAgent a models.BlockPlacer: it puts the table
// one block +Z of the bot, unless failNextPlace asks for a failure.
func (f *fakeAgent) PlaceHeldBlock(_ context.Context, itemName string) (models.V3, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNextPlace {
		f.failNextPlace = false
		return models.V3{}, errors.New("the block never appeared")
	}
	if f.chainInv == nil {
		// Standalone mode (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
		// item 2) — chainBlocks bookkeeping doesn't apply outside a chain
		// episode, so this only needs to move the held count, which is
		// all the standalone reward check (InventoryCount decrease) reads.
		if f.placeTargetName == "" || itemName != f.placeTargetName || f.placeHeldCount == 0 {
			return models.V3{}, errors.New("none in the inventory")
		}
		f.placeHeldCount--
		return models.V3{X: f.x, Y: f.y, Z: f.z + 1}, nil
	}
	if f.chainInv[itemName] == 0 {
		return models.V3{}, errors.New("none in the inventory")
	}
	f.chainInv[itemName]--
	cell := [3]int{int(f.x), int(f.y), int(f.z) + 1}
	f.chainBlocks[cell] = itemName
	if f.placeThenFail {
		f.placeThenFail = false
		return models.V3{}, errors.New("the block never appeared")
	}
	return models.V3{X: float64(cell[0]), Y: float64(cell[1]), Z: float64(cell[2])}, nil
}

// PlaceBlockAt makes fakeAgent satisfy models.CommandAgent's PlaceBlockAt:
// records itemName at pos in the same chainBlocks bookkeeping PlaceHeldBlock
// uses, unless failNextPlace asks for a failure. No test currently exercises
// arbitrary-position placement (fakeAgent's existing callers only use
// PlaceHeldBlock's bot-relative placement), so this is a minimal, honest
// stub to satisfy the interface rather than a fully-modeled implementation.
func (f *fakeAgent) PlaceBlockAt(_ context.Context, pos models.V3, itemName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNextPlace {
		f.failNextPlace = false
		return errors.New("the block never appeared")
	}
	if f.chainInv == nil || f.chainInv[itemName] == 0 {
		return errors.New("none in the inventory")
	}
	f.chainInv[itemName]--
	cell := [3]int{int(pos.X), int(pos.Y), int(pos.Z)}
	f.chainBlocks[cell] = itemName
	return nil
}

// PillarUp implements models.CommandAgent: no test currently exercises
// pillar-jumping specifically, so this is a minimal simulation - consume
// one itemName from the same chainInv map PlaceBlockAt already uses, and
// move the fake straight up by one block on success, mirroring the real
// agent/pillar.go implementation's own net effect.
func (f *fakeAgent) PillarUp(_ context.Context, itemName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.chainInv != nil {
		if f.chainInv[itemName] == 0 {
			return errors.New("none in the inventory")
		}
		f.chainInv[itemName]--
		f.y++
		return nil
	}
	if f.pillarUpTargetName == "" || itemName != f.pillarUpTargetName || f.pillarUpHeldCount == 0 {
		return errors.New("none in the inventory")
	}
	f.pillarUpHeldCount--
	f.y++
	return nil
}

// BuildStructure makes fakeAgent satisfy models.CommandAgent's
// BuildStructure. No test currently exercises it (nothing in rlenv drives
// structure loading), so this is a minimal stub - not a fake file loader -
// that simply reports no file support, satisfying the interface without
// pretending to implement behavior nothing here exercises or verifies.
func (f *fakeAgent) BuildStructure(_ context.Context, _ string, _ models.V3) (models.BuildStructureResult, error) {
	return models.BuildStructureResult{}, errors.New("fakeAgent does not support BuildStructure")
}

// FindPortalFrame reports frame/frameFound, mirroring FindNearestPortal's
// own shape exactly.
func (f *fakeAgent) FindPortalFrame(context.Context, int) (models.PortalFrame, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.frameFound {
		return models.PortalFrame{}, false, nil
	}
	return f.frame, true, nil
}

// LightPortalFrame records the call and returns lightPortalFrameErr if the
// test configured one (simulating the ignition never confirming), nil
// otherwise (simulating a successful ignition - this fake has no notion of
// "currently lit" to track beyond what the test mutates directly on frame).
// Mirrors UsePortalAt's own shape exactly.
func (f *fakeAgent) LightPortalFrame(context.Context, models.PortalFrame) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lightPortalFrameCalls++
	if f.lightPortalFrameErr == nil {
		f.frameInteriorBlockName = "minecraft:nether_portal"
	}
	return f.lightPortalFrameErr
}

// LightPortal mirrors the real agent's own shape: resolve via
// FindPortalFrame, then delegate to LightPortalFrame. Simulated, not
// stubbed out, now that ActionLightPortal actually dispatches through this
// path (see refreshPortalFrameTarget/resolveDispatch).
func (f *fakeAgent) LightPortal(ctx context.Context, maxDistance int) error {
	frame, found, err := f.FindPortalFrame(ctx, maxDistance)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("no portal frame found")
	}
	return f.LightPortalFrame(ctx, frame)
}

// UsePortal mirrors the real agent's own shape: resolve via
// FindNearestPortal, then delegate to UsePortalAt. Simulated, not stubbed
// out, now that ActionUsePortal actually dispatches through this path
// (see refreshPortalTarget/resolveDispatch).
func (f *fakeAgent) UsePortal(ctx context.Context, maxDistance int) error {
	pos, found, err := f.FindNearestPortal(ctx, maxDistance)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no portal block found within %d blocks", maxDistance)
	}
	return f.UsePortalAt(ctx, pos)
}

// FindNearestPortal reports portalX/Y/Z/portalFound, mirroring
// FindNearestBed's own shape exactly.
func (f *fakeAgent) FindNearestPortal(context.Context, int) (models.V3, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.portalFound {
		return models.V3{}, false, nil
	}
	return models.V3{X: f.portalX, Y: f.portalY, Z: f.portalZ}, true, nil
}

// UsePortalAt records the call and returns usePortalAtErr if the test
// configured one (simulating the dimension never changing), nil otherwise
// (simulating a successful transfer with no further state change - this
// fake has no notion of "currently in a different dimension" to track).
// Mirrors SleepInBed's own shape exactly.
func (f *fakeAgent) UsePortalAt(context.Context, models.V3) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.usePortalAtCalls++
	return f.usePortalAtErr
}

// GetBlockPropertiesAt reports blockProperties[{ix,iy,iz}] if the test
// configured one, else not-loaded (nil, false) - mirrors BlockNameAt's
// own "unconfigured means air/not-found" default.
func (f *fakeAgent) GetBlockPropertiesAt(ix, iy, iz int) (map[string]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blockProperties == nil {
		return nil, false
	}
	props, ok := f.blockProperties[[3]int{ix, iy, iz}]
	return props, ok
}

// UnlockVaultAt records pos and returns unlockVaultAtErr if the test
// configured one, nil otherwise - mirrors UsePortalAt's own shape.
func (f *fakeAgent) UnlockVaultAt(_ context.Context, pos models.V3) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlockVaultAtCalls = append(f.unlockVaultAtCalls, pos)
	return f.unlockVaultAtErr
}

// GetDimension reports dimensionTypeID/dimensionName/dimensionInitialized
// - defaults to the Overworld, uninitialized, same as a real agent before
// its first Login/Respawn, but settable so a test can simulate a
// dimension change for portalRewardBonus's own reward check (reward.go).
func (f *fakeAgent) GetDimension() (dimensionTypeID int32, dimensionName string, initialized bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dimensionTypeID, f.dimensionName, f.dimensionInitialized
}

// ClearInventory and ClearDroppedItems make fakeAgent a rlenv.ChainSeedAgent.
func (f *fakeAgent) ClearInventory(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clearedInventory++
	if f.chainInv != nil {
		for k := range f.chainInv {
			delete(f.chainInv, k)
		}
	}
	return nil
}

func (f *fakeAgent) ClearDroppedItems(_ context.Context, x, y, z, radius int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clearedDropAreas = append(f.clearedDropAreas, [4]int{x, y, z, radius})
	f.chainDrops = 0
	return nil
}
