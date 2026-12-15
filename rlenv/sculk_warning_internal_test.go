package rlenv

import (
	"testing"
	"time"
)

// Part 4c/4d's pure decision core, tested directly against explicit
// wall-clock times rather than through a live agent or a real sleep -
// docs/plans/29-ancient-city-readiness.md (local to mc-rsi-trainer,
// untracked) gap 1. See nextSculkWarningState's own doc comment.

func TestNextSculkWarningStateFreshShriekWithinRangeIncreases(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{}
	got := nextSculkWarningState(cur, now, true, true, false, false, 0)
	if got.level != 1 {
		t.Fatalf("level = %d, want 1", got.level)
	}
	if !got.lastIncreaseAt.Equal(now) || !got.lastChangeAt.Equal(now) {
		t.Fatalf("lastIncreaseAt/lastChangeAt not updated to now")
	}
}

func TestNextSculkWarningStateShriekOutOfRangeDoesNotIncrease(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{}
	got := nextSculkWarningState(cur, now, true, false, false, false, 0)
	if got.level != 0 {
		t.Fatalf("level = %d, want 0 (shriek out of range)", got.level)
	}
}

func TestNextSculkWarningStateSuppressedByNearbyWarden(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{}
	got := nextSculkWarningState(cur, now, true, true, true, false, 0)
	if got.level != 0 {
		t.Fatalf("level = %d, want 0 (suppressed by nearby Warden)", got.level)
	}
}

func TestNextSculkWarningStateClampsAtMax(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{level: sculkWarningLevelMax, lastIncreaseAt: now.Add(-1 * time.Hour), lastChangeAt: now.Add(-1 * time.Hour)}
	got := nextSculkWarningState(cur, now, true, true, false, false, 0)
	if got.level != sculkWarningLevelMax {
		t.Fatalf("level = %d, want clamped at %d", got.level, sculkWarningLevelMax)
	}
}

func TestNextSculkWarningStateRespectsIncreaseCooldown(t *testing.T) {
	now := time.Now()
	// Increased 1 second ago - well inside sculkWarnIncreaseCooldownSeconds.
	cur := sculkWarningMirrorState{level: 1, lastIncreaseAt: now.Add(-1 * time.Second), lastChangeAt: now.Add(-1 * time.Second)}
	got := nextSculkWarningState(cur, now, true, true, false, false, 0)
	if got.level != 1 {
		t.Fatalf("level = %d, want 1 (still on increase cooldown)", got.level)
	}
}

func TestNextSculkWarningStateIncreasesAgainAfterCooldownElapses(t *testing.T) {
	now := time.Now()
	// Increased well over sculkWarnIncreaseCooldownSeconds ago.
	cur := sculkWarningMirrorState{level: 1, lastIncreaseAt: now.Add(-2 * sculkWarnIncreaseCooldownSeconds * time.Second), lastChangeAt: now.Add(-2 * sculkWarnIncreaseCooldownSeconds * time.Second)}
	got := nextSculkWarningState(cur, now, true, true, false, false, 0)
	if got.level != 2 {
		t.Fatalf("level = %d, want 2 (cooldown elapsed)", got.level)
	}
}

func TestNextSculkWarningStateDirectSoundSetsAuthoritativeLevel(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{level: 1}
	got := nextSculkWarningState(cur, now, false, false, false, true, 3)
	if got.level != 3 {
		t.Fatalf("level = %d, want 3 (direct sound reading)", got.level)
	}
	if !got.lastChangeAt.Equal(now) {
		t.Fatalf("lastChangeAt not updated to now by direct sound reading")
	}
}

func TestNextSculkWarningStateDirectSoundTakesPriorityOverSameCallShriek(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{}
	// Both a fresh in-range shriek (would push level to 1) and a direct
	// sound reading of level 4 land in the same call - the direct
	// reading must win, per nextSculkWarningState's own doc comment.
	got := nextSculkWarningState(cur, now, true, true, false, true, 4)
	if got.level != 4 {
		t.Fatalf("level = %d, want 4 (direct sound overrides same-call shriek increase)", got.level)
	}
}

func TestNextSculkWarningStateDirectSoundClampsAtMax(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{}
	got := nextSculkWarningState(cur, now, false, false, false, true, 99)
	if got.level != sculkWarningLevelMax {
		t.Fatalf("level = %d, want clamped at %d", got.level, sculkWarningLevelMax)
	}
}

func TestNextSculkWarningStateDecaysAfterCooldownElapses(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{level: 2, lastChangeAt: now.Add(-2 * sculkWarnDecreaseCooldownSeconds * time.Second)}
	got := nextSculkWarningState(cur, now, false, false, false, false, 0)
	if got.level != 1 {
		t.Fatalf("level = %d, want 1 (decreased after decay cooldown elapsed)", got.level)
	}
	if !got.lastChangeAt.Equal(now) {
		t.Fatalf("lastChangeAt not advanced by decay")
	}
}

func TestNextSculkWarningStateDoesNotDecayBeforeCooldownElapses(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{level: 2, lastChangeAt: now.Add(-1 * time.Second)}
	got := nextSculkWarningState(cur, now, false, false, false, false, 0)
	if got.level != 2 {
		t.Fatalf("level = %d, want 2 (decay cooldown not yet elapsed)", got.level)
	}
}

func TestNextSculkWarningStateDoesNotDecayBelowZero(t *testing.T) {
	now := time.Now()
	cur := sculkWarningMirrorState{level: 0, lastChangeAt: now.Add(-2 * sculkWarnDecreaseCooldownSeconds * time.Second)}
	got := nextSculkWarningState(cur, now, false, false, false, false, 0)
	if got.level != 0 {
		t.Fatalf("level = %d, want 0 (never decays below zero)", got.level)
	}
}

func TestNextSculkWarningStateNoSignalLeavesStateUnchanged(t *testing.T) {
	now := time.Now()
	lastChange := now.Add(-5 * time.Second)
	cur := sculkWarningMirrorState{level: 2, lastChangeAt: lastChange}
	got := nextSculkWarningState(cur, now, false, false, false, false, 0)
	if got.level != 2 || !got.lastChangeAt.Equal(lastChange) {
		t.Fatalf("got %+v, want unchanged from %+v", got, cur)
	}
}
