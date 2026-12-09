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
}

// defaultAvoidProfile is used for any AvoidTargetMobType with no explicit
// avoidProfiles entry, so a curriculum run can never accidentally train
// against a mob with no danger model at all - a moderate radius, cover
// assumed to help, per plan 27's own resolved design. Also what a Warden
// resolves to today: vibration-detection (gap 3/Phase B2, deferred) needs
// WardenEntity.ANGER's own wire metadata-key index, not yet derived.
// Likely NOT blocked on a live RCON capture, on reflection — this
// project's own established methodology for exactly this kind of
// per-entity-type key (see models/metadata_keys.go's
// EntityMetadataKeyHorseFlags/HappyGhastStayingStill/
// FireworkShooterEntityID) is counting DataTracker/SynchedEntityData
// registration calls up the class hierarchy in decompiled source, which
// WardenEntity.ANGER is presumably just as derivable by - simply not yet
// done, and still expected to need re-deriving per MC protocol version
// the same way those other keys were each re-verified across several
// versions rather than assumed constant. See docs/plans/27's own
// "Vibration-detected mobs (Warden) are explicitly out of this table for
// now" line.
var defaultAvoidProfile = avoidDangerProfile{SafeRadius: 12, VisibilityGated: true}

// avoidProfiles holds starting values only, not tuned - the same
// "data-lookup/tuning task for implementation time" plan 27's own resolved
// design deliberately leaves open rather than pinning exact numbers on
// paper. Keyed by the same normalized (lowercase, no "minecraft:" prefix)
// type-name string avoidProfileFor produces.
var avoidProfiles = map[string]avoidDangerProfile{
	"ravager":    {SafeRadius: 10, VisibilityGated: true},
	"vindicator": {SafeRadius: 8, VisibilityGated: true},
	"pillager":   {SafeRadius: 10, VisibilityGated: true}, // ranged, wider than melee
	"evoker":     {SafeRadius: 14, VisibilityGated: true}, // fang-cast range exceeds melee; plan 27's own stated simplification (uniform radius, not true line geometry)
	"vex":        {SafeRadius: 8, VisibilityGated: false}, // clips through walls
	// "warden" deliberately absent - see defaultAvoidProfile's own doc
	// comment.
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
