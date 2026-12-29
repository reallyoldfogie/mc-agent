package rlenv

import (
	"context"
	"fmt"
)

// SeedAgent is the minimal capability an EpisodeSeeder needs beyond
// LiveAgent — placing a block or granting items via RCON is a
// training-only convenience (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 4),
// not part of LiveAgent's own contract (a chat-command-driven session
// never needs it, and LiveAgent must stay satisfiable by any bot session,
// not only ones with RCON configured).
type SeedAgent interface {
	// SeedNearbyBlock ensures a block named blockName exists within radius
	// blocks of the bot's current position — see agent.SeedNearbyBlock's
	// doc comment for exactly how ("training convenience," not a general
	// world-building capability).
	SeedNearbyBlock(ctx context.Context, blockName string, radius int) error

	// SeedCraftIngredients grants the bot itemName's recipe ingredients —
	// see agent.SeedCraftIngredients' doc comment.
	SeedCraftIngredients(ctx context.Context, itemName string) error
}

// ToolSeedAgent is the optional capability a mining task's starting tool
// (Config.MineRequiredTool) needs: giving the bot itemName directly, not a
// recipe's ingredients — see agent.SeedGiveItem's doc comment.
// DefaultEpisodeSeeder uses it when the SeedAgent passed in also implements
// it; a SeedAgent that doesn't is free to leave MineRequiredTool unhonored
// rather than fail the episode over it.
type ToolSeedAgent interface {
	// SeedGiveItem ensures at least count of itemName is in the bot's
	// inventory.
	SeedGiveItem(ctx context.Context, itemName string, count int) error
}

// EnchantedToolSeedAgent is the optional capability
// Config.MineRequiredToolEnchantments needs: giving the bot itemName
// pre-enchanted, not plain. A separate interface from ToolSeedAgent
// rather than a new method on it — not every agent that can give a plain
// item can build an enchanted one (see agent.SeedGiveEnchantedItem's own
// doc comment on how), and DefaultEpisodeSeeder already has a clean
// fallback (ToolSeedAgent's plain SeedGiveItem) for an agent that only
// implements that.
type EnchantedToolSeedAgent interface {
	// SeedGiveEnchantedItem ensures at least count of itemName, enchanted
	// with enchantments (full enchantment ID -> level), is in the bot's
	// inventory.
	SeedGiveEnchantedItem(ctx context.Context, itemName string, enchantments map[string]int, count int) error
}

// SeedBedAgent is the optional capability a sleep task
// (Config.SleepSearchRadius) needs: ensuring a complete, sleepable bed
// exists nearby, since FindNearestBed has nothing to find in a fresh/
// cleared world otherwise. A separate interface from SeedAgent's own
// SeedNearbyBlock, not a reuse of it: a bed is two blocks sharing a
// "facing"/"part" blockstate pair, not a single named block a plain
// /setblock can place complete - see agent.SeedBed's own doc comment.
// DefaultEpisodeSeeder uses it when the SeedAgent passed in also
// implements it; a SeedAgent that doesn't is free to leave
// SleepSearchRadius unhonored rather than fail the episode over it, same
// convention as ToolSeedAgent. Debris cleanup is not this interface's
// job: a seeded bed is cleared the same way a seeded crafting table
// already is, via Config.ClearAreaRadius/CloneAreaFrom's existing
// generic "wipe debris near the reset origin" mechanism (see
// AreaClearer/AreaCloner, reset.go) - no sleep-specific cleanup exists
// or is needed.
type SeedBedAgent interface {
	// SeedBed ensures a bed exists within radius blocks of the bot's
	// current position - see agent.SeedBed's doc comment for exactly
	// how.
	SeedBed(ctx context.Context, radius int) error
}

