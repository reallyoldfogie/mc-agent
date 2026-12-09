package rlenv

import "testing"

func TestAvoidProfileForKnownMobTypesReturnsTheirOwnProfile(t *testing.T) {
	cases := []struct {
		mobType string
		want    avoidDangerProfile
	}{
		{"ravager", avoidDangerProfile{SafeRadius: 10, VisibilityGated: true}},
		{"vindicator", avoidDangerProfile{SafeRadius: 8, VisibilityGated: true}},
		{"pillager", avoidDangerProfile{SafeRadius: 10, VisibilityGated: true}},
		{"evoker", avoidDangerProfile{SafeRadius: 14, VisibilityGated: true}},
		{"vex", avoidDangerProfile{SafeRadius: 8, VisibilityGated: false}},
	}
	for _, c := range cases {
		if got := avoidProfileFor(c.mobType); got != c.want {
			t.Errorf("avoidProfileFor(%q) = %+v, want %+v", c.mobType, got, c.want)
		}
	}
}

func TestAvoidProfileForNormalizesMinecraftPrefixAndCase(t *testing.T) {
	want := avoidProfileFor("vex")
	variants := []string{"minecraft:vex", "Vex", "MINECRAFT:VEX", "  vex  "}
	for _, v := range variants {
		if got := avoidProfileFor(v); got != want {
			t.Errorf("avoidProfileFor(%q) = %+v, want %+v (same as bare \"vex\")", v, got, want)
		}
	}
}

func TestAvoidProfileForUnlistedMobTypeReturnsDefault(t *testing.T) {
	if got := avoidProfileFor("minecraft:zombie"); got != defaultAvoidProfile {
		t.Errorf("avoidProfileFor(%q) = %+v, want defaultAvoidProfile %+v", "minecraft:zombie", got, defaultAvoidProfile)
	}
}

// TestAvoidProfileForWardenReturnsDefault regression-pins the Phase B2
// deferral itself (docs/plans/27-stealth-avoidance-task-kind.md, local to
// mc-rsi-trainer and untracked): the wire metadata-key index Minecraft
// assigns WardenEntity.ANGER hasn't been derived yet (likely by counting
// DataTracker/SynchedEntityData registrations up the class hierarchy in
// decompiled source, mc-agent's own established method for this kind of
// key — see models/metadata_keys.go — not necessarily a live RCON
// capture) — this must keep failing loudly if someone adds a "warden"
// entry to avoidProfiles without having derived and verified that key
// first.
func TestAvoidProfileForWardenReturnsDefault(t *testing.T) {
	if got := avoidProfileFor("minecraft:warden"); got != defaultAvoidProfile {
		t.Errorf("avoidProfileFor(%q) = %+v, want defaultAvoidProfile %+v (Phase B2 not yet landed)", "minecraft:warden", got, defaultAvoidProfile)
	}
}

func TestAvoidProfileForEmptyMobTypeReturnsDefault(t *testing.T) {
	if got := avoidProfileFor(""); got != defaultAvoidProfile {
		t.Errorf("avoidProfileFor(\"\") = %+v, want defaultAvoidProfile %+v", got, defaultAvoidProfile)
	}
}
