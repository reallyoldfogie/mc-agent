package rlenv

import "testing"

func TestClassifyMobReactionFleeForEveryAvoidProfileEntry(t *testing.T) {
	for mobType := range avoidProfiles {
		if got := ClassifyMobReaction(mobType); got != ReactionFlee {
			t.Errorf("ClassifyMobReaction(%q) = %v, want ReactionFlee (every avoidProfiles entry)", mobType, got)
		}
	}
}

func TestClassifyMobReactionFightForOrdinaryHostiles(t *testing.T) {
	for _, mobType := range []string{"zombie", "skeleton", "spider", "husk", "drowned", "creeper", "zombified_piglin"} {
		if got := ClassifyMobReaction(mobType); got != ReactionFight {
			t.Errorf("ClassifyMobReaction(%q) = %v, want ReactionFight", mobType, got)
		}
	}
}

func TestClassifyMobReactionIgnoreForNonHostileOrUnknown(t *testing.T) {
	for _, mobType := range []string{"villager", "cow", "player", "not_a_real_mob"} {
		if got := ClassifyMobReaction(mobType); got != ReactionIgnore {
			t.Errorf("ClassifyMobReaction(%q) = %v, want ReactionIgnore", mobType, got)
		}
	}
}

func TestClassifyMobReactionNormalizesMinecraftPrefixAndCase(t *testing.T) {
	want := ClassifyMobReaction("warden")
	for _, v := range []string{"minecraft:warden", "Warden", "MINECRAFT:WARDEN", "  warden  "} {
		if got := ClassifyMobReaction(v); got != want {
			t.Errorf("ClassifyMobReaction(%q) = %v, want %v (same as bare \"warden\")", v, got, want)
		}
	}
}
