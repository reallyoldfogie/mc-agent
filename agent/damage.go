package agent

import (
	"strings"
	"sync"
	"time"
)

// lastDamageEvent is the position/time/classification of the most recent
// ClientboundDamageEvent this bot itself took - see GetLastDamageEvent.
// Mirrors heardWardenSound's exact shape (agent/sound.go) - a one-time
// "fix," not continuous tracking.
//
// hasPosition is separate from known: a damage event always sets known,
// but onDamageEvent's own attacker-position fallback chain (direct entity
// -> cause entity -> packet's explicit source position) can still come up
// empty (e.g. starvation, or an attacker whose position was never tracked)
// - hasPosition says whether x/y/z mean anything this time, independent of
// whether an event happened at all.
type lastDamageEvent struct {
	x, y, z     float64
	hasPosition bool
	hostile     bool
	at          time.Time
	known       bool
}

// recordDamageEvent stores the position/classification of a just-handled
// ClientboundDamageEvent for GetLastDamageEvent - see onDamageEvent
// (agent/handlers.go), which calls this right after resolving the same
// attacker position it already computes for knockback.
func (a *agent) recordDamageEvent(x, y, z float64, hasPosition, hostile bool) {
	a.lastDamageEventMu.Lock()
	defer a.lastDamageEventMu.Unlock()
	a.lastDamageEvent = lastDamageEvent{x: x, y: y, z: z, hasPosition: hasPosition, hostile: hostile, at: time.Now(), known: true}
}

// GetLastDamageEvent reports the position (x/z only - see
// lastDamageEvent's own doc comment on why y is never resolved),
// classification, and age (seconds since it happened) of the most recent
// damage this bot took - known is false if no damage has ever been
// recorded this connection. age is computed fresh from time.Now() each
// call, not stored, the same way GetLastHeardWardenSound's age is -
// docs/plans/34-sudden-damage-interrupt.md (mc-rsi-trainer, local/
// untracked).
func (a *agent) GetLastDamageEvent() (x, y, z float64, hasPosition, hostile bool, secondsAgo float64, known bool) {
	a.lastDamageEventMu.Lock()
	defer a.lastDamageEventMu.Unlock()
	d := a.lastDamageEvent
	if !d.known {
		return 0, 0, 0, false, false, 0, false
	}
	return d.x, d.y, d.z, d.hasPosition, d.hostile, time.Since(d.at).Seconds(), true
}

// hostileDamageTypes is the set of minecraft:damage_type registry names
// (data/minecraft/damage_type/*.json, synced to every client as a network
// registry - never previously looked up anywhere in this codebase) that
// correspond to an attack from a mob, player, or projectile - the
// "ambush" case docs/plans/34-sudden-damage-interrupt.md is for - rather
// than routine environmental/self-inflicted damage (fall, drown, starve,
// lava, fire, freeze, cramming, etc). explosion/player_explosion are
// deliberately included (operator decision, 2026-12-17): something
// exploded near the bot that it didn't trigger itself, closer in kind to
// an ambush than to routine environmental damage.
var hostileDamageTypes = map[string]bool{
	"arrow":               true,
	"mob_attack":          true,
	"mob_attack_no_aggro": true,
	"mob_projectile":      true,
	"player_attack":       true,
	"sting":               true,
	"mace_smash":          true,
	"spear":               true,
	"trident":             true,
	"thrown":              true,
	"sonic_boom":          true,
	"wither_skull":        true,
	"explosion":           true,
	"player_explosion":    true,
}

// damageTypeIsHostile classifies a minecraft:damage_type registry name per
// hostileDamageTypes above. The registry's own entries come back fully
// namespaced ("minecraft:mob_attack", mirroring minecraft:entity_type's
// own "minecraft:player" shape, confirmed live - a first-pass version of
// this function compared against hostileDamageTypes' bare keys directly
// and always came back non-hostile against a real server) - normalized
// the same way rlenv.ClassifyMobReaction already normalizes a mob type
// name, so hostileDamageTypes' own keys can stay bare.
func damageTypeIsHostile(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.TrimPrefix(name, "minecraft:")
	return hostileDamageTypes[name]
}

// damageTypeName resolves a DamageEvent packet's numeric sourceTypeID to
// its minecraft:damage_type registry name, via the same generic
// by-ID registry lookup GetEntityTypeID's reverse direction already uses
// for minecraft:entity_type (agent/registry.go) - never previously wired
// for minecraft:damage_type. ok is false if the registry isn't ready or
// the ID isn't found - callers should treat that as hostile (see
// onDamageEvent's own call site: an unclassifiable damage event is the
// ambush case this signal is for, not the safe default).
func (a *agent) damageTypeName(id int32) (string, bool) {
	reg := a.GetRegistry("minecraft:damage_type")
	if reg == nil || !reg.IsReady() {
		return "", false
	}
	return reg.GetNameByID(id)
}

// damageSignalMu/damageSignal back DamageSignal/fireDamageSignal - a
// "damage bell," closed (not sent-on) each time onDamageEvent fires for
// this bot, then replaced, so any number of concurrent waiters each
// observe exactly one close. See DamageSignal's own doc comment for why
// this is a broadcast, not a queue.
type damageSignalState struct {
	mu sync.Mutex
	ch chan struct{}
}

// DamageSignal returns a channel that closes the next time this agent
// takes damage after this call - rlenv.Environment.awaitStep races its
// dispatch wait against this so a hit landing mid-action shortens that
// wait immediately, instead of only being noticed at the next Step
// boundary (docs/plans/34-sudden-damage-interrupt.md, mc-rsi-trainer,
// local/untracked - found live necessary: a single dispatched action can
// run for seconds, and waiting out whatever's left of it before reacting
// risks the bot dying from a second or third hit first).
//
// Call again after it closes to arm a fresh one. A damage event that
// lands with nobody currently holding a channel from this call is simply
// not remembered - this mirrors a condition-variable broadcast, not a
// queue, and that's the correct semantics here: the signal only matters
// while something is actively waiting on a Step's own dispatch; a damage
// event between Steps is already reflected in the next Step's own
// freshly-read health/observation state with nothing to interrupt.
func (a *agent) DamageSignal() <-chan struct{} {
	a.damageSignal.mu.Lock()
	defer a.damageSignal.mu.Unlock()
	if a.damageSignal.ch == nil {
		a.damageSignal.ch = make(chan struct{})
	}
	return a.damageSignal.ch
}

// fireDamageSignal closes the current DamageSignal channel (if anyone has
// ever asked for one) and clears it so the next DamageSignal call arms a
// fresh one. Called from onDamageEvent for any damage (not just hostile
// - drowning/fire/freezing need the same immediate wake as a mob hit;
// the hostile/environmental classification only affects the ambient
// observation signal, not this wake path).
func (a *agent) fireDamageSignal() {
	a.damageSignal.mu.Lock()
	defer a.damageSignal.mu.Unlock()
	if a.damageSignal.ch != nil {
		close(a.damageSignal.ch)
		a.damageSignal.ch = nil
	}
}
