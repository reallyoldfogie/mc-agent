package testing

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reallyoldfogie/cRL-go/pkg/rl"
	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// AncientCityPrimitivesFlatSuite is docs/plans/29-ancient-city-readiness.md's Part 8 (local to
// mc-rsi-trainer and untracked, appended 2026-12-15), live-server coverage for the mc-agent
// primitives gaps 1-4 added for Ancient City/Warden readiness. Every test here places only the
// single block/item/mob each primitive actually needs via RCON - never a full generated
// structure - per Part 8's own "Key design decision": none of these primitives care whether
// they're embedded in a real jigsaw structure or a bare block in a flat test world. Mirrors
// AvoidFlatSuite's own single-MC-version/flat-world/no-policy-in-the-loop pattern.
//
// Gap 1 (sculk shriek/warning-level) gets its own separate suite
// (SculkShriekerWarningFlatSuite, sculk_warning_integration_test.go) since it needs a different
// server-launch JVM flag (dev commands enabled) that the other three gaps don't - keeping that
// flag scoped to only the suite that needs it.
type AncientCityPrimitivesFlatSuite struct {
	VersionWorldSuite
}

func TestAncientCityPrimitivesFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: "1.21.11", MCVersion: "1.21.11"}}, func() suite.TestingSuite {
		s := &AncientCityPrimitivesFlatSuite{}
		s.WorldGen = WorldGenFlat
		s.Difficulty = DifficultyEasy
		return s
	})
}

// TestWoolMufflingObservationIsLiveCorrect is gap 2's live confirmation: avoidMuffledNow reads
// isWoolBlockName(agent.BlockNameAt(int(x), int(y), int(z))) where x, y, z are the bot's own raw
// GetPosition() - rlenv/environment.go's clearArea doc comment notes a resting bot's floored
// feet-Y converges to groundY+1 (the air cell above the floor it stands on), not the floor block
// itself, so which exact cell avoidMuffledNow reads isn't something to assume from source
// inspection alone. This test sidesteps that ambiguity instead of guessing at it: it reads the
// bot's own GetPosition() right after Reset (the literal float values Step/Reset will floor and
// use), then places wool at that exact floored cell - guaranteed to match whatever
// avoidMuffledNow actually reads, whichever of the two interpretations above turns out to be
// true.
func (s *AncientCityPrimitivesFlatSuite) TestWoolMufflingObservationIsLiveCorrect() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("WoolMuffleBot", "wool_muffle")
	require.NoError(t, err, "spawn bot")

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:     [3]float64{3, 0, 0},
		ArrivalThreshold: 1.5,
		StepTimeout:      15 * time.Second,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")
	require.Equal(t, float32(0), obs.Values[125], "avoidMuffled should be 0 before any wool is placed")

	pos, _, _, posOK := liveAgent.GetPosition()
	require.True(t, posOK, "GetPosition should resolve after a successful Reset")
	fx, fy, fz := int(pos.X), int(pos.Y), int(pos.Z)
	t.Logf("bot's own GetPosition() floors to (%d, %d, %d) - placing wool there", fx, fy, fz)

	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("setblock %d %d %d minecraft:white_wool", fx, fy, fz))
	require.NoError(t, err, "setblock wool at the bot's own floored position")
	time.Sleep(500 * time.Millisecond)

	result, err := rlEnv.Step(s.Ctx, rlenv.ActionWait)
	require.NoError(t, err, "Step after placing wool")
	require.Equal(t, float32(1), result.Observation.Values[125],
		"avoidMuffled should be 1 once wool occupies the bot's own floored GetPosition() cell")

	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("setblock %d %d %d minecraft:stone", fx, fy, fz))
	require.NoError(t, err, "revert to stone")
	time.Sleep(500 * time.Millisecond)

	result2, err := rlEnv.Step(s.Ctx, rlenv.ActionWait)
	require.NoError(t, err, "Step after reverting to stone")
	require.Equal(t, float32(0), result2.Observation.Values[125],
		"avoidMuffled should drop back to 0 once the wool is replaced with stone")
}

