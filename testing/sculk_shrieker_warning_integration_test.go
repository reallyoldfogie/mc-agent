package testing

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// SculkShriekerWarningFlatSuite is docs/plans/29-ancient-city-readiness.md's Part 8a (local to
// mc-rsi-trainer and untracked, appended 2026-12-15) - live-server coverage for gap 1's sculk
// shriek/warning-level primitives (ParseWorldEvent, agent/sculk.go, the sculkWarningLevelNorm
// observation field).
//
// Two decompiled-source-confirmed mechanics drive this suite's design, both verified directly
// against ../mc-data-gen/extractedSrc/1.21.11/ rather than assumed:
//
//  1. SculkShriekerBlock.onSteppedOn() (net/minecraft/block/SculkShriekerBlock.java) calls
//     blockEntity.shriek(world, player) the instant a player steps onto the block itself - a
//     separate, simpler path from the vibration-listener chain a standalone shrieker would
//     otherwise need a nearby sculk sensor to feed (shrieker_can_listen only contains
//     minecraft:sculk_sensor_tendrils_clicking, confirmed via mc-data-gen's own registry tag
//     data). So triggering a real shriek here needs nothing but the bot standing on the block.
//  2. /warden_spawn_tracker set <0-4> and /warden_spawn_tracker clear
//     (net/minecraft/server/command/WardenSpawnTrackerCommand.java) are real vanilla commands,
//     gated in CommandManager.java behind SharedConstants.DEV_COMMANDS || isDevelopment, which
//     requires both -DMC_DEBUG_ENABLED and -DMC_DEBUG_DEV_COMMANDS JVM system properties at
//     server launch (SharedConstants.java's debugProperty/DEBUG_ENABLED) - set here via ExtraEnv's
//     JVM_OPTS, the same mechanism testing/framework.go already documents for passing arbitrary
//     -D flags to the server JVM. The command hardcodes context.getSource().getPlayerOrThrow() (no
//     target-selector argument), so it must be run via RCON as "execute as <bot> run
//     warden_spawn_tracker set 3", never bare.
type SculkShriekerWarningFlatSuite struct {
	VersionWorldSuite
}

func TestSculkShriekerWarningFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: "1.21.11", MCVersion: "1.21.11"}}, func() suite.TestingSuite {
		return &SculkShriekerWarningFlatSuite{VersionWorldSuite: VersionWorldSuite{
			WorldGen:   WorldGenFlat,
			Difficulty: DifficultyEasy,
			ExtraEnv:   map[string]string{"JVM_OPTS": "-DMC_DEBUG_ENABLED=true -DMC_DEBUG_DEV_COMMANDS=true"},
		}}
	})
}

// TestSculkShriekObservationIsLiveCorrect confirms a real shriek (triggered by the bot stepping
// onto a live minecraft:sculk_shrieker) actually produces a real WorldEvents.SCULK_SHRIEKS packet
// that ParseWorldEvent decodes correctly - agent.GetLastSculkShriek() advancing and
// sculkWarningLevelNorm moving off 0 in the observation vector - against the real packet shape,
// not just world_test.go's hand-constructed ones.
func (s *SculkShriekerWarningFlatSuite) TestSculkShriekObservationIsLiveCorrect() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("ShriekBot", "sculk_shriek")
	require.NoError(t, err, "spawn bot")

	// Clear any stale warning level from a previous test run against the same player UUID/name -
	// this suite's own server is fresh per-suite, but clearing is cheap insurance.
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("execute as %s run warden_spawn_tracker clear", bot.Name))
	require.NoError(t, err, "clear warden_spawn_tracker (confirms the dev-command JVM flags actually took)")

	// The shrieker goes at the bot's own real floor level (feetY-1), not feetY itself - a
	// resting bot's own feet-Y already converges to groundY+1 (rlenv/environment.go's clearArea
	// doc comment), so feetY is the air cell the bot's body already occupies, not the floor
	// underneath it. Teleporting the bot's feet back to the same feetY, now directly above the
	// new shrieker, is what actually makes it "step on" the block.
	sx, feetY, sz := int(bot.Origin.X)+3, int(bot.Origin.Y), int(bot.Origin.Z)
	groundY := feetY - 1
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("setblock %d %d %d minecraft:sculk_shrieker[can_summon=false]", sx, groundY, sz))
	require.NoError(t, err, "place shrieker")
	time.Sleep(300 * time.Millisecond)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:     [3]float64{0, 0, 0},
		ArrivalThreshold: 0.5,
		StepTimeout:      6 * time.Second,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")
	require.Equal(t, float32(0), obs.Values[126], "sculkWarningLevelNorm should start at 0 before any shriek")

	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("tp %s %d %d %d", bot.Name, sx, feetY, sz))
	require.NoError(t, err, "teleport the bot onto the shrieker - triggers onSteppedOn -> a real shriek")
	time.Sleep(1 * time.Second)

	result, err := rlEnv.Step(s.Ctx, rlenv.ActionWait)
	require.NoError(t, err, "Step after the real shriek")
	require.Greater(t, result.Observation.Values[126], float32(0),
		"sculkWarningLevelNorm should move off 0 once a real shriek has been observed")
}

