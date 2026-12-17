package testing

import (
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// TrialOmenFlatSuite is a single-version smoke-test suite for
// Config.SeedTrialOmenSeconds (docs/plans/28-trial-chamber-readiness.md,
// local to mc-rsi-trainer and untracked, gap 5) - docs/plans/
// 30-trial-chamber-live-integration-tests.md Part 3.
// rlenv/trial_omen_test.go already proves a positive
// Config.SeedTrialOmenSeconds results in exactly one SeedStatusEffect
// call against the fake agent; that only shows the call was *made*,
// never that a real server actually granted and is still tracking the
// effect - this suite exercises the real agent.SeedStatusEffect/
// GetOwnActiveEffect round trip against a live connection instead.
type TrialOmenFlatSuite struct {
	VersionWorldSuite
}

func TestTrialOmenFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: "1.21.11", MCVersion: "1.21.11"}}, func() suite.TestingSuite {
		s := &TrialOmenFlatSuite{}
		s.WorldGen = WorldGenFlat
		return s
	})
}

// TestSeedTrialOmenSecondsLiveGrantsRealEffect confirms Config.Seeder =
// DefaultEpisodeSeeder's own SeedTrialOmenSeconds branch (rlenv/seed.go)
// actually results in the connected bot carrying a real,
// server-confirmed minecraft:trial_omen status effect, read back via
// agent.GetOwnActiveEffect - not just that the RCON "effect give" call
// didn't error. agent.SeedStatusEffect itself already polls until the
// effect syncs before returning (agent/rl_seed.go), so a single
// GetOwnActiveEffect check immediately after Reset returns is enough to
// prove the real grant, not a race against it.
func (s *TrialOmenFlatSuite) TestSeedTrialOmenSecondsLiveGrantsRealEffect() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("TrialOmenSmokeBot", "trial_omen_smoke")
	require.NoError(t, err, "spawn bot")

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:         [3]float64{0, 0, 0},
		ArrivalThreshold:     0.5,
		StepTimeout:          10 * time.Second,
		GoToTargetDisabled:   true,
		Seeder:               rlenv.DefaultEpisodeSeeder,
		SeedTrialOmenSeconds: 120,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	_, err = rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset (should seed minecraft:trial_omen via DefaultEpisodeSeeder)")

	effectReader, ok := bot.Agent.(interface {
		GetOwnActiveEffect(effectName string) (int32, bool)
	})
	require.True(t, ok, "spawned test agent must satisfy GetOwnActiveEffect")

	amplifier, found := effectReader.GetOwnActiveEffect("minecraft:trial_omen")
	require.True(t, found, "the real server should report minecraft:trial_omen as an active effect on this bot after Reset")
	require.Equal(t, int32(0), amplifier, "SeedTrialOmenSeconds always seeds amplifier 0 (rlenv/seed.go - the trial spawner's own omen check isn't amplifier-sensitive)")
}

// TestSeedTrialOmenSecondsZeroGrantsNothingLive confirms the <= 0
// default never seeds anything against a real server either - every
// existing non-omen episode must stay unaffected, the live counterpart
// to rlenv/trial_omen_test.go's TestSeedTrialOmenSecondsZeroSkipsSeeding.
func (s *TrialOmenFlatSuite) TestSeedTrialOmenSecondsZeroGrantsNothingLive() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("TrialOmenNoneBot", "trial_omen_none")
	require.NoError(t, err, "spawn bot")

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:       [3]float64{0, 0, 0},
		ArrivalThreshold:   0.5,
		StepTimeout:        10 * time.Second,
		GoToTargetDisabled: true,
		Seeder:             rlenv.DefaultEpisodeSeeder,
		// SeedTrialOmenSeconds deliberately left unset (0).
	})
	require.NoError(t, err, "construct rlenv.Environment")

	_, err = rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")

	effectReader, ok := bot.Agent.(interface {
		GetOwnActiveEffect(effectName string) (int32, bool)
	})
	require.True(t, ok, "spawned test agent must satisfy GetOwnActiveEffect")

	_, found := effectReader.GetOwnActiveEffect("minecraft:trial_omen")
	require.False(t, found, "SeedTrialOmenSeconds unset should never grant minecraft:trial_omen")
}