// EpisodeSeeder, if set on Config, is called once per Reset (after origin
// is captured, before mine/craft state is resolved for the returned
// observation) to prepare the world for this episode's configured task(s).
//
// This is a minimum-viable convenience for solo/standalone training runs
// (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 4) — not mc-rsi-trainer's real
// curriculum/task generator, which owns varying tasks across episodes (see
// that plan's own scope note on why this stops well short of a real
// curriculum: one fixed task per Environment instance, seeded the same way
// every Reset, never varied). nil (the default) leaves Reset exactly as it
// already behaved before this existed: mine/craft tasks degrade to a safe
// no-op when nothing is found/held, matching RL_ACTION_SPACE_EXPANSION.md
// Phase 2e's existing "usable for manual Step calls against a world that
// happens to cooperate" framing — this hook exists purely to make that
// world more likely to cooperate, not to replace that framing.
type EpisodeSeeder func(ctx context.Context, agent SeedAgent, cfg Config) error

// defaultMineRequiredToolCount is how many of Config.MineRequiredTool
// DefaultEpisodeSeeder gives — 1 is enough for any tool (it isn't consumed
// the way a crafting ingredient is), kept as a named constant only so the
// intent ("just one") reads as deliberate, not an arbitrary leftover
// ingredient-count copy from seedGiveCount.
const defaultMineRequiredToolCount = 1

// anyItemPickupSeedItem is what DefaultEpisodeSeeder drops for
// Config.PickupAnyItem — a cheap, common item, since there's no specific
// name to seed for an "any item" task (docs/plans/
// RL_ACTION_SPACE_EXPANSION_III.md item 1).
const anyItemPickupSeedItem = "minecraft:stick"