// TestSculkShriekerWardenSummonChainIsLiveCorrect is the deterministic Warden-summon case:
// /warden_spawn_tracker set 3 puts the bot one real shriek away from warningLevel 4, then one
// onSteppedOn-triggered shriek bumps it there - at which point vanilla's own
// SculkShriekerBlockEntity.warn()/trySpawnWarden (scheduled ~4.5s later, SHRIEK_DELAY=90 ticks)
// attempts a real Warden spawn. This is the first live proof in this codebase that a Warden can
// be summoned the way a real player actually triggers one, not just via SeedAvoidMob's own
// direct-RCON-summon shortcut.
func (s *SculkShriekerWarningFlatSuite) TestSculkShriekerWardenSummonChainIsLiveCorrect() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("SummonChainBot", "sculk_summon_chain")
	require.NoError(t, err, "spawn bot")

	resp, err := s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("execute as %s run warden_spawn_tracker set 3", bot.Name))
	require.NoError(t, err, "set warden_spawn_tracker to 3 (requires the suite's dev-command JVM flags)")
	require.NotContains(t, resp, "Unknown or incomplete command",
		"warden_spawn_tracker must be registered - confirms -DMC_DEBUG_ENABLED/-DMC_DEBUG_DEV_COMMANDS actually took")

	sx, feetY, sz := int(bot.Origin.X)+3, int(bot.Origin.Y), int(bot.Origin.Z)
	groundY := feetY - 1
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("setblock %d %d %d minecraft:sculk_shrieker[can_summon=true]", sx, groundY, sz))
	require.NoError(t, err, "place a summon-capable shrieker")
	time.Sleep(300 * time.Millisecond)

	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("tp %s %d %d %d", bot.Name, sx, feetY, sz))
	require.NoError(t, err, "teleport the bot onto the shrieker - one real shriek, warningLevel 3->4")

	// warn()/trySpawnWarden fires ~4.5s after the shriek (SHRIEK_DELAY=90 ticks); poll a bit past
	// that for a real minecraft:warden to appear within the structure-scale 24-block radius
	// LargeEntitySpawnHelper searches. "data get entity" (not "say") gives a real RCON response
	// to check - see TestThrowSnowballAtRealVisibleTargetIsLiveCorrect's own doc comment on why
	// "say"'s RCON response is unusable as a condition signal here.
	deadline := time.Now().Add(15 * time.Second)
	var sawWarden bool
	for time.Now().Before(deadline) {
		resp, err := s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf(
			"data get entity @e[type=minecraft:warden,x=%d,y=%d,z=%d,distance=..24,limit=1]", sx, groundY, sz))
		require.NoError(t, err, "poll for a summoned Warden")
		if !strings.Contains(resp, "No entity was found") {
			sawWarden = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	require.True(t, sawWarden, "a real minecraft:warden should be summoned once the bot's warning level reaches 4 via a real shriek")
}
