package rlenv

import "github.com/reallyoldfogie/mc-agent/models"

// LiveAgent is the surface Environment needs from a bot session: full
// command-dispatch capability (so mapped actions can run through the same
// models.ActionRegistry the chat-command path uses), health/food tracking
// (so reward and observations can see damage/hunger), and reading back a
// single block's name by position (so mine reward can tell whether the
// target block actually changed — see reward.go and
// Environment.resolveMineTarget). *agent.agent satisfies this once it
// implements models.HealthProvider — see agent/tracking.go's Health method
// — and already implements BlockNameAt via models.WorldOperations
// (agent/actions.go). Only BlockNameAt is pulled in here, not all of
// WorldOperations (GetWorld() World) — raw World/BlockShapeManager access
// is a separate, optional capability (WalkabilityAgent, walkability.go),
// not part of LiveAgent's own required contract.
type LiveAgent interface {
	models.CommandAgent
	models.HealthProvider

	// Name returns this bot's configured name (models.AgentConfig.Name) -
	// the same name mc-agent's own structured logs tag as agent=<name>.
	// Added 2026-12-03 so Environment's plain log.Printf lines (Step's
	// dispatch-resolution logging) can carry the same tag: those lines
	// have no per-agent context today, so a stuck/repeated target
	// couldn't be traced back to which of the parallel envs produced it
	// without cross-referencing timestamps against the structured logs by
	// hand.
	Name() string

	// BlockNameAt returns the block name at the given integer block
	// position (e.g. "minecraft:stone"), "minecraft:air" if broken/empty,
	// or an "unknown"/placeholder string if the chunk isn't loaded or the
	// state can't be resolved — see agent/actions.go's BlockNameAt.
	BlockNameAt(ix, iy, iz int) string

	// InventoryCount returns how many units of itemName the bot currently
	// holds — see agent.InventoryCount's doc comment (agent/craft.go) for
	// exactly which slots count. Used by the craft task's reward to judge
	// "did crafting actually produce more of the target item" from a
	// before/after count delta — docs/plans/RL_TRAINING_LOOP_PLAN.md
	// Phase 1d, the craft analogue of BlockNameAt's role for mine.
	InventoryCount(itemName string) int

	// Craftable reports whether itemName's recipe currently looks
	// assembleable from held ingredients — see agent.Craftable's doc
	// comment for exactly what "looks" means (an approximate signal, not a
	// guarantee). Used by the craftReady observation feature
	// (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 1c).
	Craftable(itemName string) bool

	// IsEquipped reports whether itemName is currently equipped — worn in
	// an armor slot, or held in the main hand — mirroring the two things
	// agent.Equip itself can do (wear armor/elytra, hold anything else).
	// Used by the equipReady observation feature and ActionEquip's reward
	// (docs/plans/RL_ACTION_SPACE_EXPANSION_II.md Phase 1), the equip-task
	// analogue of Craftable's role for the craft task.
	IsEquipped(itemName string) bool

	// IsMounted reports whether the bot is currently riding a vehicle —
	// see agent.IsMounted's own doc comment. Used by the isMounted
	// observation feature and ActionMount's reward (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_II.md Phase 4).
	IsMounted() bool

	// GetEntityHealth returns a tracked entity's last-known health, and
	// whether it's currently tracked at all — see agent.GetEntityHealth's
	// own doc comment. Used by Combat's reward to judge a kill on a
	// specific resolved entity ID (docs/plans/
	// RL_ACTION_SPACE_EXPANSION_II.md Phase 5).
	GetEntityHealth(entityID int32) (health float32, found bool)

	// GetEntityTypeID resolves an entity type name (e.g.
	// "minecraft:vex") to its registry type ID — see
	// models.PlanAgent.GetEntityTypeID's own doc comment. Used alongside
	// FindNearestEntityByType by Environment.avoidDangerDistanceNow's raw,
	// non-visibility-gated lookup for mob types whose danger ignores
	// walls (docs/plans/27-stealth-avoidance-task-kind.md, local to
	// mc-rsi-trainer and untracked).
	GetEntityTypeID(entityName string) (int32, bool)

	// FindNearestEntityByType finds the nearest tracked entity of a given
	// type ID to a position, honoring the same perception-effects cap
	// FindNearestVisibleEntityOfType's own underlying lookup does when
	// honorPerceptionEffects is true — see models.Agent.
	// FindNearestEntityByType's own doc comment. Unlike
	// FindNearestVisibleEntityOfType, this does no line-of-sight check at
	// all - deliberately, for Environment.avoidDangerDistanceNow's
	// VisibilityGated:false case, where the whole point is a raw distance
	// regardless of occlusion.
	FindNearestEntityByType(entityType int32, x, y, z float64, honorPerceptionEffects bool) (entityID int32, distance float64, found bool)

	// GetWardenAnger reports a tracked Warden's last-known
	// CLIENT_ANGER_LEVEL (0-150) - see agent.GetWardenAnger's own doc
	// comment. known is false until the server's first SetEntityMetadata
	// for this field arrives. Used by Environment's Warden-specific
	// observation reads, gated on avoidVisible (docs/plans/
	// 27-stealth-avoidance-task-kind.md Phase B2, local to mc-rsi-trainer
	// and untracked).
	GetWardenAnger(entityID int32) (anger int32, known bool)

	// GetEntityPoseName reports a tracked entity's last-seen EntityPose
	// name (e.g. "roaring") - see agent.GetEntityPoseName's own doc
	// comment. Used the same way GetWardenAnger is, for the
	// avoidWardenRoaring observation feature.
	GetEntityPoseName(entityID int32) (poseName string, known bool)

	// GetCreeperIgnited reports a tracked creeper's last-known IGNITED
	// flag (true for roughly the ~1.5s it visibly hisses and swells
	// before detonating) - see agent.GetCreeperIgnited's own doc
	// comment. known is false until the server's first
	// SetEntityMetadata for this field arrives. Used by Environment's
	// ambient creeperIgnited observation read (docs/plans/
	// 31-cross-task-mob-reactivity.md Part 5, local to mc-rsi-trainer
	// and untracked) - deliberately not gated on any task Kind, the
	// same way GetLastHeardWardenSound below isn't.
	GetCreeperIgnited(entityID int32) (ignited bool, known bool)

	// GetLastHeardWardenSound reports the position and age (seconds
	// since heard) of the most recently recognized Warden roar/
	// sonic-boom/attack-impact sound - see agent.GetLastHeardWardenSound's
	// own doc comment. known is false if none has ever been heard this
	// connection. Not gated on avoidVisible or on AvoidTargetMobType at
	// all - hearing doesn't require seeing or even targeting a Warden.
	GetLastHeardWardenSound() (x, y, z, secondsAgo float64, known bool)

	// GetLastDamageEvent reports the position (x/z only - y is never
	// resolved, see agent.lastDamageEvent's own doc comment), whether a
	// position resolved at all, whether it classified as hostile (a mob/
	// player/projectile attack, not routine environmental damage), and
	// age (seconds since it happened) of the most recent damage this bot
	// took - see agent.GetLastDamageEvent's own doc comment
	// (docs/plans/34-sudden-damage-interrupt.md, mc-rsi-trainer, local/
	// untracked). known is false if no damage has ever been recorded
	// this connection. Not gated on any task Kind, the same way
	// GetLastHeardWardenSound isn't.
	GetLastDamageEvent() (x, y, z float64, hasPosition, hostile bool, secondsAgo float64, known bool)

	// DamageSignal returns a channel that closes the next time this
	// agent takes damage after this call - see agent.DamageSignal's own
	// doc comment. Environment.awaitStep races its dispatch wait against
	// this so a hit landing mid-action interrupts that wait immediately,
	// rather than only being noticed at the next Step boundary.
	DamageSignal() <-chan struct{}

	// GetLastSculkShriek reports the position, age (seconds since
	// heard), and monotonic sequence number of the most recently
	// recognized sculk-shriek world event - see
	// agent.GetLastSculkShriek's own doc comment (docs/plans/
	// 29-ancient-city-readiness.md, local to mc-rsi-trainer and
	// untracked, gap 1). known is false if none has ever happened this
	// connection. Not gated on any config at all, the same way
	// GetLastHeardWardenSound isn't.
	GetLastSculkShriek() (x, y, z, secondsAgo float64, seq uint64, known bool)

	// GetLastSculkWarningSound reports the level (1-4), age (seconds
	// since heard), and monotonic sequence number of the most recently
	// recognized Warden nearby-warning sound - see
	// agent.GetLastSculkWarningSound's own doc comment (same plan, gap
	// 1, Part 4d). known is false if none has ever been heard this
	// connection.
	GetLastSculkWarningSound() (level int, secondsAgo float64, seq uint64, known bool)

	// GetHeldLodestoneTarget reports the GlobalPos a currently held or
	// offhand compass is bound to, if any - see
	// agent.GetHeldLodestoneTarget's own doc comment (docs/plans/
	// 27-stealth-avoidance-task-kind.md gap 4, local to mc-rsi-trainer and
	// untracked). Not gated on any task kind or config at all - a bound
	// compass is observable state regardless of what the current episode
	// is doing, the same way GetLastHeardWardenSound isn't gated on
	// AvoidTargetMobType.
	GetHeldLodestoneTarget() (dimension string, x, y, z int64, tracked, known bool)

	// GetBlockPropertiesAt returns the named blockstate properties of the
	// block at integer coordinates - see models.WorldOperations'
	// GetBlockPropertiesAt (its own doc comment covers why this is free,
	// local data). Used by refreshVaultTarget to read vault_state
	// (docs/plans/28-trial-chamber-readiness.md, local to mc-rsi-trainer
	// and untracked, gap 3's resolution).
	GetBlockPropertiesAt(ix, iy, iz int) (props map[string]string, loaded bool)
}