// DefaultEpisodeSeeder implements EpisodeSeeder's minimum-viable contract:
// if Config.MineTargetBlock is set, ensures an instance exists within
// Config.MineSearchRadius (agent.SeedNearbyBlock) — unless
// Config.MineTargetBuried says it's already present elsewhere in the world
// and must not get a second, freshly-placed-beside-the-bot instance (see
// that field's own doc comment: caught live, this is not a hypothetical) —
// and, if Config.MineRequiredTool is also set and agent implements
// ToolSeedAgent, ensures that tool is in inventory first (agent.
// SeedGiveItem, unaffected by MineTargetBuried); if Config.CraftTargetItem
// is set, gives the bot its recipe's ingredients (agent.
// SeedCraftIngredients). A failure here is returned as a real Reset error,
// unlike mine/craft's own steady-state "no target visible/ready" — if
// seeding was explicitly requested (Config.Seeder is set), a failure to
// seed should be visible to the caller, not silently swallowed into what
// would otherwise look like an ordinary "nothing to do yet" episode.
func DefaultEpisodeSeeder(ctx context.Context, agent SeedAgent, cfg Config) error {
	if cfg.MineTargetBlock != "" {
		if cfg.MineRequiredTool != "" {
			// Prefer the enchanted path when both the config and the
			// agent support it; otherwise fall back to the plain one —
			// matches MineRequiredToolEnchantments' own doc comment:
			// never fail an episode just because enchanting isn't
			// available.
			gaveEnchantedTool := false
			if len(cfg.MineRequiredToolEnchantments) > 0 {
				if enchantedSeeder, ok := agent.(EnchantedToolSeedAgent); ok {
					if err := enchantedSeeder.SeedGiveEnchantedItem(ctx, cfg.MineRequiredTool, cfg.MineRequiredToolEnchantments, defaultMineRequiredToolCount); err != nil {
						return fmt.Errorf("seeding enchanted mine required tool: %w", err)
					}
					gaveEnchantedTool = true
				}
			}
			if !gaveEnchantedTool {
				if toolSeeder, ok := agent.(ToolSeedAgent); ok {
					if err := toolSeeder.SeedGiveItem(ctx, cfg.MineRequiredTool, defaultMineRequiredToolCount); err != nil {
						return fmt.Errorf("seeding mine required tool: %w", err)
					}
				}
			}
		}
		if !cfg.MineTargetBuried {
			radius := cfg.MineSearchRadius
			if radius <= 0 {
				radius = DefaultConfig().MineSearchRadius
			}
			if err := agent.SeedNearbyBlock(ctx, cfg.MineTargetBlock, radius); err != nil {
				return fmt.Errorf("seeding mine target: %w", err)
			}
		}
	}
	if cfg.CraftTargetItem != "" {
		if err := seedCraftIngredientsFor(ctx, agent, cfg.CraftTargetItem, cfg.CraftGoalCount); err != nil {
			return fmt.Errorf("seeding craft ingredients: %w", err)
		}
	}
	if cfg.SleepSearchRadius > 0 {
		if bedSeeder, ok := agent.(SeedBedAgent); ok {
			if err := bedSeeder.SeedBed(ctx, cfg.SleepSearchRadius); err != nil {
				return fmt.Errorf("seeding bed: %w", err)
			}
		}
	}
	if cfg.PickupTargetItem != "" {
		// Optional, like ToolSeedAgent above: a SeedAgent that doesn't also
		// implement ItemDropSeedAgent is free to leave this task unseeded
		// rather than fail the episode over it (docs/plans/
		// RL_ACTION_SPACE_EXPANSION_II.md Phase 2) — *agent implements both,
		// so this only matters for a SeedAgent implementation that doesn't.
		if itemSeeder, ok := agent.(ItemDropSeedAgent); ok {
			radius := cfg.PickupSearchRadius
			if radius <= 0 {
				radius = DefaultConfig().PickupSearchRadius
			}
			if err := itemSeeder.SeedDroppedItem(ctx, cfg.PickupTargetItem, radius); err != nil {
				return fmt.Errorf("seeding pickup target: %w", err)
			}
		}
	} else if cfg.PickupAnyItem {
		// No specific item name to drop for "any item" mode — seeds a
		// fixed, cheap placeholder (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
		// item 1) so the task is still seedable standalone, the same way
		// every other task's seeder picks something concrete rather than
		// leaving the episode to depend on whatever happens to already be
		// lying around.
		if itemSeeder, ok := agent.(ItemDropSeedAgent); ok {
			radius := cfg.PickupSearchRadius
			if radius <= 0 {
				radius = DefaultConfig().PickupSearchRadius
			}
			if err := itemSeeder.SeedDroppedItem(ctx, anyItemPickupSeedItem, radius); err != nil {
				return fmt.Errorf("seeding pickup target (any item): %w", err)
			}
		}
	}
	if cfg.FlyTargetActive {
		// Optional, same pattern as ToolSeedAgent/ItemDropSeedAgent above.
		if flightSeeder, ok := agent.(FlightSeedAgent); ok {
			if err := flightSeeder.SeedElytra(ctx); err != nil {
				return fmt.Errorf("seeding flight elytra: %w", err)
			}
		}
	}
	if cfg.RideVehicleType != "" {
		// Optional, same pattern as the other task branches above.
		if vehicleSeeder, ok := agent.(VehicleSeedAgent); ok {
			radius := cfg.RideSearchRadius
			if radius <= 0 {
				radius = DefaultConfig().RideSearchRadius
			}
			// tame=true unconditionally: an untamed horse/donkey/mule
			// refuses mounting at all (see agent.SeedVehicle's own doc
			// comment), so there's no real-episode case where an
			// untamed instance would be useful here. The resulting
			// entity ID isn't needed here — Environment resolves its
			// own target position/ID separately via refreshRideTarget.
			if _, err := vehicleSeeder.SeedVehicle(ctx, cfg.RideVehicleType, radius, true); err != nil {
				return fmt.Errorf("seeding ride vehicle: %w", err)
			}
		}
	}
	if cfg.CombatTargetMobType != "" {
		// Optional, same pattern as the other task branches above.
		if combatSeeder, ok := agent.(CombatSeedAgent); ok {
			radius := cfg.CombatRadius
			if radius <= 0 {
				radius = DefaultConfig().CombatRadius
			}
			// The resulting entity ID isn't needed here — Environment
			// resolves its own target position/ID separately via
			// refreshCombatTarget.
			if _, err := combatSeeder.SeedCombatMob(ctx, cfg.CombatTargetMobType, int(radius)); err != nil {
				return fmt.Errorf("seeding combat mob: %w", err)
			}
		}
	}
	if cfg.AvoidTargetMobType != "" {
		// Optional, same pattern as the other task branches above
		// (docs/plans/27-stealth-avoidance-task-kind.md, local to
		// mc-rsi-trainer and untracked). Unlike CombatRadius's single
		// value, avoid needs a range: starting too close would put most
		// avoidProfiles entries' SafeRadius already violated before the
		// policy takes a single action (see agent.SeedAvoidMob's own doc
		// comment for why this can't reuse SeedEntity's fixed-offset
		// placement combat/creeper/spear/mace all share above).
		if avoidSeeder, ok := agent.(AvoidSeedAgent); ok {
			radius := cfg.AvoidRadius
			if radius <= 0 {
				radius = DefaultConfig().AvoidRadius
			}
			// The resulting entity ID isn't needed here — Environment
			// resolves its own target position/ID separately via
			// refreshAvoidTarget. minDistance is half of maxDistance: far
			// enough to not already violate a typical SafeRadius at
			// spawn, close enough to still be reachable within
			// AvoidRadius's own search.
			if _, err := avoidSeeder.SeedAvoidMob(ctx, cfg.AvoidTargetMobType, int(radius)/2, int(radius)); err != nil {
				return fmt.Errorf("seeding avoid mob: %w", err)
			}
		}
	}
	if cfg.CreeperGunpowderActive {
		// Optional, same pattern as the other task branches above.
		if creeperSeeder, ok := agent.(CreeperSeedAgent); ok {
			radius := cfg.CreeperGunpowderRadius
			if radius <= 0 {
				radius = DefaultConfig().CreeperGunpowderRadius
			}
			// The resulting entity ID isn't needed here — Environment
			// resolves its own target position/ID separately via
			// refreshCreeperTarget.
			if _, err := creeperSeeder.SeedCreeperForGunpowder(ctx, int(radius)); err != nil {
				return fmt.Errorf("seeding creeper for gunpowder: %w", err)
			}
		}
	}
	if cfg.SpearChargeTargetMobType != "" {
		// Optional, same pattern as the other task branches above.
		if spearSeeder, ok := agent.(SpearSeedAgent); ok {
			radius := cfg.SpearChargeRadius
			if radius <= 0 {
				radius = DefaultConfig().SpearChargeRadius
			}
			// The resulting entity ID isn't needed here — Environment
			// resolves its own target position/ID separately via
			// refreshSpearTarget.
			if _, err := spearSeeder.SeedSpearMob(ctx, cfg.SpearChargeTargetMobType, int(radius)); err != nil {
				return fmt.Errorf("seeding spear mob: %w", err)
			}
		}
	}
	if cfg.MaceSmashTargetMobType != "" {
		// Optional, same pattern as the other task branches above.
		if maceSeeder, ok := agent.(MaceSeedAgent); ok {
			radius := cfg.MaceSmashRadius
			if radius <= 0 {
				radius = DefaultConfig().MaceSmashRadius
			}
			// The resulting entity ID isn't needed here — Environment
			// resolves its own target position/ID separately via
			// refreshMaceTarget. SeedElevatedPlatform re-resolves the same
			// mob to place its platform, called only once the mob itself
			// is known to exist.
			if _, err := maceSeeder.SeedMaceMob(ctx, cfg.MaceSmashTargetMobType, int(radius)); err != nil {
				return fmt.Errorf("seeding mace mob: %w", err)
			}
			if err := maceSeeder.SeedElevatedPlatform(ctx, cfg.MaceSmashTargetMobType, int(radius)); err != nil {
				return fmt.Errorf("seeding mace elevated platform: %w", err)
			}
		}
	}
	if cfg.UnlockVaultSearchRadius > 0 {
		// Optional, same pattern as the other task branches above.
		if vaultKeySeeder, ok := agent.(VaultKeySeedAgent); ok {
			if err := vaultKeySeeder.SeedVaultKey(ctx); err != nil {
				return fmt.Errorf("seeding vault key: %w", err)
			}
		}
	}
	if cfg.SeedTrialOmenSeconds > 0 {
		// Optional, same pattern as the other task branches above
		// (docs/plans/28-trial-chamber-readiness.md, local to
		// mc-rsi-trainer and untracked, gap 5). Amplifier 0: the trial
		// spawner's own ominous check is a plain hasStatusEffect test
		// (TrialSpawnerData.java's findPlayerWithOmen,
		// source-confirmed), not amplifier-sensitive, so there's no
		// reason to seed anything above the base level.
		if omenSeeder, ok := agent.(TrialOmenSeedAgent); ok {
			if err := omenSeeder.SeedStatusEffect(ctx, trialOmenEffectName, cfg.SeedTrialOmenSeconds, 0); err != nil {
				return fmt.Errorf("seeding trial omen: %w", err)
			}
		}
	}
	if cfg.ChainStage == 0 && cfg.PlaceTargetItem != "" {
		// ToolSeedAgent is the base SeedAgent's own optional capability
		// already used for Config.MineRequiredTool — reused as-is, no new
		// capability needed (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md
		// item 2).
		if toolSeeder, ok := agent.(ToolSeedAgent); ok {
			if err := toolSeeder.SeedGiveItem(ctx, cfg.PlaceTargetItem, 1); err != nil {
				return fmt.Errorf("seeding standalone place target: %w", err)
			}
		}
	}
	return nil
}

