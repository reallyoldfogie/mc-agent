package testing

import (
	"fmt"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// AvoidFlatSuite is a single-version smoke-test suite for the avoid task
// kind (docs/plans/27-stealth-avoidance-task-kind.md, local to
// mc-rsi-trainer and untracked, Phase B). Unlike most suites here, this one
// deliberately runs against ONE MC version, not models.StandardVersionTests'
// full set - per the plan's own Verification section, this isn't new
// protocol-handling surface the way Phase A's sneak/ladder interaction was
// (FindNearestVisibleEntityOfType, the whole plumbing this relies on, is
// already exercised live by every other *SeedAgent-backed task's own
// suite); this just confirms the new wiring is live-correct, not
// unit-correct. Difficulty = DifficultyEasy so the summoned hostile mob
// isn't immediately despawned by Peaceful's hostile-mob cleanup.
type AvoidFlatSuite struct {
	VersionWorldSuite
}

func TestAvoidFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: "1.21.11", MCVersion: "1.21.11"}}, func() suite.TestingSuite {
		s := &AvoidFlatSuite{}
		s.WorldGen = WorldGenFlat
		s.Difficulty = DifficultyEasy
		return s
	})
}

// TestAvoidTargetObservationAndPhiShapingAreLiveCorrect confirms, against a
// real server, that: (1) refreshAvoidTarget resolves a live, RCON-summoned
// hostile mob into the observation vector's avoidDx/Dy/Dz/avoidVisible
// (indices 97-100), matching plan 27's own LOS-gated-observation rule; and
// (2) moving the mob farther from the bot (no other state changing between
// the two Steps - the bot itself never moves, ActionWait both times) raises
// reward via avoidPhi's shaping term, the same signal a real training run
// would use to learn to flee.
func (s *AvoidFlatSuite) TestAvoidTargetObservationAndPhiShapingAreLiveCorrect() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("AvoidSmokeBot", "avoid_smoke")
	require.NoError(t, err, "spawn bot")

	const mobType = "minecraft:vindicator"
	nearX, nearY, nearZ := bot.Origin.X+5, bot.Origin.Y, bot.Origin.Z
	// NoAI here is a test-only stability choice (so the mob doesn't wander
	// off or attack between the two Steps below, which would make the
	// "farther away" teleport's own distance non-deterministic) -
	// deliberately NOT what agent.SeedAvoidMob itself does (see its own
	// doc comment on why a real episode must stay AI-enabled); this test
	// doesn't exercise SeedAvoidMob at all, only the observation/reward
	// wiring downstream of it, per the plan's own "no need to exercise
	// the new SeedAvoidMob plumbing itself here" note.
	spawnCmd := fmt.Sprintf("summon %s %.1f %.1f %.1f {NoAI:1b}", mobType, nearX, nearY, nearZ)
	_, err = s.Inst.RCON.Exec(s.Ctx, spawnCmd)
	require.NoError(t, err, "summon avoid target")

	// Give the client a moment to receive the SpawnEntity packet before the
	// first Reset tries to resolve it - the same client-sync consideration
	// agent.SeedEntity's own doc comment describes for RCON-summoned entities.
	time.Sleep(1 * time.Second)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:       [3]float64{0, 0, 0},
		ArrivalThreshold:   0.5,
		StepTimeout:        4 * time.Second,
		GoToTargetDisabled: true,
		AvoidTargetMobType: mobType,
		AvoidRadius:        20,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")
	require.Equal(t, float32(1), obs.Values[100], "avoidVisible should resolve the live summoned mob")
	require.Equal(t, float32(1), obs.Values[101], "goalAvoidActive should be set whenever AvoidTargetMobType is configured")
	require.InDelta(t, 5.0, obs.Values[97], 1.5, "avoidDx should roughly match the ~5 block summon offset")

	result1, err := rlEnv.Step(s.Ctx, rlenv.ActionWait)
	require.NoError(t, err, "Step 1")

	// Move the mob itself (not the bot) farther away - isolates the avoid
	// task's own Φ-shaping term from the base goto-distance reward term,
	// the same reasoning rlenv/environment_test.go's own
	// TestStepAvoidPhiShapingRewardsIncreasingDistance uses with a fake
	// agent, here against a real server instead.
	farX, farY, farZ := bot.Origin.X+15, bot.Origin.Y, bot.Origin.Z
	tpCmd := fmt.Sprintf("tp @e[type=%s,limit=1,sort=nearest] %.1f %.1f %.1f", mobType, farX, farY, farZ)
	_, err = s.Inst.RCON.Exec(s.Ctx, tpCmd)
	require.NoError(t, err, "teleport avoid target farther away")
	time.Sleep(1 * time.Second)

	result2, err := rlEnv.Step(s.Ctx, rlenv.ActionWait)
	require.NoError(t, err, "Step 2")

	require.Greater(t, result2.Reward, result1.Reward,
		"reward should increase once the avoid target is farther away (avoidPhi shaping)")
	require.Greater(t, result2.Observation.Values[97], result1.Observation.Values[97],
		"avoidDx should grow once the mob is farther away")
}
