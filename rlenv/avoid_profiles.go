package rlenv

import "strings"

// avoidDangerProfile is one hostile mob type's danger geometry for the
// avoid task kind - docs/plans/27-stealth-avoidance-task-kind.md (local to
// mc-rsi-trainer, untracked) gap 5's resolved design: a single scalar
// "safe radius" shared across every mob type doesn't hold (an Evoker's
// fang-cast range exceeds melee reach; a Vex clips through walls), so
// danger geometry is a per-mob-type lookup, not a single Config field.
type avoidDangerProfile struct {
	// SafeRadius feeds Φ (see avoidPhi in reward.go): the mob-type-specific
	// distance beyond which the bot counts as safe from it.
	SafeRadius float64
	// VisibilityGated is true when cover genuinely helps against this mob
	// type - Φ/failure then only count the mob while it's line-of-sight
	// visible (FindNearestVisibleEntityOfType). False means the mob's
	// danger ignores walls (a Vex clips through them) and Φ/failure use a
	// raw, non-visibility-gated distance instead. Either way, the
	// observation vector's own avoidDx/Dy/Dz/avoidVisible (observation.go)
	// stay visibility-gated regardless of this flag - a real player can't
	// perceive a mob's exact position through a wall just because that
	// mob's own attack can reach through it; see refreshAvoidTarget's own
	// doc comment in environment.go for the full reasoning.
	VisibilityGated bool
	// FailureOnThreatState is docs/plans/29-ancient-city-readiness.md
	// (local to mc-rsi-trainer, untracked) gap 3's resolved design: for
	// most mobs, waiting for an actual landed hit (Environment.Step's own
	// avoid-failure check) is a fine failure condition, because one hit is
	// survivable and distance-shaping still carries useful signal before
	// that. For a Warden, a single hit is close to a one-shot kill, so
	// waiting for it is nearly equivalent to waiting for the episode to
	// already be over - the right failure condition is *reaching* a given
	// anger band, not *being hit*. The zero value, AngrinessCalm, means
	// "no override, use the existing on-hit failure rule" - every entry
	// below except "warden" leaves this unset.
	FailureOnThreatState Angriness
}

// Angriness names a Warden's CLIENT_ANGER_LEVEL threshold band
// (WardenEntity's own 0-150 scale, wardenMaxAnger in observation.go) -
// used only as avoidDangerProfile.FailureOnThreatState's value type.
// AngrinessCalm is deliberately the zero value: an avoidDangerProfile that
// never sets this field means "no anger-based failure condition at all,"
// not "fails the instant anger is merely nonzero."
type Angriness int

const (
	AngrinessCalm Angriness = iota
	AngrinessAgitated
	AngrinessAngry
)

// hasReachedAngriness reports whether anger (WardenEntity's own
// CLIENT_ANGER_LEVEL, 0-150) has reached or passed the named band's
// threshold - source-confirmed thresholds (docs/plans/
// 29-ancient-city-readiness.md gap 3's resolved design): AGITATED at 40,
// ANGRY at 80. AngrinessCalm always reports false here, regardless of
// anger's value - it's FailureOnThreatState's "no override" zero value,
// never a real band to compare against.
func hasReachedAngriness(anger int32, state Angriness) bool {
	switch state {
	case AngrinessAgitated:
		return anger >= 40
	case AngrinessAngry:
		return anger >= 80
	default:
		return false
	}
}

// defaultAvoidProfile is used for any AvoidTargetMobType with no explicit
// avoidProfiles entry, so a curriculum run can never accidentally train
// against a mob with no danger model at all - a moderate radius, cover
// assumed to help, per plan 27's own resolved design.
var defaultAvoidProfile = avoidDangerProfile{SafeRadius: 12, VisibilityGated: true}