// FarSeedAgent is the optional capability composite "go there, then
// mine/craft" episodes need: placing a block, or a crafting table plus the
// craft ingredients, at a specific position instead of beside the bot.
// Environment.Reset returns errFarSeedRequiresFarSeedAgent if it poses such
// an episode (with a Seeder set) to an agent without it.
type FarSeedAgent interface {
	// SeedBlockAt places blockName at (x, y, z).
	SeedBlockAt(ctx context.Context, blockName string, x, y, z int) error
	// SeedCraftIngredientsAt gives the bot itemName's ingredients (clearing
	// its inventory first, like SeedAgent.SeedCraftIngredients) and, if the
	// recipe needs a crafting table, places one at (x, y, z).
	SeedCraftIngredientsAt(ctx context.Context, itemName string, x, y, z int) error
}

// CountedCraftSeedAgent is the optional capability a craft episode asking
// for more than one item (Config.CraftGoalCount) needs: ingredients enough
// for count of itemName. Without it, such an episode gets one craft's worth.
type CountedCraftSeedAgent interface {
	SeedCraftIngredientsFor(ctx context.Context, itemName string, count int) error
	SeedCraftIngredientsAtFor(ctx context.Context, itemName string, count, x, y, z int) error
}

// seedCraftIngredientsFor seeds ingredients for count of itemName, through
// CountedCraftSeedAgent when count is above one and the agent has it.
func seedCraftIngredientsFor(ctx context.Context, agent SeedAgent, itemName string, count int) error {
	if counted, ok := agent.(CountedCraftSeedAgent); ok && count > 1 {
		return counted.SeedCraftIngredientsFor(ctx, itemName, count)
	}
	return agent.SeedCraftIngredients(ctx, itemName)
}

