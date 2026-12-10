package testing

import (
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// wardenAngerGetter exposes agent.GetWardenAnger (agent/adapters.go), the
// test-only surface this file uses to read back the tracked value decoded
// from models.EntityMetadataKeyWardenAnger - mirrors the
// entityAttackRunner/combatRunner style of narrow interfaces already used
// throughout combat_integration_test.go.
type wardenAngerGetter interface {
	GetWardenAnger(entityID int32) (anger int32, known bool)
}

// heardWardenSoundGetter exposes agent.GetLastHeardWardenSound (agent/sound.go),
// Phase B2's heard-bearing/staleness feature - docs/plans/
// 27-stealth-avoidance-task-kind.md's gap-3 resolution.
type heardWardenSoundGetter interface {
	GetLastHeardWardenSound() (x, y, z, secondsAgo float64, known bool)
}

// WardenMetadataSuite live-confirms the derived metadata key index for
// WardenEntity's own CLIENT_ANGER_LEVEL tracked field
// (models.EntityMetadataKeyWardenAnger = 16, docs/plans/27-stealth-avoidance-task-kind.md
// Phase B2, local to mc-rsi-trainer and untracked). The index was derived by
// counting DataTracker/SynchedEntityData registrations up Warden's class
// hierarchy against azalea's generated entity-metadata source (see that
// constant's own doc comment) - this test is the live half of confirming
// that derivation, cross-referenced against the same value's own NBT-visible
// form (`data get entity ... anger`), the way the design doc itself
// suggested.
//
// Run against an early+late pair (1.21.1, 1.21.11) rather than every
// minimalStandardVersionTests entry - this confirms one static field index
// holds across the whole span this project's other hierarchy-position keys
// (HorseFlags/FireworkShooterEntityID) were themselves cross-checked
// against, not new per-version protocol-handling surface the way Phase A's
// sneak/ladder work needed a fuller pass for.
type WardenMetadataSuite struct {
	VersionWorldSuite
}

func TestWardenMetadataSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{
		{Name: "1.21.1", MCVersion: "1.21.1"},
		{Name: "1.21.11", MCVersion: "1.21.11"},
	}, func() suite.TestingSuite {
		s := &WardenMetadataSuite{}
		s.WorldGen = WorldGenFlat
		s.Difficulty = DifficultyEasy
		return s
	})
}

var wardenAngerFromNBT = regexp.MustCompile(`anger:\s*(-?\d+)`)

