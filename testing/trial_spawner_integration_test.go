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

// TrialSpawnerFlatSuite is a single-version smoke-test suite for trial
// spawner detection (docs/plans/28-trial-chamber-readiness.md, local to
// mc-rsi-trainer and untracked, gap 1) - docs/plans/
// 30-trial-chamber-live-integration-tests.md Part 2. Same shape as
// VaultFlatSuite: a bare minecraft:trial_spawner block placed via RCON
// setblock, not one embedded in a real generated Trial Chamber - trial
// spawner detection only needs *a* trial_spawner block (confirmed by
// code audit), and FindVisibleBlock works the same way regardless of how
// the block got there.
type TrialSpawnerFlatSuite struct {
	VersionWorldSuite
}

func TestTrialSpawnerFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: "1.21.11", MCVersion: "1.21.11"}}, func() suite.TestingSuite {
		s := &TrialSpawnerFlatSuite{}
		s.WorldGen = WorldGenFlat
		return s
	})
}

// TestTrialSpawnerDetectionResolvesRealBlockLive confirms, against a
// real server, that Config.TrialSpawnerSearchRadius > 0 makes Reset
// resolve trialSpawnerX/Y/Z/trialSpawnerVisible (observation indices
// 120-123) against a real FindVisibleBlock RCON+packet round trip -
// rlenv/trial_spawner_test.go's TestStepTrialSpawnerVisibleAndTracked
// already covers this exact logic against the fake agent's hardcoded
// coordinates; this is the live confirmation that the real lookup
// mechanism (not just the Environment-side wiring) actually works.
func (s *TrialSpawnerFlatSuite) TestTrialSpawnerDetectionResolvesRealBlockLive() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("TrialSpawnerSmokeBot", "trial_spawner_smoke")
	require.NoError(t, err, "spawn bot")

	sx, sy, sz := int(bot.Origin.X)+5, int(bot.Origin.Y), int(bot.Origin.Z)
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("setblock %d %d %d minecraft:trial_spawner replace", sx, sy, sz))
	require.NoError(t, err, "place trial_spawner block")
	// Give the client a moment to receive the block-update packet before
	// Reset's FindVisibleBlock tries to resolve it from its own local
	// world cache - live-found necessary for this exact shape in
	// vault_integration_test.go's placeVaultIntegrationTestBlock (see its
	// own doc comment); applied here too rather than relying on the probe
	// call below to incidentally provide enough delay.
	time.Sleep(1 * time.Second)

	// Per this plan's Part 2 own instruction: confirm the real default
	// blockstate via one live probe rather than assuming which of
	// "inactive"/"waiting_for_players" a freshly-placed trial_spawner
	// actually starts as.
	probeResp, err := s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("data get block %d %d %d", sx, sy, sz))
	require.NoError(t, err, "probe trial_spawner default blockstate")
	t.Logf("freshly-placed trial_spawner data get block -> %q", probeResp)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:             [3]float64{0, 0, 0},
		ArrivalThreshold:         0.5,
		StepTimeout:              10 * time.Second,
		GoToTargetDisabled:       true,
		TrialSpawnerSearchRadius: 16,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")
	require.Equal(t, float32(1), obs.Values[123], "trialSpawnerVisible should resolve the real placed block")
	require.Equal(t, float32(1), obs.Values[124], "goalTrialSpawnerActive should be set whenever TrialSpawnerSearchRadius is configured")
	require.InDelta(t, 5.0, obs.Values[120], 1.5, "trialSpawnerDx should roughly match the 5-block placement offset")

	result, err := rlEnv.Step(s.Ctx, rlenv.ActionWait)
	require.NoError(t, err, "Step")
	require.Equal(t, float32(1), result.Observation.Values[123], "trialSpawnerVisible should still resolve the real block on Step, not just Reset")
}
