package rlenv

import (
	"strings"

	"github.com/reallyoldfogie/mc-agent/combat"
)

// MobReaction is a mob type's cross-task reactivity classification -
// docs/plans/31-cross-task-mob-reactivity.md (local to mc-rsi-trainer,
// untracked) Part 1's resolved design. Unlike avoidDangerProfile (which
// only models danger geometry for mob types the avoid task already
// targets), this answers a different question: when a hostile mob shows
// up during some *other* task's episode, should engaging it via
// ActionCombat ever be legal, should fleeing it be the right call, or
// should it simply be ignored.
type MobReaction int

const (
	// ReactionIgnore is the zero value and the safe default: an
	// unrecognized or non-hostile mob type (combat.Classify reports
	// anything other than combat.Hostile - Neutral, Player, Unknown)
	// never triggers combat engagement or flee shaping via this
	// classifier, regardless of what else is going on in the episode.
	ReactionIgnore MobReaction = iota
	// ReactionFight is a combat.Hostile mob type with no avoidProfiles
	// entry - ordinary combat-capable hostiles (zombie, skeleton,
	// spider, creeper, ...) that ActionCombat already knows how to
	// engage safely via the existing combat/engagement primitives.
	ReactionFight
	// ReactionFlee is a combat.Hostile mob type that also has an
	// avoidProfiles entry (ravager, vindicator, pillager, evoker, vex,
	// warden, breeze) - mobs plan 27's avoid kind already treats as
	// dangerous enough to shape distance from rather than engage.
	ReactionFlee
)

// ClassifyMobReaction classifies mobType (in whatever casing/"minecraft:"
// prefix form a caller holds it in) for cross-task mob-reactivity
// purposes. Deliberately reuses two taxonomies that already exist in this
// codebase rather than inventing a third:
//   - combat.Classify (combat/target.go) is already the exhaustive
//     hostile/neutral/player categorization RankCombatTargetsWithPolicy
//     itself relies on - anything it doesn't call Hostile is never a
//     fight-or-flee candidate here either.
//   - avoidProfiles (avoid_profiles.go) is already the exact set of mob
//     types plan 27's avoid kind treats as "should generally be evaded,
//     not engaged." Every entry in that table (ravager, vindicator,
//     pillager, evoker, vex, warden, breeze) is independently confirmed
//     to also be combat.Hostile, so "has an avoidProfiles entry" is a
//     clean sub-partition of combat.Classify's Hostile set, not an
//     overlapping or contradictory second classification.
//
// A combat.Hostile type with no avoidProfiles entry (zombie, skeleton,
// spider, creeper, husk, drowned, ...) is ReactionFight. Anything
// combat.Classify doesn't call Hostile at all is ReactionIgnore.
func ClassifyMobReaction(mobType string) MobReaction {
	if combat.Classify(mobType) != combat.Hostile {
		return ReactionIgnore
	}
	name := strings.ToLower(strings.TrimSpace(mobType))
	name = strings.TrimPrefix(name, "minecraft:")
	if _, fleeWorthy := avoidProfiles[name]; fleeWorthy {
		return ReactionFlee
	}
	return ReactionFight
}