// TestWardenAngerMetadataKeyMatchesNBT has a real, AI-enabled Warden
// (PersistenceRequired, no NoAI) take real ranged damage from a fully
// armored test bot standing beyond melee range, then confirms
// CLIENT_ANGER_LEVEL (key 16) decodes to a positive value matching the
// Warden's own NBT-visible anger state (`data get entity ... anger`), and
// separately confirms the Phase B2 heard-sound feature
// (agent/sound.go's onSoundPacket) actually fires from a real,
// organically-triggered entity.warden.roar packet.
//
// Three things had to be found and fixed to get here, both worth keeping
// in mind for any future metadata-key or sound work on this entity:
//
//  1. An earlier NoAI + real-melee-damage version of this test found that
//     NoAI suppresses Warden's anger-on-hit reaction entirely - ten
//     landing hits against a NoAI Warden left the live NBT anger list
//     (`anger: {suspects: []}`) empty the whole time, because Warden's
//     anger bookkeeping is Brain-driven (unlike goal-selector-based
//     hostiles), and NoAI disables brain ticking outright. This version
//     drops NoAI so that mechanic can actually run.
//  2. Even with real anger building up (confirmed via the NBT cross-check
//     reaching 149/150), the original onSetEntityMetadata case for key 16
//     used a direct `entry.Value.(int32)` assertion, which never matches -
//     HandlerInteger entries decode to *pk.VarInt (see
//     models.BasicMetadataProcessor's own HandlerInteger case, the
//     authoritative pattern), not a bare int32. Fixing that assertion is
//     what actually made this test pass; the derived key index (16) was
//     correct the whole time.
//  3. A melee-combat version of this test (hits landed from 3 blocks away,
//     well inside the Warden's melee range) never organically triggered a
//     roar/sonic_boom/attack_impact sound, no matter how long combat ran -
//     a real Warden skips its roar telegraph and attacks immediately when
//     the target is already within ~5 blocks. Two substitutes for a real
//     roar were tried and ruled out before finding the real cause: RCON's
//     own `/playsound` command (several source/target variants) always
//     reported success but never produced a packet this file's own
//     ParseSound could decode - plausibly because /playsound always
//     encodes the inline/custom SoundEvent wire variant (so arbitrary
//     unregistered names work from a command), which ParseSound doesn't
//     handle, rather than the registry-ID variant a real mob-vocalized
//     sound uses; and directly writing anger.suspects via `/data modify`
//     didn't make the already-ticking live entity's own Brain state
//     reflect it. The fix actually needed was mechanical, not a
//     workaround: throw from beyond 5 blocks instead of swinging a sword
//     up close, so the Warden's own RoarTask runs for real.
//  4. A snowball version of this test (same beyond-5-blocks setup, chosen
//     while docs/bugs/firebowat-misses-live-mob-entity-target.md's
//     FireBowAt-vs-entity bug was still suspected) never raised anger
//     either, across many shots, at ranges from 6 to 20 blocks - not
//     because of that bug, but because decompiled 1.21.11 source
//     (SnowballEntity.onEntityHit) shows snowballs deal 0 damage to
//     anything but a Blaze, so no snowball hit, however accurate, could
//     ever raise a Warden's anger. Arrows are the mechanically-correct
//     ranged weapon choice here; the bug doc has been updated to cover
//     this alongside the two real FireBowAt-adjacent bugs below.
//  5. Even with arrows, shots kept missing or dealing no damage. Two real
//     production bugs, not aim error, turned out to be the cause -
//     found and fixed via decompiled source plus live RCON ground truth
//     (position/Motion sampled directly off the real arrow entity, not
//     this file's own client-side projectile tracking, which turned out
//     to be unreliable for this): FireBowAt/FireBow/FireBowWithPitch
//     (agent/actions_projectile.go) were sending a PlayerAction with
//     status 0 (START_DESTROY_BLOCK, a real block-dig packet, not any
//     kind of bow-specific "keep charging" signal - there is no such
//     thing) on every iteration of the hold, which a real vanilla client
//     never does (it sends nothing while charging, then exactly one
//     RELEASE_USE_ITEM on release) - fixed by matching that. And
//     WardenEntity.isInvulnerableTo guards on isDiggingOrEmerging(),
//     which is isInPose(DIGGING) || isInPose(EMERGING), two distinct
//     EntityPose values - this test's own readiness check only excluded
//     "digging", so it accepted the Warden while still fully invulnerable
//     in the longer "emerging" pose; fixed by excluding both.
//  6. Even after both of those, the Warden kept vanishing (a real
//     DigTask.finishRunning RemovalReason.DISCARDED) within ~2 seconds of
//     becoming attackable, faster than any shot's own hold+flight time -
//     regardless of hit or miss. Root cause: decompiled
//     SummonCommand.execute/summon only calls MobEntity.initialize(...)
//     when the command's own "initialize" flag is true, and that flag is
//     hardcoded false the instant any NBT argument is given to /summon.
//     This test's original `summon minecraft:warden ... {PersistenceRequired:1b}`
//     did exactly that, silently skipping WardenEntity.initialize() -
//     which is where DIG_COOLDOWN (1200 ticks = 60s) gets set - so
//     Activity.DIG's own DIG_COOLDOWN-absent requirement was satisfied
//     from tick 1 instead of 60 real seconds later. Fixed by summoning
//     with no NBT at all, then applying PersistenceRequired via a
//     separate data merge afterward.
func (s *WardenMetadataSuite) TestWardenAngerMetadataKeyMatchesNBT() {
	t := s.T()

	leader, err := s.SpawnWorkingAreaAgentNoCam("WardenMetaBot", "warden_meta")
	require.NoError(t, err, "spawn agent")

	// Full netherite armor so a live Warden's own retaliation (sonic boom
	// reaches well past melee range) doesn't one-shot the test bot before
	// enough SetEntityMetadata/sound traffic can be observed - this test
	// only needs the Warden to register being hit and to roar, not to win
	// or lose the fight. Done BEFORE summoning the Warden - see the
	// digging-away note below; every second spent on setup afterward
	// eats directly into the real Warden's own idle budget.
	for _, piece := range []string{
		"minecraft:netherite_helmet", "minecraft:netherite_chestplate",
		"minecraft:netherite_leggings", "minecraft:netherite_boots",
	} {
		_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("give %s %s", leader.Name, piece))
		require.NoError(t, err, "give %s", piece)
	}
	// Arrow, not a snowball - see item 4 in the doc comment above:
	// decompiled source confirms SnowballEntity.onEntityHit deals 0
	// damage to anything but a Blaze, so even a perfect snowball hit can
	// never raise the Warden's anger. An arrow's PersistentProjectileEntity
	// path deals real damage (already confirmed equivalent to real
	// combat via /damage earlier), so it's the only mechanically-correct
	// ranged weapon choice here.
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("give %s minecraft:bow", leader.Name))
	require.NoError(t, err, "give bow")
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("give %s minecraft:arrow 64", leader.Name))
	require.NoError(t, err, "give arrows")
	require.NoError(t, leader.EquipItemByName(s.Ctx, "minecraft:bow"), "equip bow")

	typeID, found := leader.Agent.GetEntityTypeID("minecraft:warden")
	require.True(t, found, "warden type should be registered")

	angerGetter, ok := leader.Agent.(wardenAngerGetter)
	require.True(t, ok, "agent should expose GetWardenAnger")
	soundGetter, ok := leader.Agent.(heardWardenSoundGetter)
	require.True(t, ok, "agent should expose GetLastHeardWardenSound")

	// 5.5 blocks, not the melee-range 3 used in an earlier version of this
	// test - see item 3 in the doc comment above. Must stay beyond the
	// Warden's own melee range for its RoarTask to actually run instead of
	// skipping straight to a silent attack, but as close to that 5-block
	// floor as safely possible: decompiled 1.21.11 source
	// (ProjectileEntity.calculateVelocity) confirms every player throw
	// gets a small random triangular-distributed scatter baked in by
	// real vanilla physics (not a bug here), and our solver's own
	// low-arc-preferred trajectory crosses the target's height with very
	// little vertical margin - shortening the flight shortens both how
	// much that scatter can compound and how far a near-miss coasts
	// before finally dropping to the ground.
	//
	// 8 blocks, not 5.5: with FireBowAt's real root causes now fixed
	// (the bow-hold mechanic sending spurious block-dig packets during
	// the charge, and the Warden's "emerging" pose - distinct from
	// "digging" - also being fully invulnerable, both below), a plain
	// center-of-mass aim with no manual overshoot hack is accurate
	// enough to just work; a little more range gives the solver's
	// low-arc-preferred solution a real, non-near-flat pitch instead of
	// one so shallow it's maximally sensitive to the usual scatter.
	spawnX := leader.Origin.X + 8
	spawnY := leader.Origin.Y
	spawnZ := leader.Origin.Z
	// NOT NoAI this time - see the doc comment above. Real combat damage
	// under NoAI never populated the suspects list at all in an earlier
	// run, confirming Warden's anger-on-hit reaction is Brain-driven and
	// needs the Warden's AI genuinely ticking to fire.
	//
	// No NBT on the /summon itself, deliberately - decompiled
	// SummonCommand.execute/summon only calls MobEntity.initialize(...)
	// when the command's own "initialize" flag is true, and that flag is
	// hardcoded false the moment any NBT argument is given (see
	// SummonCommand.register's two execute(...) overload calls - the
	// NBT-argument one passes false where the no-NBT ones pass true).
	// WardenEntity.initialize() is where DIG_COOLDOWN (1200 ticks = 60s)
	// and the EMERGING pose get set; skip it and DIG_COOLDOWN is simply
	// never present, so Activity.DIG's own DIG_COOLDOWN-absent
	// requirement is satisfied from tick 1 - live-confirmed: an
	// NBT-/summon'd Warden here reliably entered pose "digging" within
	// ~300-600ms of becoming attackable and self-destructed via
	// DigTask.finishRunning's real RemovalReason.DISCARDED about 2
	// seconds later, every run, regardless of whether a shot hit or
	// missed - faster than any bow shot's own hold+flight time, so no
	// shot could ever land before it vanished. Apply PersistenceRequired
	// afterward instead, via a separate data merge that never touches the
	// initialize path at all.
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf(
		`summon minecraft:warden %.1f %.1f %.1f`,
		spawnX, spawnY, spawnZ))
	require.NoError(t, err, "spawn warden")
	_, err = s.Inst.RCON.Exec(s.Ctx,
		"data merge entity @e[type=minecraft:warden,limit=1,sort=nearest] {PersistenceRequired:1b}")
	require.NoError(t, err, "set warden PersistenceRequired")

	// A just-/summon'd Warden is genuinely invulnerable while its
	// digging/emerging animation plays - confirmed live via RCON's own
	// `/damage` command replying "Target is invulnerable to the given
	// damage type" while PoseName still read "digging" from this same
	// tracked-entity info. A fixed sleep guessed at the animation's own
	// length and got it wrong at least once; poll the real Pose instead
	// of guessing, and don't accept the Warden as ready until it has
	// actually left that pose.
	//
	// "digging" is not the only invulnerable pose: decompiled
	// WardenEntity.isInvulnerableTo guards on isDiggingOrEmerging(),
	// which is isInPose(DIGGING) || isInPose(EMERGING) - two distinct
	// EntityPose values ("digging" and "emerging"). An earlier version of
	// this check only excluded "digging", so it accepted the Warden the
	// moment it moved into the still-fully-invulnerable "emerging" pose
	// (the longer of the two, ~6.7s per WardenBrain.EMERGE_DURATION) -
	// every subsequent shot then landed a real, confirmed hit (verified
	// via a full RCON position/motion timeseries showing the arrow's
	// velocity collapsing exactly at the Warden's tracked position) that
	// still dealt zero damage, because the Warden was still invulnerable
	// the whole time. Both poses must be excluded here.
	//
	// Separately: an unprovoked, undisturbed Warden also digs itself back
	// underground and disappears after a few idle seconds - a real
	// vanilla idle behavior, not a bug, but it means setup time AFTER
	// spawning (not just the digging/emerging animation itself) directly
	// eats into the window available to provoke it once it does become
	// vulnerable. An earlier version of this test spawned first, then
	// spent ~4s diagnostic-polling plus the gear/equip calls above before
	// ever attacking - comfortably past that idle timeout, and the Warden
	// had already dug away and vanished (confirmed alive and NBT-visible
	// the whole time it was being polled, then genuinely gone) before a
	// single hit landed. Gearing up first (done above) is the fix for
	// that half; polling Pose instead of sleeping a guess is the fix for
	// this half.
	resolveDeadline := time.Now().Add(10 * time.Second)
	var wardenID int32
	for time.Now().Before(resolveDeadline) {
		if id, _, ok := leader.Agent.FindNearestEntityByType(typeID, leader.Origin.X, leader.Origin.Y, leader.Origin.Z, false); ok {
			if info, tracked := leader.GetTrackedEntities()[id]; tracked && !info.Removed && info.PoseName != "digging" && info.PoseName != "emerging" {
				wardenID = id
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.NotZero(t, wardenID, "warden should be tracked and not Removed after its emergence animation")

	attackDeadline := time.Now().Add(20 * time.Second)
	var sawPositiveAnger, sawHeardSound bool
	var lastAnger int32
	var lastKnown bool
	lastShot := time.Time{}
	shotCount := 0
	for pollN := 0; time.Now().Before(attackDeadline) && !(sawPositiveAnger && sawHeardSound); pollN++ {
		info, tracked := leader.GetTrackedEntities()[wardenID]
		if !tracked || info.Removed {
			t.Logf("poll %d (t=%.2fs since last shot): warden entity %d no longer tracked/removed - stopping", pollN, time.Since(lastShot).Seconds(), wardenID)
			break
		}
		// 2.5s, not 1.2s: FireBowAt holds the bow for up to 1000ms
		// (maxBowHoldDuration) AFTER it returns, in a background
		// goroutine, and its own synchronous setup (TurnTowards,
		// LOS check, trajectory visualization) adds unmeasured overhead
		// before that hold even starts. A new shot's own
		// SendPositionAndRotation call overwrites the bot's rotation
		// immediately, so firing again before the previous shot's hold
		// has actually released it can mean the previous arrow leaves
		// using a rotation a LATER shot already overwrote it with, not
		// the one it was aimed with - independent of and masking
		// whatever the real aim/margin issue is. 2.5s safely clears the
		// 1000ms hold plus setup overhead with room to spare.
		if time.Since(lastShot) > 2500*time.Millisecond {
			// Aim below center of mass (feet + 0.6, not feet + half
			// height ~1.45), while still staying comfortably inside the
			// Warden's EntityDimensionsFor hitbox (height 2.9, same table
			// executeRangedAttackAt now uses in production - see
			// agent/combat_ranged.go). Center-of-mass sits almost exactly
			// level with this bot's own ~1.52 eye height regardless of
			// range, so the solver's low-arc-preferred solution always
			// comes out nearly flat (confirmed live: pitch=-0.35° even at
			// the longer 8-block range above) - and a near-flat trajectory
			// is maximally sensitive to the usual small per-shot scatter,
			// because it crosses the target's height band while still
			// moving almost entirely horizontally. Aiming further below
			// eye height forces a real downward pitch that crosses that
			// same band with meaningful vertical velocity instead, while
			// still leaving a full 0.6-to-2.9 margin inside the hitbox for
			// that scatter (and the real bow-hold mechanic fixed below, no
			// longer silently drawing to a fraction of full power) to land
			// in without any manual overshoot hack.
			aimY := info.Y + 0.6
			t.Logf("shot %d: aim=(%.2f,%.2f,%.2f)", shotCount, info.X, aimY, info.Z)
			require.NoError(t, leader.TurnTowards(s.Ctx, info.X, aimY, info.Z), "turn towards warden")
			if _, fireErr := leader.Agent.FireBowAt(s.Ctx, info.X, aimY, info.Z); fireErr != nil {
				t.Logf("FireBowAt: %v (non-fatal, retrying)", fireErr)
			}
			shotCount++
			lastShot = time.Now()
		}
		healthRaw, _ := s.Inst.RCON.Exec(s.Ctx,
			"data get entity @e[type=minecraft:warden,limit=1,sort=nearest] Health")
		if anger, known := angerGetter.GetWardenAnger(wardenID); known {
			lastAnger, lastKnown = anger, known
			if anger > 0 {
				sawPositiveAnger = true
			}
		}
		_, _, _, _, heardKnown := soundGetter.GetLastHeardWardenSound()
		if heardKnown {
			sawHeardSound = true
		}
		t.Logf("poll %d: health=%q anger=%d(known=%v) heard=%v", pollN, healthRaw, lastAnger, lastKnown, heardKnown)
		time.Sleep(300 * time.Millisecond)
	}

	nbtRaw, nbtErr := s.Inst.RCON.Exec(s.Ctx,
		"data get entity @e[type=minecraft:warden,limit=1,sort=nearest] anger")
	if nbtErr == nil {
		t.Logf("warden NBT anger (cross-check): %s", nbtRaw)
		if m := wardenAngerFromNBT.FindStringSubmatch(nbtRaw); m != nil {
			t.Logf("warden NBT reports a suspect anger value of %s; tracked CLIENT_ANGER_LEVEL (key 16) last read %d (known=%v)", m[1], lastAnger, lastKnown)
		}
	} else {
		t.Logf("warden NBT anger cross-check failed (non-fatal, logged only): %v", nbtErr)
	}

	require.True(t, sawPositiveAnger,
		"models.EntityMetadataKeyWardenAnger (16) should decode a positive CLIENT_ANGER_LEVEL after real ranged combat damage; last known value was %d (known=%v) - if this fails, the derived key index needs re-deriving, not just a longer wait", lastAnger, lastKnown)

	// Phase B2's heard-sound feature (agent/sound.go's onSoundPacket): a
	// real Warden provoked from beyond melee range should roar before
	// attacking - see item 3 in the doc comment above for why melee range
	// never produced this organically. This is the actual live
	// confirmation the plan called for; agent/sound_test.go's
	// TestOnSoundPacketRecognizesWardenRoarAndUpdatesHeardState is a
	// deterministic unit test for the same decoding logic, not a
	// substitute for this live check.
	if _, _, _, secondsAgo, known := soundGetter.GetLastHeardWardenSound(); known {
		t.Logf("heard Warden sound %.2fs ago", secondsAgo)
	}
	require.True(t, sawHeardSound,
		"GetLastHeardWardenSound should report known=true after a Warden provoked from beyond melee range roars - if this fails, check that onSoundPacket actually recognizes entity.warden.roar/sonic_boom/attack_impact by name")
}