// TestThrowSnowballAtRealVisibleTargetIsLiveCorrect is gap 4's live confirmation:
// ActionThrowSnowball dispatches through avoidThrowTarget's real-position branch (e.avoidVisible)
// to agent.ThrowProjectileAt, and a real snowball entity actually appears in flight toward the
// real summoned mob - not just that the dispatch call was made with the right arguments (all
// rlenv/environment_test.go's existing fake-agent coverage can prove).
func (s *AncientCityPrimitivesFlatSuite) TestThrowSnowballAtRealVisibleTargetIsLiveCorrect() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("SnowballBot", "throw_snowball")
	require.NoError(t, err, "spawn bot")

	const mobType = "minecraft:vindicator"
	nearX, nearY, nearZ := bot.Origin.X+5, bot.Origin.Y, bot.Origin.Z
	// NoAI, same deliberate stability choice AvoidFlatSuite's own test makes - this test is about
	// ActionThrowSnowball's targeting/dispatch, not about the target mob's own behavior.
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("summon %s %.1f %.1f %.1f {NoAI:1b}", mobType, nearX, nearY, nearZ))
	require.NoError(t, err, "summon throw target")
	time.Sleep(1 * time.Second)

	// ThrowProjectileAt (agent/actions_projectile.go) equips a real snowball from inventory
	// before throwing - it is not a packet-only/virtual throw.
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("give %s minecraft:snowball 16", bot.Name))
	require.NoError(t, err, "give snowballs")
	time.Sleep(200 * time.Millisecond)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:       [3]float64{0, 0, 0},
		ArrivalThreshold:   0.5,
		StepTimeout:        6 * time.Second,
		GoToTargetDisabled: true,
		AvoidTargetMobType: mobType,
		AvoidRadius:        20,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")
	require.Equal(t, float32(1), obs.Values[100], "avoidVisible should resolve the live summoned mob")

	result, err := rlEnv.Step(s.Ctx, rlenv.ActionThrowSnowball)
	require.NoError(t, err, "Step ActionThrowSnowball")
	_ = result

	// Poll RCON for a real in-flight snowball entity - ThrowProjectileAt's ballistic sim takes a
	// moment to actually spawn/move the projectile server-side.
	deadline := time.Now().Add(5 * time.Second)
	var sawSnowball bool
	// "say" gives no useful RCON response here (the chat broadcast it produces isn't command
	// feedback - confirmed live: the bot's own chat-packet handler logged the broadcast as
	// received, but RCON's own Exec return value was consistently empty). "data get entity"
	// returns the real entity's NBT compound on a match, or an explicit "No entity was found"
	// message otherwise - a text response actually worth checking.
	for time.Now().Before(deadline) {
		resp, err := s.Inst.RCON.Exec(s.Ctx, "data get entity @e[type=minecraft:snowball,limit=1]")
		require.NoError(t, err, "poll for snowball entity")
		if !strings.Contains(resp, "No entity was found") {
			sawSnowball = true
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	require.True(t, sawSnowball, "a real minecraft:snowball entity should appear after ActionThrowSnowball at a visible target")
}

// TestWardenAngerFailureOnThreatStateIsLiveCorrect is gap 3's live confirmation. Rather than
// guessing at how to provoke a live Warden's anger (which requires real, AI-enabled behavior -
// agent.GetWardenAnger reads the bot's own packet-synced entity metadata, not an RCON NBT value),
// this uses a source-confirmed shortcut: WardenEntity.damage() (decompiled
// net/minecraft/entity/mob/WardenEntity.java) unconditionally jumps anger at its attacker straight
// to Angriness.ANGRY.getThreshold()+20 the instant it takes any damage at all, regardless of
// amount - so a single real RCON /damage ... by <bot> command, routed through the real damage
// pipeline, is enough to deterministically cross AngrinessAngry without multi-tick provocation or
// any NBT-codec guesswork. Confirms Step actually ends the episode with DoneReason()=="avoid_failure"
// the moment the real anger value crosses the threshold - with zero damage taken BY the bot,
// the one behavior rlenv/environment_test.go's fake-agent test cannot touch (it synthesizes the
// anger value directly rather than deriving it from a real damage() call).
func (s *AncientCityPrimitivesFlatSuite) TestWardenAngerFailureOnThreatStateIsLiveCorrect() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("WardenAngerBot", "warden_anger")
	require.NoError(t, err, "spawn bot")

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")
	_, ok = bot.Agent.(rlenv.SeedAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.SeedAgent (RCON is already wired into every spawned agent's config)")

	const mobType = "minecraft:warden"
	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:       [3]float64{0, 0, 0},
		ArrivalThreshold:   0.5,
		StepTimeout:        10 * time.Second,
		GoToTargetDisabled: true,
		AvoidTargetMobType: mobType,
		AvoidRadius:        30,
		// SeedAvoidMob (agent/rl_seed.go) summons a real, AI-enabled Warden via RCON as part of
		// Reset - the exact same production code path a live avoid-kind training episode uses,
		// not a hand-rolled summon.
		Seeder: rlenv.DefaultEpisodeSeeder,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset (includes SeedAvoidMob's real RCON summon)")
	require.Equal(t, float32(1), obs.Values[100], "avoidVisible should resolve the SeedAvoidMob-summoned Warden")
	require.Equal(t, float32(0), obs.Values[102], "avoidWardenAngerNorm should start at 0 before any damage")

	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("damage @e[type=%s,limit=1,sort=nearest] 1 minecraft:mob_attack by %s", mobType, bot.Name))
	require.NoError(t, err, "damage the Warden, attributing the attack to the bot")

	// Step until the next tick's tracked-entity metadata update actually carries the real,
	// server-recomputed anger value through to the client - DoneReason() is read after the loop
	// exits via Done==true, not asserted on a specific attempt number.
	var result rl.StepResult
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		result, err = rlEnv.Step(s.Ctx, rlenv.ActionWait)
		require.NoError(t, err, "Step")
		if result.Done {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	require.True(t, result.Done, "episode should end once the Warden's real anger crosses AngrinessAngry")
	require.Equal(t, "avoid_failure", rlEnv.DoneReason(), "a single real damage() call should fail the episode via FailureOnThreatState, not an on-hit rule")
}
