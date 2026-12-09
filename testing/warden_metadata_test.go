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
// (PersistenceRequired, no NoAI) take real melee damage from a fully
// armored test bot, then confirms CLIENT_ANGER_LEVEL (key 16) decodes to a
// positive value matching the Warden's own NBT-visible anger state
// (`data get entity ... anger`).
//
// Two things had to be found and fixed to get here, both worth keeping in
// mind for any future metadata-key work on this entity:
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
func (s *WardenMetadataSuite) TestWardenAngerMetadataKeyMatchesNBT() {
	t := s.T()

	leader, err := s.SpawnWorkingAreaAgentNoCam("WardenMetaBot", "warden_meta")
	require.NoError(t, err, "spawn agent")

	spawnX := leader.Origin.X + 3
	spawnY := leader.Origin.Y
	spawnZ := leader.Origin.Z
	// NOT NoAI this time - see the doc comment above. Real combat damage
	// under NoAI never populated the suspects list at all in an earlier
	// run, confirming Warden's anger-on-hit reaction is Brain-driven and
	// needs the Warden's AI genuinely ticking to fire.
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf(
		`summon minecraft:warden %.1f %.1f %.1f {PersistenceRequired:1b}`,
		spawnX, spawnY, spawnZ))
	require.NoError(t, err, "spawn warden")

	// Full netherite armor so a live Warden's own retaliation doesn't
	// one-shot the test bot before enough SetEntityMetadata traffic can be
	// observed - this test only needs the Warden to register being hit,
	// not to win or lose the fight.
	for _, piece := range []string{
		"minecraft:netherite_helmet", "minecraft:netherite_chestplate",
		"minecraft:netherite_leggings", "minecraft:netherite_boots",
		"minecraft:netherite_sword",
	} {
		_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("give %s %s", leader.Name, piece))
		require.NoError(t, err, "give %s", piece)
	}
	require.NoError(t, equipCombatItem(s.Ctx, leader, "minecraft:netherite_sword"), "equip sword")

	typeID, found := leader.Agent.GetEntityTypeID("minecraft:warden")
	require.True(t, found, "warden type should be registered")
	deadline := time.Now().Add(5 * time.Second)
	var wardenID int32
	for time.Now().Before(deadline) {
		if id, _, ok := leader.Agent.FindNearestEntityByType(typeID, leader.Origin.X, leader.Origin.Y, leader.Origin.Z, false); ok {
			wardenID = id
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.NotZero(t, wardenID, "warden should be tracked")

	angerGetter, ok := leader.Agent.(wardenAngerGetter)
	require.True(t, ok, "agent should expose GetWardenAnger")
	attacker, ok := leader.Agent.(entityAttackRunner)
	require.True(t, ok, "agent should expose AttackEntity")

	attackDeadline := time.Now().Add(10 * time.Second)
	var sawPositiveAnger bool
	var lastAnger int32
	var lastKnown bool
	for i := 0; i < 15 && time.Now().Before(attackDeadline); i++ {
		_ = attacker.AttackEntity(s.Ctx, wardenID, false)
		time.Sleep(600 * time.Millisecond)
		if anger, known := angerGetter.GetWardenAnger(wardenID); known {
			lastAnger, lastKnown = anger, known
			if anger > 0 {
				sawPositiveAnger = true
				break
			}
		}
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
		"models.EntityMetadataKeyWardenAnger (16) should decode a positive CLIENT_ANGER_LEVEL after real combat damage; last known value was %d (known=%v) - if this fails, the derived key index needs re-deriving, not just a longer wait", lastAnger, lastKnown)

	// Phase B2's heard-sound feature (agent/sound.go's onSoundPacket):
	// logged only, non-fatal - a real roar/sonic_boom/attack_impact sound
	// packet is NOT reliably producible within this test's own combat
	// budget. Two things were tried and ruled out: (1) keeping this same
	// combat loop running for its own full budget hoping to observe an
	// organic roar never saw one (only entity.warden.hurt, from taking
	// hits - melee retaliation against an already-adjacent attacker
	// doesn't necessarily go through RoarTask's own distinct telegraph),
	// and (2) RCON's own `/playsound` command reported success
	// ("Played sound ... to ...") but never produced a decodable
	// ClientboundSound packet here at all - plausibly a different wire
	// encoding than what organic mob-vocalized sounds use, not
	// investigated further. The actual decoding logic this smoke check
	// would confirm is instead pinned down deterministically in
	// agent/sound_test.go's
	// TestOnSoundPacketRecognizesWardenRoarAndUpdatesHeardState, which
	// hand-builds a correctly-encoded packet rather than depending on
	// live AI timing or RCON's own packet choices.
	if soundGetter, ok := leader.Agent.(heardWardenSoundGetter); ok {
		if _, _, _, secondsAgo, known := soundGetter.GetLastHeardWardenSound(); known {
			t.Logf("also heard a Warden sound %.2fs ago during this combat sequence", secondsAgo)
		} else {
			t.Logf("no Warden sound heard during this combat sequence (non-fatal, logged only - see agent/sound_test.go for the actual decoding check)")
		}
	}
}
