package rlenv

import (
	"math"

	"github.com/reallyoldfogie/cRL-go/pkg/actorcritic"
	"github.com/reallyoldfogie/cRL-go/pkg/rl"
	"github.com/reallyoldfogie/mc-agent/inventoryobs"
)

// observationSize is the fixed length of every rl.Observation this package
// produces (Environment.ObservationSize). Feature layout — this is a fixed
// contract with whatever policy network is trained against it (see
// RL_POLICY_INTEGRATION_PLAN.md item 2's note that this layout must be
// documented alongside the builder):
//
//	index 0: dx   — targetX - current X (blocks)
//	index 1: dy   — targetY - current Y (blocks)
//	index 2: dz   — targetZ - current Z (blocks)
//	index 3: yaw  — current yaw, degrees
//	index 4: pitch — current pitch, degrees
//	index 5: health
//	index 6: food level
//	index 7: food saturation
//	index 8: healthKnown — 1.0 if a HealthChange event has been observed
//	         yet, 0.0 otherwise. Without this, an unknown health reads as
//	         health=0 (the zero value), which is indistinguishable from
//	         "dead" — this bit exists specifically to avoid that ambiguity,
//	         not as speculative extra state.
//	index 9:  mineDx — nearest visible Config.MineTargetBlock instance's
//	          X minus current X (blocks); 0 if not visible/not configured.
//	index 10: mineDy — same, Y.
//	index 11: mineDz — same, Z.
//	index 12: mineVisible — 1.0 if Config.MineTargetBlock is set and a
//	          visible instance was found this step (see
//	          Environment.resolveMineTarget), 0.0 otherwise. Gates
//	          mineDx/Dy/Dz the same way healthKnown gates health: "no
//	          target visible" must not be misread as "target is exactly
//	          here" (mineDx=mineDy=mineDz=0 is also each field's zero
//	          value).
//	index 13: craftReady — 1.0 if Config.CraftTargetItem is set and its
//	          recipe currently looks assembleable from held ingredients
//	          (see LiveAgent.Craftable — an approximate signal, not a
//	          guarantee), 0.0 otherwise. Plays the same role for the craft
//	          task that mineVisible plays for mine: crafting has no natural
//	          position/distance to encode (both the 2x2 grid and an opened
//	          table are reachable from wherever the bot stands, once
//	          CraftItem itself handles locating a table if one's needed),
//	          so "does this look worth attempting" is the useful signal
//	          instead — see docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 1c.
//
//	index 14: goalGoToActive — 1.0 if ActionGoToTarget is legal this
//	          episode (!Config.GoToTargetDisabled), 0.0 otherwise.
//	index 15: goalMineActive — 1.0 if ActionMine is legal this episode
//	          (Config.MineTargetBlock set), 0.0 otherwise. Reflects whether
//	          mining is this episode's *task*, not whether a target is
//	          currently *visible* — that's index 12 (mineVisible)'s job;
//	          the two differ whenever MineTargetBlock is configured but
//	          nothing happens to be in view right now.
//	index 16: goalCraftActive — 1.0 if ActionCraft is legal this episode
//	          (Config.CraftTargetItem set), 0.0 otherwise. Same
//	          active-vs-ready distinction as goalMineActive above, against
//	          index 13 (craftReady).
//
//	index 17: chainLogs — oak logs held, / 8 when normalized.
//	index 18: chainPlanks — oak planks held, / 8 when normalized.
//	index 19: chainTables — crafting tables held (not placed), / 8 when normalized.
//	index 20: chainTablePlaced — 1.0 if this chain episode has placed its table.
//
//	index 21: unknownDx — nearest not-yet-entered horizontal quadrant
//	          around this episode's mine-search anchor
//	          (Environment.exploredQuadrants), X minus current X (blocks);
//	          0 if not applicable (see unknownValid below).
//	index 22: unknownDy — same, Y.
//	index 23: unknownDz — same, Z.
//	index 24: unknownValid — 1.0 if blind search is active this episode
//	          (Environment.blindSearchActive(): Config.MineTargetBuried,
//	          ChainStage==ChainMine, UnlockVaultSearchRadius>0, or
//	          TrialSpawnerSearchRadius>0 - generalized off its original
//	          mine_buried/chain_mine-only gate, docs/plans/32-cross-task-
//	          exploration-and-search.md, mc-rsi-trainer, local/untracked),
//	          the real target hasn't been found yet
//	          (blindSearchTargetFound(): mineVisible/index 12's persistent
//	          cousin mineEverSeen, or vaultVisible/trialSpawnerVisible, is
//	          still false — once true, a sharper task-specific signal is
//	          available and this goes back to 0), and at least one
//	          quadrant is still unexplored; 0.0 otherwise. Gates
//	          unknownDx/Dy/Dz the same way mineVisible gates mineDx/Dy/Dz:
//	          "nothing left to explore, or not this episode's problem"
//	          must not be misread as "the unexplored region is exactly
//	          here" (all-zero is also each field's own zero value). Exists
//	          because mine_buried/chain_mine (and now unlock_vault/
//	          trial_spawner_clear[_ominous]) give the policy literally
//	          nothing — no observation signal and (see reward.go) no
//	          reward gradient either — until the target is glimpsed purely
//	          by chance; see docs/plans/14-buried-block-mining-and-memory-
//	          map.md's option 2 in mc-rsi-trainer, and exploredOctants' own
//	          doc comment for why this is a coarse, downward-biased
//	          4-quadrant signal rather than a true per-cell visibility
//	          grid.
//
//	index 25: isNight — 1.0 if the world's current time of day falls
//	          within vanilla's own sleep-allowed window
//	          (Environment.sleepWindowActive — see refreshTimeOfDay),
//	          0.0 otherwise (including "not yet known," same convention
//	          as healthKnown: an unknown time of day must not read as
//	          "definitely not night"). Deliberately the exact same signal
//	          ActionSleep's own legality gate uses (action.go), not a
//	          separately-computed "looks dark" approximation - a policy's
//	          own perception of "is this a reasonable moment to try
//	          sleeping" must never disagree with whether sleeping is
//	          actually legal this step.
//	index 26: timeUntilDawn — ticks remaining until the world clock wraps
//	          to day (tick 0), 0 if time of day isn't known yet. Lets a
//	          policy anticipate the window closing rather than only
//	          reacting to isNight's own step-boundary flip.
//	index 27: bedDx — nearest visible bed's X minus current X (blocks);
//	          0 if not visible/not configured (Config.SleepSearchRadius
//	          <= 0) - mirrors mineDx's exact shape.
//	index 28: bedDy — same, Y.
//	index 29: bedDz — same, Z.
//	index 30: bedVisible — 1.0 if Config.SleepSearchRadius > 0 and a
//	          visible bed was found this step (Environment.sleepVisible,
//	          see refreshSleepTarget), 0.0 otherwise. Gates bedDx/Dy/Dz
//	          the same way mineVisible gates mineDx/Dy/Dz.
//
// indices 25-30 are new relative to the 25-length observation every
// currently-checkpointed policy was trained against (see
// docs/plans/SLEEP_ACTION_PLAN.md, local/untracked) - no exception from
// this length's own breaking-change rule below.
//
// indices 17-20 are the multi-step chain block (Config.ChainStage,
// docs/plans/12 in mc-rsi-trainer): all zero outside chain episodes, so
// every other task's observation differs from before only by four trailing
// zeros. The action space also grew by one (ActionPlace); together they
// change the checkpoint environment ID, so old checkpoints are refused
// rather than misread.
//
//	index 31: equipReady — 1.0 if Config.EquipTargetItem is set and
//	          currently equipped (see LiveAgent.IsEquipped), 0.0 otherwise.
//	          Plays the same role for the equip task that craftReady plays
//	          for craft: no position/distance to encode (an item equips
//	          from wherever it is in the inventory), so "is the task already
//	          done" is the useful signal instead — see
//	          docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 1.
//	index 32: goalEquipActive — 1.0 if ActionEquip/ActionUseItem are legal
//	          this episode (Config.EquipTargetItem set), 0.0 otherwise.
//	          Same active-vs-ready distinction as goalMineActive/
//	          goalCraftActive (indices 15-16) have against their own ready
//	          bits, kept here as a trailing pair instead of inside the
//	          original indices 9-16 block since no trained checkpoint
//	          existed yet to make reordering worth avoiding — appending was
//	          simpler and matches how the chain block (17-20) itself was
//	          appended rather than interleaved.
//
//	index 33: pickupDx — nearest visible instance of Config.PickupTargetItem
//	          (resolved via LiveAgent.FindNearestVisibleItemOfType) minus
//	          current X (blocks); 0 if not visible/not configured.
//	index 34: pickupDy — same, Y.
//	index 35: pickupDz — same, Z.
//	index 36: pickupVisible — 1.0 if Config.PickupTargetItem is set and a
//	          visible instance was found this step, 0.0 otherwise. Mirrors
//	          mineVisible's role exactly (indices 9-12) — gates pickupDx/
//	          Dy/Dz the same way, and also doubles as ActionPickUpItem's
//	          legality/mask condition (see action.go's actionLegal), same
//	          dual role mineVisible already plays for ActionMine.
//	index 37: goalPickupActive — 1.0 if ActionPickUpItem is legal this
//	          episode (Config.PickupTargetItem set), 0.0 otherwise. Same
//	          active-vs-ready distinction goalMineActive/goalCraftActive
//	          have against their own ready bits (docs/plans/
//	          RL_ACTION_SPACE_EXPANSION_II.md Phase 2).
//
//	index 38: flyDx — Environment.flyTargetX minus current X (blocks); 0
//	          if Config.FlyTargetActive is false. Unlike mineDx/pickupDx,
//	          always non-zero while active — the flight target is a fixed
//	          point, not something that can be "not currently visible."
//	index 39: flyDy — same, Y. Informational only (altitude difference) —
//	          see Config.FlyTargetOffset's own doc comment on why Y never
//	          drives arrival.
//	index 40: flyDz — same, Z.
//	index 41: isFlying — 1.0 if LiveAgent.IsGliding() reports elytra-
//	          gliding physics currently active, 0.0 otherwise. Reflects
//	          real bot state unconditionally (not gated on
//	          Config.FlyTargetActive) — the bot could be gliding for
//	          reasons unrelated to this episode's own task, and hiding
//	          that would make the observation lie about physical reality.
//	index 42: hasElytra — 1.0 if LiveAgent.IsEquipped("minecraft:elytra"),
//	          0.0 otherwise. Same "real state, ungated" reasoning as
//	          isFlying above.
//	index 43: goalFlyActive — 1.0 if Config.FlyTargetActive, 0.0
//	          otherwise. Same role as goalPickupActive/goalEquipActive
//	          above (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 3).
//
//	index 44: rideDx — nearest visible instance of Config.RideVehicleType
//	          (resolved via LiveAgent.FindNearestVisibleEntityOfType)
//	          minus current X (blocks); 0 if not visible/not configured.
//	index 45: rideDy — same, Y.
//	index 46: rideDz — same, Z.
//	index 47: rideVisible — 1.0 if Config.RideVehicleType is set and a
//	          visible instance was found this step, 0.0 otherwise. Mirrors
//	          mineVisible's dual role exactly — gates rideDx/Dy/Dz and
//	          doubles as ActionMount's legality/mask condition.
//	index 48: isMounted — 1.0 if LiveAgent.IsMounted(), 0.0 otherwise.
//	          Reflects real bot state unconditionally (not gated on
//	          Config.RideVehicleType), same reasoning as isFlying/
//	          hasElytra above.
//	index 49: goalRideActive — 1.0 if Config.RideVehicleType is set, 0.0
//	          otherwise. Same role as goalFlyActive/goalPickupActive above
//	          (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 4).
//
//	index 50: combatDx — nearest visible instance of
//	          Config.CombatTargetMobType (resolved via
//	          LiveAgent.FindNearestVisibleEntityOfType) minus current X
//	          (blocks); 0 if not visible/not configured.
//	index 51: combatDy — same, Y.
//	index 52: combatDz — same, Z.
//	index 53: combatTargetHealth — the resolved target's last-known
//	          health (LiveAgent.GetEntityHealth), 0 if not visible/not
//	          configured. Gated the same way mineDx/Dy/Dz are, not
//	          reported unconditionally like isFlying/hasElytra: unlike
//	          those (real bot state, always meaningful), a target's
//	          health is meaningless with no resolved target to attach it
//	          to. The bot's OWN health is already index 5 — this is only
//	          the opponent's.
//	index 54: combatVisible — 1.0 if Config.CombatTargetMobType is set and
//	          a visible instance was found this step, 0.0 otherwise.
//	          Mirrors mineVisible's dual role — gates combatDx/Dy/Dz/
//	          combatTargetHealth and doubles as ActionCombat's legality/
//	          mask condition.
//	index 55: goalCombatActive — 1.0 if Config.CombatTargetMobType is set,
//	          0.0 otherwise. Same role as goalRideActive/goalFlyActive
//	          above (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 5).
//
//	index 56: placeReady — 1.0 if Environment.placeStandaloneReady()
//	          (Config.PlaceTargetItem set, outside a chain episode, and
//	          currently held), 0.0 otherwise. Plays the same role for
//	          standalone placement that craftReady plays for craft — no
//	          position/distance to encode, so "is this attemptable right
//	          now" is the useful signal (docs/plans/
//	          RL_ACTION_SPACE_EXPANSION_III.md item 2).
//	index 57: goalPlaceStandaloneActive — 1.0 if Config.PlaceTargetItem is
//	          set and Config.ChainStage == 0, 0.0 otherwise. Same
//	          active-vs-ready distinction as goalCraftActive/craftReady.
//
//	index 58: followTargetVisible — 1.0 if Config.FollowTargetPlayerName is
//	          set and currently resolvable (CommandAgent.FindPlayerByName),
//	          0.0 otherwise. Mirrors mineVisible's dual role — doubles as
//	          ActionFollow's legality/mask condition. No position features
//	          accompany this (unlike mine/pickup/ride/combat): the target's
//	          own position isn't something the policy acts on directly once
//	          following/manager.go takes over (docs/plans/
//	          RL_ACTION_SPACE_EXPANSION_III.md item 4).
//	index 59: isFollowing — 1.0 if CommandAgent.IsFollowing(), 0.0
//	          otherwise. Reflects real bot state unconditionally (not
//	          gated on Config.FollowTargetPlayerName), same reasoning as
//	          isFlying/hasElytra/isMounted above.
//	index 60: goalFollowActive — 1.0 if Config.FollowTargetPlayerName is
//	          set, 0.0 otherwise. Same role as goalRideActive/
//	          goalCombatActive above.
//
//	index 61: creeperDx — nearest visible creeper's X minus current X
//	          (blocks); 0 if not visible/Config.CreeperGunpowderActive is
//	          false. Unlike CombatTargetMobType, there is no mob-type
//	          field: the search is always for "minecraft:creeper" (see
//	          Config.CreeperGunpowderActive's own doc comment).
//	index 62: creeperDy — same, Y.
//	index 63: creeperDz — same, Z.
//	index 64: creeperVisible — 1.0 if Config.CreeperGunpowderActive is
//	          true and a visible creeper was found this step, 0.0
//	          otherwise. Mirrors combatVisible's dual role — gates
//	          creeperDx/Dy/Dz and doubles as
//	          ActionKillCreeperForGunpowder's legality/mask condition.
//	index 65: goalCreeperGunpowderActive — 1.0 if
//	          Config.CreeperGunpowderActive is true, 0.0 otherwise. Same
//	          role as goalCombatActive/goalRideActive above (docs/plans/
//	          RL_ACTION_SPACE_EXPANSION_III.md item 5).
//
//	index 66: spearDx — nearest visible instance of
//	          Config.SpearChargeTargetMobType (resolved via
//	          LiveAgent.FindNearestVisibleEntityOfType) minus current X
//	          (blocks); 0 if not visible/not configured.
//	index 67: spearDy — same, Y.
//	index 68: spearDz — same, Z.
//	index 69: spearVisible — 1.0 if Config.SpearChargeTargetMobType is set
//	          and a visible instance was found this step, 0.0 otherwise.
//	          Mirrors combatVisible's dual role — gates spearDx/Dy/Dz and
//	          doubles as ActionSpearChargeWithApproach's legality/mask
//	          condition.
//	index 70: goalSpearChargeActive — 1.0 if
//	          Config.SpearChargeTargetMobType is set, 0.0 otherwise. Same
//	          role as goalCombatActive above (docs/plans/
//	          RL_ACTION_SPACE_EXPANSION_III.md item 6).
//
//	index 71: maceDx — nearest visible instance of
//	          Config.MaceSmashTargetMobType (resolved via
//	          LiveAgent.FindNearestVisibleEntityOfType) minus current X
//	          (blocks); 0 if not visible/not configured.
//	index 72: maceDy — same, Y.
//	index 73: maceDz — same, Z.
//	index 74: maceVisible — 1.0 if Config.MaceSmashTargetMobType is set
//	          and a visible instance was found this step, 0.0 otherwise.
//	          Mirrors spearVisible's dual role — gates maceDx/Dy/Dz and
//	          doubles as ActionMaceSmashWithApproach's legality/mask
//	          condition.
//	index 75: goalMaceSmashActive — 1.0 if Config.MaceSmashTargetMobType
//	          is set, 0.0 otherwise. Same role as goalSpearChargeActive
//	          above (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 7).
//	index 76: portalDx — nearest visible nether_portal/end_portal/
//	          end_gateway (resolved via LiveAgent.FindNearestPortal) minus
//	          current X (blocks); 0 if not visible/not configured.
//	index 77: portalDy — same, Y.
//	index 78: portalDz — same, Z.
//	index 79: portalVisible — 1.0 if Config.PortalSearchRadius > 0 and a
//	          visible portal was found this step (Environment.portalVisible,
//	          see refreshPortalTarget), 0.0 otherwise. Gates portalDx/Dy/Dz
//	          and doubles as ActionUsePortal's legality/mask condition —
//	          same dual role as bedVisible/mineVisible.
//	index 80: goalPortalActive — 1.0 if Config.PortalSearchRadius > 0,
//	          0.0 otherwise. Same role as goalMaceSmashActive above
//	          (docs/plans/NETHER_END_PORTAL_TRANSFER_PLAN.md, local/untracked,
//	          Phase 7's rlenv follow-up).
//	index 81: frameDx — nearest visible unlit portal frame's ignition
//	          block (resolved via LiveAgent.FindPortalFrame) minus current
//	          X (blocks); 0 if not visible/not configured.
//	index 82: frameDy — same, Y.
//	index 83: frameDz — same, Z.
//	index 84: frameVisible — 1.0 if Config.LightPortalSearchRadius > 0 and
//	          a frame was found this step (Environment.portalFrameVisible,
//	          see refreshPortalFrameTarget), 0.0 otherwise. Gates
//	          frameDx/Dy/Dz and doubles as ActionLightPortal's
//	          legality/mask condition — same dual role as portalVisible.
//	index 85: goalFrameActive — 1.0 if Config.LightPortalSearchRadius > 0,
//	          0.0 otherwise. Same role as goalPortalActive above.
//
// indices 14-16 are this environment's goal-conditioning block
// (../mc-rsi-trainer/docs/plans/06-per-episode-task-selection-and-goal-conditioning.md):
// a multi-hot (not strictly one-hot — see Config.TaskSelector's own doc
// comment on why more than one task can be simultaneously active) signal
// telling a policy which task(s) this specific episode is actually about,
// as opposed to indices 0-13's always-present *per-task* numeric signals
// (dx/dy/dz, mineDx/Dy/Dz, mineVisible, craftReady), which exist and are
// non-zero whenever their task happens to be configured/visible,
// regardless of whether Config.TaskSelector chose that task as this
// episode's actual goal. Mirrors cRL-go's own subgoal-one-hot observation
// augmentation (pkg/hierarchical/augment.go, see
// docs/plans/11-hierarchical-meta-controller-and-subpolicies.md) rather
// than inventing a new encoding — this repo's task generator and this
// package's own observation builder are the two writers of the same kind
// of goal block, per ../mc-rsi-trainer/docs/plans/00's explicit
// instruction not to invent a separate curriculum-only encoding. No
// additional numeric parameters are appended beyond the three
// active-flags themselves (unlike a from-scratch goal-conditioning
// design might need): every numeric parameter goal-conditioning would
// otherwise want (target distance, mine-target position, ...) already
// exists in indices 0-13, since this environment's observation was
// already fully per-task before this block was added — the only thing
// actually missing was "which of these is the real goal," which a
// three-bit flag answers completely on its own.
//
// mineDx/Dy/Dz/mineVisible/craftReady (and now goalGoToActive/
// goalMineActive/goalCraftActive) are present in every observation this
// package produces, whether or not the episode's Config sets
// MineTargetBlock/CraftTargetItem, and regardless of which action was
// actually dispatched a given step — mirrors how dx/dy/dz always reflect
// the GoToTarget target even on steps that dispatch ActionWait, not only
// on ActionGoToTarget steps. MineTargetBlock/CraftTargetItem are this
// environment's second and third tasks, layered onto the existing "reach a
// point" one rather than replacing it (all three can be configured on the
// same instance; see task.go). See doc.go.
//
// Growing this length (always by appending, never by changing an existing
// index) is no longer a forced cold start: cmd/rl-train's own
// "mc-agent-rlenv:actions=%d:obs=%d" EnvironmentID already derives from
// ObservationSize()/ActionSpace() directly, so it picks up a change here
// with no separate version bump, and a checkpoint resume path that uses
// actorcritic.LoadExpanding/RecurrentLoadExpanding (cRL-go/pkg/actorcritic/
// expand.go — both cmd/rsi-train and pkg/lineage already do) transparently
// zero-pads the old Params' new input columns/output rows to the new
// shape instead of rejecting the file, preserving every existing learned
// weight. A plain Load/RecurrentLoad call still rejects a shape mismatch
// outright, so this only holds for call sites that actually use the
// Expanding variants. Indices
// 21-24 (unknownDx/Dy/Dz/unknownValid) are new relative to the 21-length
// observation every currently-checkpointed policy was trained against —
// no exception from this length's own rule. Indices 31-75 are
// rl-action-space-expansion-ii's own block (equip through mace smash),
// shifted from that branch's own 21-65 numbering to make room for the
// buried-target exploration (21-24) and Sleep (25-30) blocks already on
// master when it merged. Index 76-80 (portalDx/Dy/Dz/portalVisible/
// goalPortalActive) is ActionUsePortal's own block, appended the same way
// rl-action-space-expansion-ii's block was.
//
//	index 86: craftIngredientDx — Environment.craftIngredientX minus
//	          current X (blocks); 0 if not valid (see craftIngredientValid
//	          below). Unlike mineDx/pickupDx/etc., the source position
//	          isn't anything currently visible — it's a remembered,
//	          not-yet-reserved sighting the persistent world-memory store
//	          (docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md) holds for some
//	          ingredient in Config.CraftTargetItem's own dependency chain
//	          (LiveAgent.NearestIngredientLocation, via
//	          rlenv.IngredientMemoryAgent), refreshed by
//	          Environment.refreshCraftIngredientMemory. Always 0 unless
//	          Config.UseCraftIngredientMemory is explicitly set — see that
//	          field's own doc comment (task.go) for why this defaults off
//	          rather than firing automatically whenever a world-memory
//	          store happens to be attached.
//	index 87: craftIngredientDy — same, Y.
//	index 88: craftIngredientDz — same, Z.
//	index 89: craftIngredientValid — 1.0 if Config.UseCraftIngredientMemory
//	          is true, CraftTargetItem is set, craftReady (index 13) is
//	          currently false, and a remembered-and-unreserved ingredient
//	          location was actually found this step; 0.0 otherwise. Gates
//	          craftIngredientDx/Dy/Dz the same way mineVisible gates
//	          mineDx/Dy/Dz — "nothing remembered (or not looking)" must not
//	          be misread as "it's exactly here."
//
//	index 90: placeIngredientDx — Environment.placeIngredientX minus
//	          current X (blocks); 0 if not valid (see placeIngredientValid
//	          below). craftIngredientDx's exact counterpart for the
//	          standalone-placement task: a remembered, not-yet-reserved
//	          sighting of Config.PlaceTargetItem itself (it has no
//	          ingredient chain of its own in the common case — see
//	          IngredientMemoryAgent's own doc comment), refreshed by
//	          Environment.refreshPlaceIngredientMemory. Always 0 unless
//	          Config.UsePlaceIngredientMemory is explicitly set, same
//	          "defaults off" reasoning as craftIngredientDx.
//	index 91: placeIngredientDy — same, Y.
//	index 92: placeIngredientDz — same, Z.
//	index 93: placeIngredientValid — 1.0 if Config.UsePlaceIngredientMemory
//	          is true, ChainStage == 0, PlaceTargetItem is set, placeReady
//	          (index 56) is currently false, and a remembered-and-
//	          unreserved location was actually found this step; 0.0
//	          otherwise. Gates placeIngredientDx/Dy/Dz the same way
//	          craftIngredientValid gates craftIngredientDx/Dy/Dz.
//
// Indices 86-93 are new relative to the 86-length observation every
// currently-checkpointed policy was trained against — no exception from
// this length's own rule, and (per the notes above) they're additionally
// zero for every existing config even after upgrading, since
// Config.UseCraftIngredientMemory/UsePlaceIngredientMemory both default to
// false. See docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md's "Observation
// integration."
//
//	index 94: pillarUpReady — 1.0 if Config.PillarUpTargetItem is set and
//	          currently held (see LiveAgent.InventoryCount), 0.0
//	          otherwise. Plays the same "is this attemptable right now"
//	          role that placeReady/equipReady play for their own tasks —
//	          no position to encode, since the item is used from wherever
//	          it sits in inventory. Unlike placeReady/equipReady, there is
//	          deliberately no paired reward bonus — see
//	          Config.PillarUpTargetItem's own doc comment (task.go) for why.
//	index 95: goalPillarUpActive — 1.0 if ActionPillarUp is legal this
//	          episode (Config.PillarUpTargetItem set), 0.0 otherwise. Same
//	          active-vs-ready distinction as goalPlaceStandaloneActive
//	          (index 57) has against placeReady (index 56).
//
// Indices 94-95 are new relative to the 94-length observation every
// currently-checkpointed policy was trained against — no exception from
// this length's own rule, and (same as 86-93 above) additionally zero for
// every existing config even after upgrading, since
// Config.PillarUpTargetItem defaults to empty. See
// docs/plans/PILLAR_JUMP_PLAN.md.
//
//	index 96: isSneaking — 1.0 if LiveAgent.IsSneaking() currently reports
//	          true, 0.0 otherwise. Unlike every other index added above,
//	          this one is NOT gated behind a Config field and is not
//	          guaranteed zero for existing configs after upgrading: sneaking
//	          already happens today as a byproduct of MoveUpAndSneak/
//	          MoveToAndSneak(Quiet)/LineToAndSneak (Config.ArriveSneaking)
//	          and of the pathfinder's own Sneak/SneakThrough/SneakTraverse
//	          step kinds, with no new config needed to trigger it. Added
//	          alongside ActionStartSneak/ActionStopSneak (rlenv/action.go)
//	          so the policy can see the standing-sneak state it now has a
//	          direct action to toggle, mirroring isFlying/isMounted's own
//	          state-mirroring role for their own toggle actions. See
//	          docs/plans/27-stealth-avoidance-task-kind.md (local/
//	          untracked), Phase A.
//
//	index 97: avoidDx — nearest visible instance of
//	          Config.AvoidTargetMobType (resolved via
//	          LiveAgent.FindNearestVisibleEntityOfType) minus current X
//	          (blocks); 0 if not visible/not configured. Always LOS-gated
//	          regardless of the mob's own avoidProfiles.VisibilityGated
//	          setting — the policy only ever sees what it could actually
//	          perceive, even for a mob type whose danger (reward's own
//	          Φ/failure computation, Environment.avoidDangerDistanceNow)
//	          ignores walls. See docs/plans/27-stealth-avoidance-task-kind.md
//	          (local/untracked), Phase B.
//	index 98: avoidDy — same, Y.
//	index 99: avoidDz — same, Z.
//	index 100: avoidVisible — 1.0 if Config.AvoidTargetMobType is set and a
//	          visible instance was found this step, 0.0 otherwise. Mirrors
//	          combatVisible's dual role (gates avoidDx/Dy/Dz) but unlike
//	          combatVisible, gates no action's legality/mask — avoid has
//	          no new per-step action of its own, see Context in that plan.
//	index 101: goalAvoidActive — 1.0 if Config.AvoidTargetMobType is set,
//	          0.0 otherwise. Same role as goalCombatActive above.
//	index 102: avoidWardenAngerNorm — the currently-visible avoid target's
//	          CLIENT_ANGER_LEVEL (LiveAgent.GetWardenAnger) divided by
//	          wardenMaxAnger (150); 0 unless avoidVisible is also true AND
//	          Config.AvoidTargetMobType resolves to the Warden specifically
//	          (isWardenMobType, avoid_profiles.go) — this value means
//	          nothing for any other mob type. Real sensory data the client
//	          genuinely receives over the protocol (the same field that
//	          drives the Warden's visible tendril-pulse animation), not an
//	          RCON-sourced shortcut — see docs/plans/
//	          27-stealth-avoidance-task-kind.md (local/untracked) Phase
//	          B2's gap-3 resolution and its 2026-12-08 line-of-sight
//	          correction for why this is gated the same way avoidDx is,
//	          not merely on tracking-range presence.
//	index 103: avoidWardenRoaring — 1.0 under the same gate as index 102,
//	          when the target's current Pose (LiveAgent.GetEntityPoseName)
//	          is "roaring" — EntityPose's clearest "about to attack"
//	          telegraph. 0 otherwise, including whenever index 102 is 0.
//	index 104: avoidHeardWardenDx — the most recently heard Warden roar/
//	          sonic-boom/attack-impact sound's position
//	          (LiveAgent.GetLastHeardWardenSound) minus current X; 0 if
//	          none has ever been heard this connection. Computed fresh
//	          from the bot's current position every step, so it tracks
//	          the bot's own movement even though the remembered sound
//	          position itself goes stale as the Warden potentially moves —
//	          deliberately never merged with avoidDx/Dy/Dz above (a
//	          one-time directional "fix," not continuous tracking) and
//	          deliberately NOT gated on avoidVisible/index 102's warden
//	          check — hearing doesn't require seeing or even targeting a
//	          Warden this episode.
//	index 105: avoidHeardWardenDy — same, Y.
//	index 106: avoidHeardWardenDz — same, Z.
//	index 107: avoidHeardWardenAge — seconds since that sound was heard,
//	          capped/normalized by wardenHeardAgeCapSeconds (30s); 0 if
//	          never heard (ambiguous with "heard 0s ago" alone — index 108
//	          disambiguates).
//	index 108: avoidHeardWardenKnown — 1.0 if a Warden sound has ever been
//	          heard this connection, 0.0 otherwise.
//
//	index 109: lodestoneKnown — 1.0 if a currently held or offhand compass
//	          is bound to a lodestone (LiveAgent.GetHeldLodestoneTarget),
//	          0.0 otherwise (including "no compass held at all" and "an
//	          ordinary, unbound compass" — both leave known false the same
//	          way the component's own absence does; see
//	          agent.GetHeldLodestoneTarget's own doc comment,
//	          docs/plans/27-stealth-avoidance-task-kind.md gap 4, local to
//	          mc-rsi-trainer and untracked). Deliberately not gated on any
//	          task kind — a bound compass is observable state regardless
//	          of what the current episode's task is, the same way
//	          avoidHeardWardenKnown isn't gated on AvoidTargetMobType.
//	index 110: lodestoneSameDimension — 1.0 if index 109 is 1.0 and the
//	          bound target's dimension matches the bot's own current
//	          dimension (LiveAgent.GetDimension), 0.0 otherwise (including
//	          whenever index 109 is 0). A target in another dimension is
//	          real, known state — "my compass IS bound, just not to here"
//	          — distinct from not being bound at all, so this is its own
//	          bit rather than being folded into lodestoneKnown.
//	index 111: lodestoneDx — the bound target's X minus current X
//	          (blocks); 0 unless both index 109 and index 110 are 1.0 (a
//	          cross-dimension delta is meaningless and must not be misread
//	          as "the target is exactly here" — same zero-is-the-zero-
//	          value convention as mineDx/avoidHeardWardenDx above).
//	index 112: lodestoneDy — same, Y.
//	index 113: lodestoneDz — same, Z.
//
//	index 114: vaultDx — nearest visible minecraft:vault
//	          (LiveAgent.FindVisibleBlock(vaultBlockName, ...), see
//	          refreshVaultTarget) minus current X (blocks); 0 if not
//	          visible/not configured. Mirrors portalDx's exact shape —
//	          docs/plans/28-trial-chamber-readiness.md (local to
//	          mc-rsi-trainer and untracked), gap 3.
//	index 115: vaultDy — same, Y.
//	index 116: vaultDz — same, Z.
//	index 117: vaultVisible — 1.0 if Config.UnlockVaultSearchRadius > 0
//	          and a visible vault was found this step
//	          (Environment.vaultVisible, see refreshVaultTarget), 0.0
//	          otherwise. Gates vaultDx/Dy/Dz and doubles as
//	          ActionUseVault's legality/mask condition (alongside
//	          vaultKeyHeld below) — same dual role as portalVisible.
//	index 118: vaultKeyHeld — 1.0 if LiveAgent.IsEquipped(vaultKeyItemName)
//	          currently reports true, 0.0 otherwise. Not gated on
//	          vaultVisible — holding a key is observable state regardless
//	          of whether a vault happens to be in sight right now, the
//	          same "always observable, never target-gated" reasoning
//	          hasElytra (index 42) already uses for its own held-item
//	          signal.
//	index 119: goalVaultActive — 1.0 if Config.UnlockVaultSearchRadius >
//	          0, 0.0 otherwise. Same role as goalPortalActive above.
//
//	index 120: trialSpawnerDx — nearest visible
//	          minecraft:trial_spawner (LiveAgent.FindVisibleBlock
//	          (trialSpawnerBlockName, ...), see refreshTrialSpawnerTarget)
//	          minus current X (blocks); 0 if not visible/not configured.
//	          Mirrors vaultDx's exact shape — docs/plans/
//	          28-trial-chamber-readiness.md (local to mc-rsi-trainer and
//	          untracked), gap 1.
//	index 121: trialSpawnerDy — same, Y.
//	index 122: trialSpawnerDz — same, Z.
//	index 123: trialSpawnerVisible — 1.0 if
//	          Config.TrialSpawnerSearchRadius > 0 and a visible trial
//	          spawner was found this step (Environment.trialSpawnerVisible,
//	          see refreshTrialSpawnerTarget), 0.0 otherwise. Gates
//	          trialSpawnerDx/Dy/Dz — unlike vaultVisible/portalVisible,
//	          does NOT double as any action's legality/mask condition:
//	          this task has no action of its own (wave-clearing is
//	          ordinary ActionCombat), see Config.TrialSpawnerSearchRadius's
//	          own doc comment.
//	index 124: goalTrialSpawnerActive — 1.0 if
//	          Config.TrialSpawnerSearchRadius > 0, 0.0 otherwise. Same
//	          role as goalVaultActive above.
//	index 125: avoidMuffled — 1.0 if the bot's own current feet block
//	          (LiveAgent.BlockNameAt at the current, already-floored
//	          x/y/z) is one of the 16 wool colors, 0.0 otherwise -
//	          docs/plans/29-ancient-city-readiness.md (local to
//	          mc-rsi-trainer and untracked) gap 2: wool dampens vibration
//	          detection in vanilla (BlockTags.DAMPENS_VIBRATIONS,
//	          confirmed via every wool color's own item-tag data), the
//	          same underlying mechanism a Warden's vibration sense and a
//	          sculk sensor/shrieker both use. Deliberately not gated on
//	          Config.AvoidTargetMobType at all, unlike every other
//	          avoid-prefixed field above - standing on wool is equally
//	          real regardless of which task (if any) is active this
//	          episode, the same "observable regardless of task"
//	          reasoning lodestoneKnown/avoidHeardWardenKnown already use.
//	          A purely self-referential local read (the bot's own feet
//	          block), not a nearby entity's tracked state - none of the
//	          observation-fairness concerns driving the LOS-gating above
//	          apply here.
//	index 126: sculkWarningLevelNorm — the mirrored vanilla
//	          SculkShriekerWarningManager warning level (0-4, divided by
//	          sculkWarningLevelMax), tracked per-episode by
//	          Environment.updateSculkWarningLevel from sculk-shriek world
//	          events within 16 blocks (suppressed by a 10s re-increase
//	          cooldown or an already-nearby Warden) and decaying by 1
//	          every 10 minutes with no new shriek - docs/plans/
//	          29-ancient-city-readiness.md (local to mc-rsi-trainer and
//	          untracked) gap 1. Corrected to a direct, authoritative
//	          reading whenever one of the Warden's own 4 nearby-warning
//	          sounds (entity.warden.nearby_close/_closer/_closest/
//	          listening_angry) is heard. Deliberately not gated on
//	          Config.AvoidTargetMobType, the same way avoidMuffled isn't -
//	          a sculk shriek is equally real regardless of which task is
//	          active.
//	index 127: creeperIgnited — 1.0 if the nearest visible creeper
//	          within creeperIgnitedScanRadius (16 blocks) is currently
//	          ignited (hissing/swelling, roughly the ~1.5s before it
//	          detonates), 0.0 otherwise - docs/plans/
//	          31-cross-task-mob-reactivity.md Part 5 (local to
//	          mc-rsi-trainer and untracked). Deliberately ungated on any
//	          Config field, the same "observable regardless of task"
//	          reasoning avoidMuffled/sculkWarningLevelNorm above already
//	          use - a creeper's own visible precursor to detonating is
//	          equally real whether or not this episode's task has
//	          anything to do with combat.
//	index 128: creeperIgnitedKnown — 1.0 once a visible creeper's own
//	          IGNITED metadata has actually been observed at least once,
//	          0.0 otherwise (disambiguates "no creeper visible, or one
//	          visible but not yet reporting" from "a visible creeper is
//	          confirmed not ignited," same zero-value-disambiguation
//	          shape as heardWardenKnown/lodestoneKnown above).
//	index 129: justTookDamageDx — horizontal x delta (attacker's last
//	          known position minus the bot's current x, divided by
//	          obsDistanceScale when normalized) to the attacker that
//	          caused the most recent ClientboundDamageEvent this bot
//	          took, computed fresh from the bot's current x/z each call
//	          the same way heardWardenDx is - 0.0 if no position ever
//	          resolved (see index 131) or no damage has ever been
//	          recorded (index 134) - docs/plans/
//	          34-sudden-damage-interrupt.md (local to mc-rsi-trainer and
//	          untracked). y is never resolved (agent.GetLastDamageEvent's
//	          own fallback chain is horizontal-only, mirroring knockback
//	          itself), so there is no justTookDamageDy.
//	index 130: justTookDamageDz — the z-axis counterpart to index 129.
//	index 131: justTookDamageHasPosition — 1.0 if the most recent damage
//	          event's attacker position actually resolved (index 129/130
//	          mean something), 0.0 if damage happened but no position
//	          resolved (e.g. starvation, or an untracked attacker) -
//	          distinct from index 134 below, since a damage event can be
//	          known without a position.
//	index 132: justTookDamageHostile — 1.0 if the most recent damage
//	          event classified as hostile (a mob/player/projectile
//	          attack or an explosion, per agent.damageTypeIsHostile),
//	          0.0 for routine environmental damage (fall, drown, starve,
//	          fire, etc.) or if no damage has ever been recorded.
//	index 133: justTookDamageAge — seconds since the most recent damage
//	          event, capped the same way heardWardenAge is (index 94),
//	          0.0 if none has ever been recorded.
//	index 134: justTookDamageKnown — 1.0 once any ClientboundDamageEvent
//	          has ever been recorded for this bot this connection, 0.0
//	          otherwise - same zero-value-disambiguation role as
//	          creeperIgnitedKnown/heardWardenKnown above. Deliberately
//	          ungated on any Config field or task Kind at all, the same
//	          "observable regardless of task" reasoning creeperIgnited/
//	          avoidMuffled already use (docs/plans/
//	          33-ambient-vs-task-gated-observation-signals.md).
//
// Indices 97-101 are new relative to the 97-length observation every
// policy checkpointed before Phase B was trained against; indices 102-108
// are new again relative to that 102-length observation, for Phase B2;
// indices 109-113 are new again relative to that 109-length observation,
// for gap 4's compass/lodestone support; indices 114-119 are new again
// relative to that 114-length observation, for plan 28's vault-unlocking
// task kind; indices 120-124 are new again relative to that 120-length
// observation, for plan 28's wave-clearing task kind; index 125 is new
// again relative to that 125-length observation, for plan 29's
// wool-muffling support; index 126 is new again relative to that
// 126-length observation, for the same plan's warning-level mirror;
// indices 127-128 are new again relative to that 127-length observation,
// for plan 31's ambient creeper-ignited signal — no exception from this
// length's own rule, and additionally zero for every existing config even
// after upgrading, since
// vaultDx/Dy/Dz/vaultVisible/goalVaultActive and trialSpawnerDx/Dy/Dz/
// trialSpawnerVisible/goalTrialSpawnerActive all depend on
// Config.UnlockVaultSearchRadius/Config.TrialSpawnerSearchRadius, which
// both default to 0 (vaultKeyHeld reads whatever's actually held, same as
// avoidHeardWarden*/lodestone* above, and stays zero unless a trial key is
// actually held) — avoidMuffled, sculkWarningLevelNorm and
// creeperIgnited/creeperIgnitedKnown are the exceptions to that "zero
// unless configured" half of the rule specifically, since all are
// deliberately ungated on any config field, but each is still a real,
// zero-valued feature like any other (standing on wool, a shrieker firing
// nearby, or no creeper happening to be in range, by coincidence costs
// nothing extra to represent), not a behavior change for any existing
// policy that's simply never encountered either during evaluation.
// Indices 129-134 are new again relative to that 129-length observation,
// for plan 34's ambient sudden-damage signal - deliberately ungated on
// any config field, the same "observable regardless of task" reasoning
// creeperIgnited/avoidMuffled above already use.
//
// Indices 135-3495 are docs/plans/37's M7 inventory block (package
// inventoryobs): index 135 is inventoryKnown (0 until the server's first
// inventory sync), then 42 slot records of 80 features each - hotbar
// 0-8, main inventory, a copy of the main-hand slot, offhand, then armor
// head/chest/legs/feet. Every item and enchantment is identified by a
// code derived from its string id, never a numeric registry id, so the
// block means the same thing on every supported version. Values are
// pre-normalized to [-1, 1] whatever NormalizeObservation says. A model
// consumes it through cRL-go's learned slot encoder
// (InventoryObservationLayout), not as 3,361 raw trunk inputs.
//
// The layout is append-only from here on, because trained checkpoints
// bake it in: the first layer's weights are per index, and the slot
// encoder reads the inventory block at a fixed offset.
//   - Indices 0-134 (buildObservation, the "head") are frozen. Never add
//     a feature there.
//   - The inventory block stays at InventoryFlagIndex (135) for good.
//   - Every feature added after M7 goes in the tail
//     (Environment.tailObservation), starting at TailObservationIndex
//     (3496), each new one after the last. A checkpoint resumed across
//     such a change is widened with zero weights for the new features
//     (cRL-go's ExpandParamsAt), so it behaves exactly as before until
//     it learns to use them.
const observationSize = TailObservationIndex + tailObservationSize