// avoidProfiles' SafeRadius/VisibilityGated values below are each grounded
// in that mob type's own decompiled vanilla attack/cast-range source
// (../mc-data-gen/extractedSrc/1.21.11/, same source and confidence level
// plan 27's own "Resolved design" section used for the Warden's 16-block
// vibration range) - not arbitrary placeholders, picked 2026-12-10. What
// this still isn't: validated against real training behavior. Plan 27's
// own "data-lookup/tuning task for implementation time" note still holds
// in that narrower sense - these are the starting values that task starts
// from, not a claim that they're already the right numbers for a trained
// policy. Keyed by the same normalized (lowercase, no "minecraft:" prefix)
// type-name string avoidProfileFor produces.
var avoidProfiles = map[string]avoidDangerProfile{
	// ravager: melee only (goalSelector just adds MeleeAttackGoal;
	// RavagerEntity.getAttackBox only contracts the hitbox by 0.05, no
	// reach change) - true reach is MobEntity.ATTACK_RANGE (sqrt(2.04)-0.6
	// ≈ 0.83 blocks) added to both bodies' own half-widths, roughly 2
	// blocks center-to-center for a ravager-sized body. 10 is a generous
	// margin over that, sized for its speed/charge closing distance and
	// the attack's own stun effect (expensive to eat even once).
	"ravager": {SafeRadius: 10, VisibilityGated: true},
	// vindicator: melee only (plain MeleeAttackGoal, no override) - same
	// ATTACK_RANGE-derived reach as ravager above but a player-sized body,
	// so true reach is smaller (~1.4 blocks). 8 keeps a comparable margin.
	"vindicator": {SafeRadius: 8, VisibilityGated: true},
	// pillager: CrossbowAttackGoal's own 8.0F constructor argument
	// (PillagerEntity.initGoals) only gates when it approaches/retreats to
	// re-range itself - CrossbowAttackGoal.tick()'s actual shootAt call
	// fires once READY_TO_ATTACK and visible, with no distance check at
	// all, so no flat distance is genuinely safe while visible. 16 (not a
	// tighter melee-scale number) matches rlenv.DefaultConfig's own
	// AvoidRadius search default - the shaping cutoff is sized to "as far
	// as the episode looks for it," not to the attack's own range, since
	// the attack has no such cap.
	"pillager": {SafeRadius: 16, VisibilityGated: true},
	// evoker: EvokerEntity.ConjureFangsGoal.castSpell's own "far" branch
	// (target >= 3 blocks away) spawns 16 fangs at distance
	// `1.25 * (i + 1)` for i in 0..15 along the straight line toward the
	// target, so the line's own maximum reach from the evoker is exactly
	// 1.25 * 16 = 20.0 blocks - not a guess, the literal source constant.
	// Still plan 27's own stated simplification (a uniform radius, not the
	// fang line's true 1-D geometry).
	"evoker": {SafeRadius: 20, VisibilityGated: true},
	// vex: ChargeTargetGoal's own tick() only calls tryAttack on an actual
	// bounding-box intersection - melee only, same as ravager/vindicator,
	// just non-visibility-gated because it clips through walls to close
	// that short reach unexpectedly (VexEntity has no custom attack range
	// of its own). 8 matches vindicator's own melee-reach margin.
	"vex": {SafeRadius: 8, VisibilityGated: false},
	// warden: 16-block vibration-listener range (VibrationCallback.RANGE,
	// plan 27's gap-3 resolution), wall-indifferent like the vex entry
	// above but for an unrelated reason (vibration, not wall-clipping).
	// Phase B2 - EntityMetadataKeyWardenAnger (models/metadata_keys.go) is
	// live-confirmed, so this entry is no longer blocked the way the prior
	// comment here described. FailureOnThreatState: AngrinessAngry per
	// plan 29's gap-3 resolution - a landed hit is close to a one-shot
	// kill, so reaching ANGRY (anger >= 80) is the failure condition
	// instead of waiting for the hit itself.
	"warden": {SafeRadius: 16, VisibilityGated: false, FailureOnThreatState: AngrinessAngry},
	// breeze: BreezeShootTask's own MAX_SQUARED_RANGE = 256 gives a literal
	// 16-block wind-charge attack range (sqrt(256) = 16) - docs/plans/
	// 28-trial-chamber-readiness.md (local to mc-rsi-trainer, untracked)
	// gap 2's own "Resolved design." VisibilityGated: true, unlike the vex/
	// warden entries above: a wind charge is an aimed ranged attack
	// requiring line of sight to the target (AbstractWindChargeEntity's own
	// shoot path), not something that reaches through walls the way a
	// vex's charge or a warden's vibration sense does.
	"breeze": {SafeRadius: 16, VisibilityGated: true},
}

// avoidProfileFor normalizes mobType the same way combat.Classify
// (combat/target.go) does - lowercase, "minecraft:" prefix stripped -
// duplicated inline rather than imported: avoid doesn't need Classify's
// hostile/neutral/player categorization, just this one normalization
// step, and two lines isn't worth a cross-package coupling for.
func avoidProfileFor(mobType string) avoidDangerProfile {
	name := strings.ToLower(strings.TrimSpace(mobType))
	name = strings.TrimPrefix(name, "minecraft:")
	if p, ok := avoidProfiles[name]; ok {
		return p
	}
	return defaultAvoidProfile
}

// isWardenMobType reports whether mobType (in whatever casing/prefix form
// Config.AvoidTargetMobType holds) normalizes to the Warden - gates the
// Warden-specific anger/pose observation reads (environment.go) the same
// way avoidProfileFor's own lookup is keyed, reusing its exact
// normalization rather than a third copy of it.
func isWardenMobType(mobType string) bool {
	name := strings.ToLower(strings.TrimSpace(mobType))
	name = strings.TrimPrefix(name, "minecraft:")
	return name == "warden"
}

// isWoolBlockName reports whether blockName (as LiveAgent.BlockNameAt
// returns it, e.g. "minecraft:red_wool") is one of the 16 wool colors -
// docs/plans/29-ancient-city-readiness.md (local to mc-rsi-trainer,
// untracked) gap 2's one-line data check: every wool color's own item
// data (mc-data-gen) carries the minecraft:dampens_vibrations tag
// (confirmed against data/1.21.11/items/minecraft/magenta_wool.json,
// representative of all 16), and all 16 share this exact "_wool"
// block-name suffix - there is no separate plain "minecraft:wool" block
// to also match. A suffix check, not a full tag-registry lookup, the
// same pragmatic "match the known name(s) directly" approach
// vaultBlockName/isWardenMobType already use elsewhere in this codebase.
func isWoolBlockName(blockName string) bool {
	name := strings.ToLower(strings.TrimSpace(blockName))
	name = strings.TrimPrefix(name, "minecraft:")
	return strings.HasSuffix(name, "_wool")
}