// EntitySeedAgent is the optional capability a Combat episode needs
// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 0/5): summoning a
// hostile mob to fight, and cleaning it up at Reset if the episode didn't
// kill it. Not folded into SeedAgent: a chat-command-only session without
// RCON must never be required to implement it, same reasoning as
// ToolSeedAgent/FarSeedAgent.
type EntitySeedAgent interface {
	// SeedEntity ensures a live instance of mobType exists within radius
	// blocks of the bot (summoning one via RCON if none is), returning its
	// entity ID — see agent.SeedEntity's doc comment for exactly how nbt
	// is used.
	SeedEntity(ctx context.Context, mobType string, radius int, nbt string) (entityID int32, err error)
	// ClearEntitiesOfType kills every live instance of mobType within
	// radius blocks of (x, y, z) — see agent.ClearEntitiesOfType's doc
	// comment.
	ClearEntitiesOfType(ctx context.Context, x, y, z, radius int, mobType string) error
}

// VehicleSeedAgent is the optional capability a Mob Riding episode needs
// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 0/4): summoning a
// rideable vehicle, and cleaning it up at Reset. ClearEntitiesOfType has
// the same shape as EntitySeedAgent's own method of that name (a type+
// radius kill works identically for a vehicle as for a hostile mob) — an
// agent implementing both only needs one real method to satisfy both
// interfaces.
type VehicleSeedAgent interface {
	// SeedVehicle ensures a (if tame, tamed) instance of vehicleType
	// exists within radius blocks of the bot, returning its entity ID —
	// see agent.SeedVehicle's doc comment.
	SeedVehicle(ctx context.Context, vehicleType string, radius int, tame bool) (entityID int32, err error)
	ClearEntitiesOfType(ctx context.Context, x, y, z, radius int, mobType string) error
}