// baseObservationSize is the length of the frozen head buildObservation
// produces (indices 0-134).
const baseObservationSize = 135

// InventoryFlagIndex is the observation index of the inventoryKnown flag;
// the slot records follow it. Pinned: see observationSize.
const InventoryFlagIndex = 135

// TailObservationIndex is the first index after the inventory block,
// where features added after M7 start.
const TailObservationIndex = InventoryFlagIndex + inventoryobs.ObservationSize

// tailObservationSize is the number of features after the inventory
// block (Environment.tailObservation). Grow it - never the head - when
// adding a feature.
const tailObservationSize = goalObservationSize

// InventoryObservationLayout describes the inventory block for cRL-go's
// slot encoder (actorcritic.InputLayout). Trainers pass it to
// actorcritic.NewParamsWithLayout / hierarchical.Config.Layout.
func InventoryObservationLayout() actorcritic.InputLayout {
	return inventoryobs.Layout(InventoryFlagIndex)
}

// InventoryObservationAgent is the optional capability that fills the
// inventory block (the live agent implements it). Without it the block
// is all zeros (inventoryKnown = 0).
type InventoryObservationAgent interface {
	EncodeInventoryObservation(dst []float32)
}

// NormalizedObservation's scales (Config.NormalizeObservation): every feature
// divided by the largest magnitude it normally takes, so they all land near
// [-1, 1]. Distances use 16 blocks, which puts the far tasks' 18-24 block
// targets at 1.1-1.5 and the 8-block mine search radius at 0.5.
const (
	obsDistanceScale = 16
	obsYawScale      = 180
	obsPitchScale    = 90
	obsVitalScale    = 20 // health, food level and saturation all top out at 20
	// wardenMaxAnger is WardenEntity's own MAX_ANGER (docs/plans/
	// 27-stealth-avoidance-task-kind.md Phase B2, local to mc-rsi-trainer
	// and untracked) - normalizes avoidWardenAngerNorm to [0, 1].
	wardenMaxAnger = 150
	// wardenHeardAgeCapSeconds caps/normalizes avoidHeardWardenAge - a
	// heard-sound "fix" older than this is treated the same as any older
	// one, matching the plan's own "goes stale" framing without needing
	// an unbounded scale.
	wardenHeardAgeCapSeconds = 30
	// sculkWarningLevelMax normalizes sculkWarningLevelNorm to [0, 1] -
	// docs/plans/29-ancient-city-readiness.md (local to mc-rsi-trainer,
	// untracked) gap 1's warning-level mirror, vanilla
	// SculkShriekerWarningManager's own MAX_WARNING_LEVEL.
	sculkWarningLevelMax = 4
)

