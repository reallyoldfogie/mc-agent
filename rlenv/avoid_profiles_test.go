package rlenv

import "testing"

func TestAvoidProfileForKnownMobTypesReturnsTheirOwnProfile(t *testing.T) {
	cases := []struct {
		mobType string
		want    avoidDangerProfile
	}{
		{"ravager", avoidDangerProfile{SafeRadius: 10, VisibilityGated: true}},
		{"vindicator", avoidDangerProfile{SafeRadius: 8, VisibilityGated: true}},
		{"pillager", avoidDangerProfile{SafeRadius: 16, VisibilityGated: true}},
		{"evoker", avoidDangerProfile{SafeRadius: 20, VisibilityGated: true}},
		{"vex", avoidDangerProfile{SafeRadius: 8, VisibilityGated: false}},
		{"warden", avoidDangerProfile{SafeRadius: 16, VisibilityGated: false, FailureOnThreatState: AngrinessAngry}},
		{"breeze", avoidDangerProfile{SafeRadius: 16, VisibilityGated: true}},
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

// TestAvoidProfileForWardenReturnsItsOwnProfile confirms Phase B2's Warden
// entry (docs/plans/27-stealth-avoidance-task-kind.md, local to
// mc-rsi-trainer and untracked) is wired in, not the generic default: the
// 16-block vibration-listener range (VibrationCallback.RANGE), wall-
// indifferent like the Vex entry but for an unrelated reason (vibration,
// not wall-clipping), plus docs/plans/29-ancient-city-readiness.md (local
// to mc-rsi-trainer and untracked) gap 3's FailureOnThreatState override.
func TestAvoidProfileForWardenReturnsItsOwnProfile(t *testing.T) {
	want := avoidDangerProfile{SafeRadius: 16, VisibilityGated: false, FailureOnThreatState: AngrinessAngry}
	for _, v := range []string{"warden", "minecraft:warden", "Warden", "MINECRAFT:WARDEN"} {
		if got := avoidProfileFor(v); got != want {
			t.Errorf("avoidProfileFor(%q) = %+v, want %+v", v, got, want)
		}
	}
	if got := avoidProfileFor("minecraft:warden"); got == defaultAvoidProfile {
		t.Errorf("avoidProfileFor(%q) = defaultAvoidProfile, want its own Warden-specific entry", "minecraft:warden")
	}
}

func TestIsWardenMobType(t *testing.T) {
	for _, v := range []string{"warden", "minecraft:warden", "Warden", "  WARDEN  "} {
		if !isWardenMobType(v) {
			t.Errorf("isWardenMobType(%q) = false, want true", v)
		}
	}
	for _, v := range []string{"", "vex", "minecraft:zombie"} {
		if isWardenMobType(v) {
			t.Errorf("isWardenMobType(%q) = true, want false", v)
		}
	}
}

func TestAvoidProfileForEmptyMobTypeReturnsDefault(t *testing.T) {
	if got := avoidProfileFor(""); got != defaultAvoidProfile {
		t.Errorf("avoidProfileFor(\"\") = %+v, want defaultAvoidProfile %+v", got, defaultAvoidProfile)
	}
}