// ItemDropSeedAgent is the optional capability an Item Pickup episode needs
// when posed from a cold inventory rather than piggybacking on a mine
// task's own drop (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 0/2).
type ItemDropSeedAgent interface {
	// SeedDroppedItem drops one itemName on the ground within radius
	// blocks of the bot — see agent.SeedDroppedItem's doc comment.
	SeedDroppedItem(ctx context.Context, itemName string, radius int) error
}

// FlightSeedAgent is the optional capability a Flight episode needs
// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 3): giving the bot an
// elytra (equipped) and a working firework-rocket supply.
type FlightSeedAgent interface {
	// SeedElytra ensures the bot has an elytra equipped and a working
	// firework-rocket supply — see agent.SeedElytra's doc comment.
	SeedElytra(ctx context.Context) error
}

// VaultKeySeedAgent is the optional capability an UnlockVault episode needs
// (docs/plans/28-trial-chamber-readiness.md, local to mc-rsi-trainer and
// untracked, gap 3): giving the bot a trial key and equipping it, in one
// call — same "give and equip, so the episode is about the approach, not
// inventory management" reasoning as CombatSeedAgent/SpearSeedAgent/
// MaceSeedAgent's own weapon seeding below, not ToolSeedAgent's own
// give-only MineRequiredTool convention (that tool gets equipped by the
// mine action itself; UnlockVaultAt does not — it only ever uses whatever
// is already in the main hand, matching ActionUseVault's own legality gate
// requiring the key already equipped before dispatch is even allowed).
type VaultKeySeedAgent interface {
	// SeedVaultKey ensures the bot has a trial key and has it equipped —
	// see agent.SeedVaultKey's own doc comment.
	SeedVaultKey(ctx context.Context) error
}

// trialOmenEffectName is the status effect Config.SeedTrialOmenSeconds
// seeds — source-confirmed (TrialSpawnerData.java's findPlayerWithOmen)
// as what a nearby trial spawner actually checks a player for, distinct
// from the broader minecraft:bad_omen used for raids (which that same
// method also accepts, but only by first converting it to this effect -
// seeding this one directly skips that indirection).
const trialOmenEffectName = "minecraft:trial_omen"

// TrialOmenSeedAgent is the optional capability a SeedTrialOmenSeconds
// episode needs (docs/plans/28-trial-chamber-readiness.md, local to
// mc-rsi-trainer and untracked, gap 5): applying an arbitrary status
// effect via RCON. Deliberately the same generic shape as
// agent.SeedStatusEffect itself, not a trial-omen-specific method -
// nothing here needs a narrower capability than that function already
// is.
type TrialOmenSeedAgent interface {
	// SeedStatusEffect applies effectName to the bot for durationSeconds
	// at amplifier, and waits for it to sync — see
	// agent.SeedStatusEffect's own doc comment.
	SeedStatusEffect(ctx context.Context, effectName string, durationSeconds int, amplifier int) error
}

