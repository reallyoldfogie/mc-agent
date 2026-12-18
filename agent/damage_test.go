package agent

import (
	"testing"
	"time"
)

// TestDamageTypeIsHostileClassification pins down the hostile/routine
// split docs/plans/34-sudden-damage-interrupt.md (local to mc-rsi-trainer
// and untracked) settled on - including the operator's explicit decision
// that explosion/player_explosion count as hostile.
func TestDamageTypeIsHostileClassification(t *testing.T) {
	hostile := []string{
		"arrow", "mob_attack", "mob_attack_no_aggro", "mob_projectile",
		"player_attack", "sting", "mace_smash", "spear", "trident",
		"thrown", "sonic_boom", "wither_skull", "explosion", "player_explosion",
	}
	for _, name := range hostile {
		if !damageTypeIsHostile(name) {
			t.Errorf("damageTypeIsHostile(%q) = false, want true", name)
		}
	}
	routine := []string{
		"fall", "drown", "starve", "lava", "cactus", "in_fire", "on_fire",
		"freeze", "cramming", "out_of_world", "generic", "wither",
	}
	for _, name := range routine {
		if damageTypeIsHostile(name) {
			t.Errorf("damageTypeIsHostile(%q) = true, want false", name)
		}
	}
	if damageTypeIsHostile("") {
		t.Error(`damageTypeIsHostile("") = true, want false - unresolved names are handled by the caller's own fail-safe, not here`)
	}
}

// TestGetLastDamageEventKnownAndZeroValue checks GetLastDamageEvent's
// known/zero-value shape before and after recordDamageEvent, mirroring
// GetLastHeardWardenSound's own contract.
func TestGetLastDamageEventKnownAndZeroValue(t *testing.T) {
	a := &agent{}

	if _, _, _, _, _, _, known := a.GetLastDamageEvent(); known {
		t.Fatal("GetLastDamageEvent should report known=false before any damage is recorded")
	}

	a.recordDamageEvent(10, 0, 20, true, true)
	x, y, z, hasPosition, hostile, secondsAgo, known := a.GetLastDamageEvent()
	if !known {
		t.Fatal("GetLastDamageEvent should report known=true after recordDamageEvent")
	}
	if x != 10 || y != 0 || z != 20 {
		t.Fatalf("position = (%v,%v,%v), want (10,0,20)", x, y, z)
	}
	if !hasPosition || !hostile {
		t.Fatalf("hasPosition=%v hostile=%v, want true,true", hasPosition, hostile)
	}
	if secondsAgo < 0 || secondsAgo > 1 {
		t.Fatalf("secondsAgo = %v, want close to 0 immediately after recordDamageEvent", secondsAgo)
	}

	a.recordDamageEvent(0, 0, 0, false, false)
	_, _, _, hasPosition, hostile, _, known = a.GetLastDamageEvent()
	if !known {
		t.Fatal("GetLastDamageEvent should still report known=true after a second event")
	}
	if hasPosition || hostile {
		t.Fatalf("hasPosition=%v hostile=%v, want false,false for the second (routine, no-position) event", hasPosition, hostile)
	}
}

// TestDamageSignalCloseAndReplace checks DamageSignal/fireDamageSignal's
// condition-variable-broadcast semantics: a damage event with nobody
// waiting is a no-op, and multiple concurrent waiters each observe the
// same close.
func TestDamageSignalCloseAndReplace(t *testing.T) {
	a := &agent{}

	// No-op when nobody has ever called DamageSignal.
	a.fireDamageSignal()

	ch1 := a.DamageSignal()
	ch2 := a.DamageSignal()
	if ch1 != ch2 {
		t.Fatal("DamageSignal should return the same channel across calls until it fires")
	}

	const waiters = 3
	done := make(chan struct{}, waiters)
	for i := 0; i < waiters; i++ {
		go func() {
			<-a.DamageSignal()
			done <- struct{}{}
		}()
	}
	// Give the waiters a moment to actually block on the channel before
	// firing, so this test can't pass by coincidence (each waiter arming
	// its own distinct channel after the fire would still compile and
	// could still flake green).
	time.Sleep(20 * time.Millisecond)

	a.fireDamageSignal()

	for i := 0; i < waiters; i++ {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatalf("waiter %d never observed the fireDamageSignal close", i)
		}
	}

	// A fresh DamageSignal call after firing must arm a new, open channel.
	ch3 := a.DamageSignal()
	select {
	case <-ch3:
		t.Fatal("a freshly-armed DamageSignal channel should not already be closed")
	default:
	}
}