// buildObservation constructs the fixed-length feature vector described
// above from the bot's current position/rotation, health/food state,
// (if configured/visible) nearest mine-target block position, (if
// configured) whether the craft target currently looks assembleable, and
// this episode's goal-conditioning block (which of the three tasks are
// actually active — see observationSize's own doc comment on indices
// 14-16). yaw/pitch are float64 to match models.Position.GetPosition's
// return type; every feature in Values is float32 regardless
// (rl.Observation's contract).
func buildObservation(x, y, z float64, yaw, pitch float64, targetX, targetY, targetZ float64, health float32, food int32, saturation float32, healthKnown bool, mineX, mineY, mineZ float64, mineVisible bool, unknownDxIn, unknownDyIn, unknownDzIn float64, unknownValidIn bool, craftReady bool, goToActive, mineActive, craftActive, normalize bool, chain chainObs, isNight bool, timeUntilDawnIn int64, timeOfDayKnown bool, bedX, bedY, bedZ float64, bedVisible bool, equipReady, equipActive bool, pickupX, pickupY, pickupZ float64, pickupVisible, pickupActive bool, flyTargetX, flyTargetY, flyTargetZ float64, flyActive, isFlying, hasElytra bool, rideX, rideY, rideZ float64, rideVisible, isMounted, rideActive bool, combatX, combatY, combatZ float64, combatHealth float32, combatVisible, combatActive bool, placeReady, placeActive bool, followTargetVisible, isFollowing, followActive bool, creeperX, creeperY, creeperZ float64, creeperVisible, creeperActive bool, spearX, spearY, spearZ float64, spearVisible, spearActive bool, maceX, maceY, maceZ float64, maceVisible, maceActive bool, portalX, portalY, portalZ float64, portalVisible, portalActive bool, frameX, frameY, frameZ float64, frameVisible, frameActive bool, craftIngredientX, craftIngredientY, craftIngredientZ float64, craftIngredientValidIn bool, placeIngredientX, placeIngredientY, placeIngredientZ float64, placeIngredientValidIn bool, pillarUpReady, pillarUpActive bool, isSneaking bool, avoidX, avoidY, avoidZ float64, avoidVisible, avoidActive bool, wardenAnger int32, wardenRoaring, wardenApplicable bool, heardWardenX, heardWardenY, heardWardenZ, heardWardenAgeSeconds float64, heardWardenKnown bool, lodestoneX, lodestoneY, lodestoneZ float64, lodestoneSameDimension, lodestoneKnownIn bool, vaultX, vaultY, vaultZ float64, vaultVisible, vaultKeyHeld, vaultActive bool, trialSpawnerX, trialSpawnerY, trialSpawnerZ float64, trialSpawnerVisible, trialSpawnerActive bool, avoidMuffled bool, sculkWarningLevelNorm float32, creeperIgnited, creeperIgnitedKnown bool, justTookDamageX, justTookDamageZ float64, justTookDamageHasPositionIn, justTookDamageHostileIn bool, justTookDamageAgeSeconds float64, justTookDamageKnownIn bool) rl.Observation {
	known := float32(0)
	if healthKnown {
		known = 1
	}
	mineDx, mineDy, mineDz, visible := float32(0), float32(0), float32(0), float32(0)
	if mineVisible {
		mineDx, mineDy, mineDz, visible = float32(mineX-x), float32(mineY-y), float32(mineZ-z), 1
	}
	unknownDx, unknownDy, unknownDz, unknownValid := float32(0), float32(0), float32(0), float32(0)
	if unknownValidIn {
		unknownDx, unknownDy, unknownDz, unknownValid = float32(unknownDxIn), float32(unknownDyIn), float32(unknownDzIn), 1
	}
	ready := float32(0)
	if craftReady {
		ready = 1
	}
	isNightFlag := boolToFloat32(isNight)
	timeUntilDawn := float32(0)
	if timeOfDayKnown {
		timeUntilDawn = float32(ticksPerDay - timeUntilDawnIn)
	}
	bedDx, bedDy, bedDz, bedVis := float32(0), float32(0), float32(0), float32(0)
	if bedVisible {
		bedDx, bedDy, bedDz, bedVis = float32(bedX-x), float32(bedY-y), float32(bedZ-z), 1
	}
	pickupDx, pickupDy, pickupDz, pickupVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if pickupVisible {
		pickupDx, pickupDy, pickupDz, pickupVisibleFlag = float32(pickupX-x), float32(pickupY-y), float32(pickupZ-z), 1
	}
	flyDx, flyDy, flyDz := float32(0), float32(0), float32(0)
	if flyActive {
		flyDx, flyDy, flyDz = float32(flyTargetX-x), float32(flyTargetY-y), float32(flyTargetZ-z)
	}
	rideDx, rideDy, rideDz, rideVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if rideVisible {
		rideDx, rideDy, rideDz, rideVisibleFlag = float32(rideX-x), float32(rideY-y), float32(rideZ-z), 1
	}
	combatDx, combatDy, combatDz, combatTargetHealth, combatVisibleFlag := float32(0), float32(0), float32(0), float32(0), float32(0)
	if combatVisible {
		combatDx, combatDy, combatDz, combatTargetHealth, combatVisibleFlag = float32(combatX-x), float32(combatY-y), float32(combatZ-z), combatHealth, 1
	}
	avoidDx, avoidDy, avoidDz, avoidVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if avoidVisible {
		avoidDx, avoidDy, avoidDz, avoidVisibleFlag = float32(avoidX-x), float32(avoidY-y), float32(avoidZ-z), 1
	}
	// wardenAngerNorm/wardenRoaringFlag: Warden-specific (docs/plans/
	// 27-stealth-avoidance-task-kind.md Phase B2, local to mc-rsi-trainer
	// and untracked) - zero unless the caller has already confirmed the
	// currently-visible avoid target is a Warden (wardenApplicable),
	// since anger/pose only mean something for that one entity type.
	wardenAngerNorm, wardenRoaringFlag := float32(0), float32(0)
	if wardenApplicable {
		wardenAngerNorm = float32(wardenAnger) / wardenMaxAnger
		wardenRoaringFlag = boolToFloat32(wardenRoaring)
	}
	// heardWardenDx/Dy/Dz/Age/KnownFlag: a one-time directional "fix" from
	// a recognized Warden roar/sonic-boom/attack-impact sound, computed
	// fresh from the bot's current x/y/z each call so it tracks the bot's
	// own movement even though the remembered Warden position itself goes
	// stale - deliberately never merged with avoidDx/Dy/Dz above (see
	// agent.GetLastHeardWardenSound's doc comment). Not gated on
	// avoidVisible/wardenApplicable - hearing doesn't require seeing.
	heardWardenDx, heardWardenDy, heardWardenDz, heardWardenAge, heardWardenKnownFlag := float32(0), float32(0), float32(0), float32(0), float32(0)
	if heardWardenKnown {
		heardWardenDx, heardWardenDy, heardWardenDz = float32(heardWardenX-x), float32(heardWardenY-y), float32(heardWardenZ-z)
		heardWardenAge = float32(math.Min(heardWardenAgeSeconds, wardenHeardAgeCapSeconds))
		heardWardenKnownFlag = 1
	}
	// lodestoneDx/Dy/Dz/lodestoneKnownFlag/lodestoneSameDimensionFlag: a
	// currently held/offhand bound compass's target (docs/plans/
	// 27-stealth-avoidance-task-kind.md gap 4, local to mc-rsi-trainer and
	// untracked), computed fresh from the bot's current x/y/z each call.
	// Unlike heardWardenDx/Dy/Dz above, cross-dimension deltas are
	// genuinely meaningless (not just stale) - gated on
	// lodestoneSameDimension too, not just lodestoneKnownIn, so a
	// cross-dimension bound target never reads as "exactly here."
	lodestoneDx, lodestoneDy, lodestoneDz, lodestoneKnownFlag, lodestoneSameDimensionFlag := float32(0), float32(0), float32(0), float32(0), float32(0)
	if lodestoneKnownIn {
		lodestoneKnownFlag = 1
		if lodestoneSameDimension {
			lodestoneSameDimensionFlag = 1
			lodestoneDx, lodestoneDy, lodestoneDz = float32(lodestoneX-x), float32(lodestoneY-y), float32(lodestoneZ-z)
		}
	}
	vaultDx, vaultDy, vaultDz, vaultVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if vaultVisible {
		vaultDx, vaultDy, vaultDz, vaultVisibleFlag = float32(vaultX-x), float32(vaultY-y), float32(vaultZ-z), 1
	}
	trialSpawnerDx, trialSpawnerDy, trialSpawnerDz, trialSpawnerVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if trialSpawnerVisible {
		trialSpawnerDx, trialSpawnerDy, trialSpawnerDz, trialSpawnerVisibleFlag = float32(trialSpawnerX-x), float32(trialSpawnerY-y), float32(trialSpawnerZ-z), 1
	}
	creeperDx, creeperDy, creeperDz, creeperVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if creeperVisible {
		creeperDx, creeperDy, creeperDz, creeperVisibleFlag = float32(creeperX-x), float32(creeperY-y), float32(creeperZ-z), 1
	}
	spearDx, spearDy, spearDz, spearVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if spearVisible {
		spearDx, spearDy, spearDz, spearVisibleFlag = float32(spearX-x), float32(spearY-y), float32(spearZ-z), 1
	}
	maceDx, maceDy, maceDz, maceVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if maceVisible {
		maceDx, maceDy, maceDz, maceVisibleFlag = float32(maceX-x), float32(maceY-y), float32(maceZ-z), 1
	}
	portalDx, portalDy, portalDz, portalVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if portalVisible {
		portalDx, portalDy, portalDz, portalVisibleFlag = float32(portalX-x), float32(portalY-y), float32(portalZ-z), 1
	}
	frameDx, frameDy, frameDz, frameVisibleFlag := float32(0), float32(0), float32(0), float32(0)
	if frameVisible {
		frameDx, frameDy, frameDz, frameVisibleFlag = float32(frameX-x), float32(frameY-y), float32(frameZ-z), 1
	}
	craftIngredientDx, craftIngredientDy, craftIngredientDz, craftIngredientValid := float32(0), float32(0), float32(0), float32(0)
	if craftIngredientValidIn {
		craftIngredientDx, craftIngredientDy, craftIngredientDz, craftIngredientValid = float32(craftIngredientX-x), float32(craftIngredientY-y), float32(craftIngredientZ-z), 1
	}
	placeIngredientDx, placeIngredientDy, placeIngredientDz, placeIngredientValid := float32(0), float32(0), float32(0), float32(0)
	if placeIngredientValidIn {
		placeIngredientDx, placeIngredientDy, placeIngredientDz, placeIngredientValid = float32(placeIngredientX-x), float32(placeIngredientY-y), float32(placeIngredientZ-z), 1
	}
	// justTookDamageDx/Dz/HasPositionFlag/HostileFlag/Age/KnownFlag: a
	// one-time "fix" from the most recent ClientboundDamageEvent this bot
	// took, computed fresh from the bot's current x/z each call the same
	// way heardWardenDx/Dy/Dz is - docs/plans/
	// 34-sudden-damage-interrupt.md (local to mc-rsi-trainer and
	// untracked). Not gated on any task Kind or config at all, per plan
	// 33's own ambient-signal recommendation.
	justTookDamageDx, justTookDamageDz := float32(0), float32(0)
	justTookDamageHasPositionFlag, justTookDamageHostileFlag, justTookDamageAge, justTookDamageKnownFlag := float32(0), float32(0), float32(0), float32(0)
	if justTookDamageKnownIn {
		justTookDamageKnownFlag = 1
		justTookDamageHostileFlag = boolToFloat32(justTookDamageHostileIn)
		justTookDamageAge = float32(math.Min(justTookDamageAgeSeconds, wardenHeardAgeCapSeconds))
		if justTookDamageHasPositionIn {
			justTookDamageHasPositionFlag = 1
			justTookDamageDx, justTookDamageDz = float32(justTookDamageX-x), float32(justTookDamageZ-z)
		}
	}
	if normalize {
		return rl.Observation{
			Values: []float32{
				float32(targetX-x) / obsDistanceScale,
				float32(targetY-y) / obsDistanceScale,
				float32(targetZ-z) / obsDistanceScale,
				float32(yaw) / obsYawScale,
				float32(pitch) / obsPitchScale,
				health / obsVitalScale,
				float32(food) / obsVitalScale,
				saturation / obsVitalScale,
				known,
				mineDx / obsDistanceScale,
				mineDy / obsDistanceScale,
				mineDz / obsDistanceScale,
				visible,
				ready,
				boolToFloat32(goToActive),
				boolToFloat32(mineActive),
				boolToFloat32(craftActive),
				float32(chain.logs) / chainInventoryCountNorm,
				float32(chain.planks) / chainInventoryCountNorm,
				float32(chain.tables) / chainInventoryCountNorm,
				boolToFloat32(chain.placed),
				unknownDx / obsDistanceScale,
				unknownDy / obsDistanceScale,
				unknownDz / obsDistanceScale,
				unknownValid,
				isNightFlag,
				timeUntilDawn / float32(ticksPerDay),
				bedDx / obsDistanceScale,
				bedDy / obsDistanceScale,
				bedDz / obsDistanceScale,
				bedVis,
				boolToFloat32(equipReady),
				boolToFloat32(equipActive),
				pickupDx / obsDistanceScale,
				pickupDy / obsDistanceScale,
				pickupDz / obsDistanceScale,
				pickupVisibleFlag,
				boolToFloat32(pickupActive),
				flyDx / obsDistanceScale,
				flyDy / obsDistanceScale,
				flyDz / obsDistanceScale,
				boolToFloat32(isFlying),
				boolToFloat32(hasElytra),
				boolToFloat32(flyActive),
				rideDx / obsDistanceScale,
				rideDy / obsDistanceScale,
				rideDz / obsDistanceScale,
				rideVisibleFlag,
				boolToFloat32(isMounted),
				boolToFloat32(rideActive),
				combatDx / obsDistanceScale,
				combatDy / obsDistanceScale,
				combatDz / obsDistanceScale,
				combatTargetHealth / obsVitalScale,
				combatVisibleFlag,
				boolToFloat32(combatActive),
				boolToFloat32(placeReady),
				boolToFloat32(placeActive),
				boolToFloat32(followTargetVisible),
				boolToFloat32(isFollowing),
				boolToFloat32(followActive),
				creeperDx / obsDistanceScale,
				creeperDy / obsDistanceScale,
				creeperDz / obsDistanceScale,
				creeperVisibleFlag,
				boolToFloat32(creeperActive),
				spearDx / obsDistanceScale,
				spearDy / obsDistanceScale,
				spearDz / obsDistanceScale,
				spearVisibleFlag,
				boolToFloat32(spearActive),
				maceDx / obsDistanceScale,
				maceDy / obsDistanceScale,
				maceDz / obsDistanceScale,
				maceVisibleFlag,
				boolToFloat32(maceActive),
				portalDx / obsDistanceScale,
				portalDy / obsDistanceScale,
				portalDz / obsDistanceScale,
				portalVisibleFlag,
				boolToFloat32(portalActive),
				frameDx / obsDistanceScale,
				frameDy / obsDistanceScale,
				frameDz / obsDistanceScale,
				frameVisibleFlag,
				boolToFloat32(frameActive),
				craftIngredientDx / obsDistanceScale,
				craftIngredientDy / obsDistanceScale,
				craftIngredientDz / obsDistanceScale,
				craftIngredientValid,
				placeIngredientDx / obsDistanceScale,
				placeIngredientDy / obsDistanceScale,
				placeIngredientDz / obsDistanceScale,
				placeIngredientValid,
				boolToFloat32(pillarUpReady),
				boolToFloat32(pillarUpActive),
				boolToFloat32(isSneaking),
				avoidDx / obsDistanceScale,
				avoidDy / obsDistanceScale,
				avoidDz / obsDistanceScale,
				avoidVisibleFlag,
				boolToFloat32(avoidActive),
				wardenAngerNorm,
				wardenRoaringFlag,
				heardWardenDx / obsDistanceScale,
				heardWardenDy / obsDistanceScale,
				heardWardenDz / obsDistanceScale,
				heardWardenAge / wardenHeardAgeCapSeconds,
				heardWardenKnownFlag,
				lodestoneKnownFlag,
				lodestoneSameDimensionFlag,
				lodestoneDx / obsDistanceScale,
				lodestoneDy / obsDistanceScale,
				lodestoneDz / obsDistanceScale,
				vaultDx / obsDistanceScale,
				vaultDy / obsDistanceScale,
				vaultDz / obsDistanceScale,
				vaultVisibleFlag,
				boolToFloat32(vaultKeyHeld),
				boolToFloat32(vaultActive),
				trialSpawnerDx / obsDistanceScale,
				trialSpawnerDy / obsDistanceScale,
				trialSpawnerDz / obsDistanceScale,
				trialSpawnerVisibleFlag,
				boolToFloat32(trialSpawnerActive),
				boolToFloat32(avoidMuffled),
				sculkWarningLevelNorm,
				boolToFloat32(creeperIgnited),
				boolToFloat32(creeperIgnitedKnown),
				justTookDamageDx / obsDistanceScale,
				justTookDamageDz / obsDistanceScale,
				justTookDamageHasPositionFlag,
				justTookDamageHostileFlag,
				justTookDamageAge / wardenHeardAgeCapSeconds,
				justTookDamageKnownFlag,
			},
		}
	}
	return rl.Observation{
		Values: []float32{
			float32(targetX - x),
			float32(targetY - y),
			float32(targetZ - z),
			float32(yaw),
			float32(pitch),
			health,
			float32(food),
			saturation,
			known,
			mineDx,
			mineDy,
			mineDz,
			visible,
			ready,
			boolToFloat32(goToActive),
			boolToFloat32(mineActive),
			boolToFloat32(craftActive),
			float32(chain.logs),
			float32(chain.planks),
			float32(chain.tables),
			boolToFloat32(chain.placed),
			unknownDx,
			unknownDy,
			unknownDz,
			unknownValid,
			isNightFlag,
			timeUntilDawn,
			bedDx,
			bedDy,
			bedDz,
			bedVis,
			boolToFloat32(equipReady),
			boolToFloat32(equipActive),
			pickupDx,
			pickupDy,
			pickupDz,
			pickupVisibleFlag,
			boolToFloat32(pickupActive),
			flyDx,
			flyDy,
			flyDz,
			boolToFloat32(isFlying),
			boolToFloat32(hasElytra),
			boolToFloat32(flyActive),
			rideDx,
			rideDy,
			rideDz,
			rideVisibleFlag,
			boolToFloat32(isMounted),
			boolToFloat32(rideActive),
			combatDx,
			combatDy,
			combatDz,
			combatTargetHealth,
			combatVisibleFlag,
			boolToFloat32(combatActive),
			boolToFloat32(placeReady),
			boolToFloat32(placeActive),
			boolToFloat32(followTargetVisible),
			boolToFloat32(isFollowing),
			boolToFloat32(followActive),
			creeperDx,
			creeperDy,
			creeperDz,
			creeperVisibleFlag,
			boolToFloat32(creeperActive),
			spearDx,
			spearDy,
			spearDz,
			spearVisibleFlag,
			boolToFloat32(spearActive),
			maceDx,
			maceDy,
			maceDz,
			maceVisibleFlag,
			boolToFloat32(maceActive),
			portalDx,
			portalDy,
			portalDz,
			portalVisibleFlag,
			boolToFloat32(portalActive),
			frameDx,
			frameDy,
			frameDz,
			frameVisibleFlag,
			boolToFloat32(frameActive),
			craftIngredientDx,
			craftIngredientDy,
			craftIngredientDz,
			craftIngredientValid,
			placeIngredientDx,
			placeIngredientDy,
			placeIngredientDz,
			placeIngredientValid,
			boolToFloat32(pillarUpReady),
			boolToFloat32(pillarUpActive),
			boolToFloat32(isSneaking),
			avoidDx,
			avoidDy,
			avoidDz,
			avoidVisibleFlag,
			boolToFloat32(avoidActive),
			wardenAngerNorm,
			wardenRoaringFlag,
			heardWardenDx,
			heardWardenDy,
			heardWardenDz,
			heardWardenAge,
			heardWardenKnownFlag,
			lodestoneKnownFlag,
			lodestoneSameDimensionFlag,
			lodestoneDx,
			lodestoneDy,
			lodestoneDz,
			vaultDx,
			vaultDy,
			vaultDz,
			vaultVisibleFlag,
			boolToFloat32(vaultKeyHeld),
			boolToFloat32(vaultActive),
			trialSpawnerDx,
			trialSpawnerDy,
			trialSpawnerDz,
			trialSpawnerVisibleFlag,
			boolToFloat32(trialSpawnerActive),
			boolToFloat32(avoidMuffled),
			sculkWarningLevelNorm,
			boolToFloat32(creeperIgnited),
			boolToFloat32(creeperIgnitedKnown),
			justTookDamageDx,
			justTookDamageDz,
			justTookDamageHasPositionFlag,
			justTookDamageHostileFlag,
			justTookDamageAge,
			justTookDamageKnownFlag,
		},
	}
}

// boolToFloat32 converts b to rl.Observation's 1.0/0.0 boolean-flag
// convention, matching every other boolean feature buildObservation
// already produces inline (known, visible, ready above) — factored out
// only for the three goal-conditioning flags, which have no other
// per-feature computation alongside them to inline into.
func boolToFloat32(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

// chainObs is the chain block of an observation (indices 17-20).
type chainObs struct {
	logs, planks, tables int
	placed               bool
}