// CombatSeedAgent is the optional capability a Combat episode needs
// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 5): summoning a
// non-aggressive mob to fight and equipping a weapon, in one call.
type CombatSeedAgent interface {
	// SeedCombatMob ensures a live instance of mobType within radius
	// blocks of the bot (via SeedEntity) and a weapon equipped — see
	// agent.SeedCombatMob's own doc comment.
	SeedCombatMob(ctx context.Context, mobType string, radius int) (entityID int32, err error)
}

// AvoidSeedAgent is the optional capability an avoid episode needs
// (docs/plans/27-stealth-avoidance-task-kind.md, local to mc-rsi-trainer
// and untracked): summoning a hostile mob to flee from, at a distance
// (not the fixed 2-block offset SeedEntity's other callers above share)
// so the episode doesn't start with the policy's SafeRadius already
// violated. No weapon equip, unlike CombatSeedAgent — avoid needs none.
type AvoidSeedAgent interface {
	// SeedAvoidMob ensures a live, AI-enabled instance of mobType exists
	// between minDistance and maxDistance blocks of the bot (deliberately
	// not NoAI-tagged - managing a live threat is the whole point of this
	// task, same reasoning as agent.SeedCreeperForGunpowder's own doc
	// comment) — see agent.SeedAvoidMob's own doc comment.
	SeedAvoidMob(ctx context.Context, mobType string, minDistance, maxDistance int) (entityID int32, err error)
}

// CreeperSeedAgent is the optional capability a creeper-gunpowder episode
// needs (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 5): summoning a
// live creeper and equipping a melee weapon, in one call.
type CreeperSeedAgent interface {
	// SeedCreeperForGunpowder ensures a live creeper within radius blocks
	// of the bot (via SeedEntity) and a melee weapon equipped — see
	// agent.SeedCreeperForGunpowder's own doc comment.
	SeedCreeperForGunpowder(ctx context.Context, radius int) (entityID int32, err error)
}

// SpearSeedAgent is the optional capability a SpearCharge episode needs
// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 6): summoning a
// live mob and equipping a spear, in one call.
type SpearSeedAgent interface {
	// SeedSpearMob ensures a live instance of mobType within radius
	// blocks of the bot (via SeedEntity) and a spear equipped — see
	// agent.SeedSpearMob's own doc comment.
	SeedSpearMob(ctx context.Context, mobType string, radius int) (entityID int32, err error)
}

// MaceSeedAgent is the optional capability a MaceSmash episode needs
// (docs/plans/RL_ACTION_SPACE_EXPANSION_III.md item 7): summoning a live
// mob and equipping a mace, plus building the elevated platform the
// smash's own falling-attack window depends on.
type MaceSeedAgent interface {
	// SeedMaceMob ensures a live instance of mobType within radius
	// blocks of the bot (via SeedEntity) and a mace equipped — see
	// agent.SeedMaceMob's own doc comment.
	SeedMaceMob(ctx context.Context, mobType string, radius int) (entityID int32, err error)
	// SeedElevatedPlatform builds the platform a MaceSmash episode falls
	// from, positioned relative to the nearest live mobType instance
	// within radius blocks of the bot — see agent.SeedElevatedPlatform's
	// own doc comment. Called only after SeedMaceMob has ensured that mob
	// exists.
	SeedElevatedPlatform(ctx context.Context, mobType string, radius int) error
}

// ChainSeedAgent is the optional capability multi-step chain episodes
// (Config.ChainStage) need on top of FarSeedAgent: starting each one from an
// empty inventory and with no stray drops lying around. A drop a previous
// episode left near the tree, or near where the bot stood, would otherwise
// be picked up by a later episode as a free log.
type ChainSeedAgent interface {
	// ClearInventory empties the bot's inventory.
	ClearInventory(ctx context.Context) error
	// ClearDroppedItems removes dropped item entities within radius blocks
	// of (x, y, z).
	ClearDroppedItems(ctx context.Context, x, y, z, radius int) error
}
