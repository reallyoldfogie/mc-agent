package testing

import (
	"context"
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

// VaultFlatSuite is a single-version smoke-test suite for
// ActionUseVault/UnlockVaultAt (docs/plans/28-trial-chamber-readiness.md,
// local to mc-rsi-trainer and untracked, gap 3) - docs/plans/
// 30-trial-chamber-live-integration-tests.md Part 1. Every existing test
// for this primitive (rlenv/vault_test.go) only ever proves
// UnlockVaultAt was *called* against a fake agent, never that a real
// server actually transitions a real vault's vault_state blockstate.
// Same single-version, no-Cam, flat-world shape as AvoidFlatSuite
// (avoid_integration_test.go) - nothing under test is version-specific,
// and a vault block doesn't need to be embedded in a real jigsaw-
// generated Trial Chamber (confirmed by code audit: UnlockVaultAt/
// VaultStateAt only need *a* vault block somewhere reachable), so a
// single RCON setblock in a flat test world is enough per this plan's
// own "Key design decision."
type VaultFlatSuite struct {
	VersionWorldSuite
}

func TestVaultFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: "1.21.11", MCVersion: "1.21.11"}}, func() suite.TestingSuite {
		s := &VaultFlatSuite{}
		s.WorldGen = WorldGenFlat
		return s
	})
}

// vaultIntegrationTestNBT mirrors mc-rsi-trainer's own
// resetRealTrialChamberVault's known-good setblock string
// (cmd/rsi-train/trial_chamber_real.go) - the static default key_item/
// loot_table every real Trial Chamber vault this repo already resets to
// between episodes, reused here rather than invented fresh.
const vaultIntegrationTestNBT = `{id:"minecraft:vault",config:{key_item:{id:"minecraft:trial_key",count:1},loot_table:"minecraft:chests/trial_chambers/reward"}}`

// placeVaultIntegrationTestBlock places a single, freestanding
// minecraft:vault block at (x,y,z) via RCON setblock, in the same
// blockstate+NBT shape resetRealTrialChamberVault already uses on a real
// generated vault - facing is arbitrary here (nothing under test reads
// it), "north" chosen as a fixed, known-good value rather than guessed.
//
// The trailing sleep mirrors avoid_integration_test.go's own identical
// comment/delay after its RCON summon - live-found here too: without it,
// TestUseVaultWithoutKeyHeldIsIllegalLive's immediately-following Reset
// (nothing else between the setblock and Reset to absorb the client-sync
// delay, unlike TestUnlockVaultEndToEndTransitionsRealVaultState's own
// intervening SeedVaultKey round trip) raced the block-update packet and
// got vaultVisible=0 - FindVisibleBlock reads this bot's own local world
// cache, not a fresh server query, so it can only resolve the block once
// the client has actually received it.
func placeVaultIntegrationTestBlock(s *VaultFlatSuite, x, y, z int) {
	t := s.T()
	cmd := fmt.Sprintf("setblock %d %d %d minecraft:vault[facing=north,ominous=false,vault_state=inactive]%s replace",
		x, y, z, vaultIntegrationTestNBT)
	_, err := s.Inst.RCON.Exec(s.Ctx, cmd)
	require.NoError(t, err, "place vault block")
	time.Sleep(1 * time.Second)
}

// vaultIntegrationTestConfig is the minimal rlenv.Config every test
// method here needs: goto-base reward disabled (this suite never drives
// the bot anywhere via ActionGoToTarget, only ActionUseVault, whose own
// UnlockVaultAt does its own ApproachBlock internally), a StepTimeout
// generous enough to cover that approach plus UnlockVaultAt's own
// internal vaultUnlockWaitTimeout (5s, agent/vault.go) within one Step
// call.
func vaultIntegrationTestConfig(searchRadius int) rlenv.Config {
	return rlenv.Config{
		TargetOffset:            [3]float64{0, 0, 0},
		ArrivalThreshold:        0.5,
		StepTimeout:             20 * time.Second,
		GoToTargetDisabled:      true,
		UnlockVaultSearchRadius: searchRadius,
	}
}

// TestUnlockVaultEndToEndTransitionsRealVaultState confirms, against a
// real server, that ActionUseVault's whole dispatch chain
// (UnlockVaultAt's ApproachBlock + UseItemOnBlock, then its own poll of
// the real vault_state blockstate) actually unlocks a real vault - the
// one thing rlenv/vault_test.go's fake-agent harness cannot touch (its
// agent.unlockVaultAtCalls only proves the call was made, never that a
// real vault answered).
func (s *VaultFlatSuite) TestUnlockVaultEndToEndTransitionsRealVaultState() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("VaultSmokeBot", "vault_smoke")
	require.NoError(t, err, "spawn bot")

	vx, vy, vz := int(bot.Origin.X)+5, int(bot.Origin.Y), int(bot.Origin.Z)
	placeVaultIntegrationTestBlock(s, vx, vy, vz)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	// Calling SeedVaultKey directly (an agent method, not RCON-only) per
	// this plan's own Part 1 note, rather than routing through
	// cfg.Seeder/DefaultEpisodeSeeder - this test is about ActionUseVault
	// and the real vault_state transition, not the seeder plumbing
	// (already covered live for the trial-omen case in
	// TestSeedTrialOmenSecondsLiveGrantsRealEffect below).
	keySeeder, ok := bot.Agent.(interface {
		SeedVaultKey(ctx context.Context) error
	})
	require.True(t, ok, "spawned test agent must satisfy SeedVaultKey")
	require.NoError(t, keySeeder.SeedVaultKey(s.Ctx), "seed+equip trial key")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), vaultIntegrationTestConfig(16))
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")
	require.Equal(t, float32(1), obs.Values[117], "vaultVisible should resolve the real placed vault")
	require.Equal(t, float32(1), obs.Values[118], "vaultKeyHeld should reflect the real equipped key")
	require.InDelta(t, 5.0, obs.Values[114], 1.5, "vaultDx should roughly match the 5-block placement offset")

	require.True(t, rlEnv.ActionMask()[rlenv.ActionUseVault], "ActionUseVault should be legal with a visible vault and a held key")

	// Poll the server's own authoritative state directly via RCON,
	// concurrently with Step, not through the bot's client-side cached
	// VaultStateAt and not after Step returns - live-found necessary on
	// both counts. First, the client-cached read (VaultStateAt, used by
	// both an earlier version of this test and by UnlockVaultAt's own
	// internal poll in agent/vault.go) never once observed "unlocking"/
	// "ejecting" here even while polling every 50ms for the whole dispatch,
	// despite Step returning success (which only happens if UnlockVaultAt's
	// *own* identical-looking read matched) - i.e. the two states can
	// genuinely diverge, most likely vanilla's own block-update-packet
	// batching only ever delivering the final settled state to a client
	// within a tick window, not every intermediate blockstate a block
	// entity passed through server-side. Querying the server directly
	// side-steps that entirely. Second, a real vault's "unlocking"/
	// "ejecting" states are themselves brief and revert to ordinary
	// "active" proximity-sensing once the one-time reward finishes
	// ejecting, and UnlockVaultAt's own internal poll (up to
	// vaultUnlockWaitTimeout=5s) can consume most of that window before
	// Step even returns - so a check only starting afterward can find it
	// already reverted. This is the plan's own named alternative ("a
	// second RCON data get block-based property read") for exactly this
	// reason.
	pollCtx, cancelPoll := context.WithCancel(s.Ctx)
	defer cancelPoll()
	sawTransition := make(chan string, 1)
	go func() {
		for {
			select {
			case <-pollCtx.Done():
				return
			default:
			}
			for _, candidate := range []string{"unlocking", "ejecting"} {
				resp, err := s.Inst.RCON.Exec(pollCtx, fmt.Sprintf(
					"execute if block %d %d %d minecraft:vault[vault_state=%s] run data get block %d %d %d",
					vx, vy, vz, candidate, vx, vy, vz))
				if err == nil && strings.Contains(resp, "block data") {
					select {
					case sawTransition <- candidate:
					default:
					}
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	_, err = rlEnv.Step(s.Ctx, rlenv.ActionUseVault)
	require.NoError(t, err, "Step ActionUseVault")

	select {
	case state := <-sawTransition:
		t.Logf("RCON observed the real vault_state=%s during ActionUseVault's dispatch", state)
	case <-time.After(2 * time.Second):
		t.Fatalf("the real vault's own vault_state was never observed transitioning to unlocking/ejecting during ActionUseVault's dispatch, not just inferred from Step returning without error")
	}
}

// TestUseVaultWithoutKeyHeldIsIllegalLive confirms ActionUseVault's
// legality gate reads the bot's *real* inventory (LiveAgent.IsEquipped
// against a live server), not a fake one - rlenv/vault_test.go already
// covers this exact no-op shape against the fake agent
// (TestStepUseVaultWithoutKeyHeldDoesNotDispatch); this is the one live
// confirmation the plan's Part 1 asks for on top of that.
func (s *VaultFlatSuite) TestUseVaultWithoutKeyHeldIsIllegalLive() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("VaultNoKeyBot", "vault_no_key")
	require.NoError(t, err, "spawn bot")

	vx, vy, vz := int(bot.Origin.X)+5, int(bot.Origin.Y), int(bot.Origin.Z)
	placeVaultIntegrationTestBlock(s, vx, vy, vz)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), vaultIntegrationTestConfig(16))
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")
	require.Equal(t, float32(1), obs.Values[117], "vaultVisible should resolve the real placed vault even without a key")
	require.Equal(t, float32(0), obs.Values[118], "vaultKeyHeld should be 0 - no key was ever given")

	require.False(t, rlEnv.ActionMask()[rlenv.ActionUseVault],
		"ActionUseVault should be illegal without a held trial key, checked against the bot's real inventory")
}

// TestGoToTargetBlindSearchWalksToARealVaultOutOfInitialLOSLive confirms,
// against a real server, that ActionGoToTarget's generalized blind-search
// dispatch (docs/plans/32-cross-task-exploration-and-search.md, mc-rsi-
// trainer, local/untracked) actually walks an unlock_vault bot to a real
// vault block it couldn't see yet at Reset - not just that the fake-agent
// unit tests in rlenv/blind_search_test.go compile against a scripted
// position. Mirrors testing/mine_buried_unknown_direction_test.go's own
// "drive purely off the environment's own signal" shape, but dispatches
// ActionGoToTarget directly rather than hand-rolling a MoveTo off
// unknownDx/Dy/Dz - that hand-off into ActionGoToTarget itself is this
// generalization's whole point.
func (s *VaultFlatSuite) TestGoToTargetBlindSearchWalksToARealVaultOutOfInitialLOSLive() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("VaultBlindSearchBot", "vault_blind_search")
	require.NoError(t, err, "spawn bot")

	// Placed 20 blocks due -Z of spawn, on the X axis itself (dx=0) -
	// found live: FindVisibleBlock (agent/actions.go) scans a Chebyshev-
	// distance cube (max(|dx|,|dy|,|dz|) <= maxDistance via shellOffsets),
	// not a Euclidean sphere, so an earlier diagonal placement at
	// Euclidean distance ~20 (14 blocks out on both axes) was still only
	// Chebyshev-distance 14 from spawn - inside the 16-block
	// UnlockVaultSearchRadius below, and so visible immediately, the
	// opposite of what this test needs. A single-axis offset of 20 is
	// unambiguously Chebyshev-distance 20 (>16, so NOT visible at Reset).
	// quadrantDirection(0) - rlenv/environment.go, the (-1,-1) quadrant
	// observationUnknownDirection's own nearest-quadrant tie-break picks
	// first when all 4 quadrants are exactly equidistant, as they are
	// right at Reset - has a -Z component, so this placement still sits
	// within that quadrant's own corner (8 blocks out each axis - half of
	// 16): Chebyshev-distance max(8, 12) = 12 from (-8,-8), comfortably
	// back inside the radius once the bot has walked there.
	vx, vy, vz := int(bot.Origin.X), int(bot.Origin.Y), int(bot.Origin.Z)-20
	placeVaultIntegrationTestBlock(s, vx, vy, vz)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), vaultIntegrationTestConfig(16))
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")
	require.Equal(t, float32(0), obs.Values[117], "vaultVisible should be 0 right after Reset - the vault was placed outside the search radius")
	require.Equal(t, float32(1), obs.Values[24], "unknownValid should be 1 right after Reset - nothing explored yet, vault unseen")
	require.True(t, rlEnv.ActionMask()[rlenv.ActionGoToTarget], "ActionGoToTarget should be legal for a blind-searching unlock_vault episode, even with GoToTargetDisabled set")

	const maxDispatches = 15
	found := false
	for i := 0; i < maxDispatches && !found; i++ {
		result, stepErr := rlEnv.Step(s.Ctx, rlenv.ActionGoToTarget)
		require.NoError(t, stepErr, "Step ActionGoToTarget")
		obs = result.Observation
		require.False(t, result.Done, "arriving at a blind-search exploration point should never end an unlock_vault episode on its own")
		t.Logf("dispatch %d: vaultVisible=%v unknownValid=%v", i, obs.Values[117], obs.Values[24])
		found = obs.Values[117] == 1
	}

	require.True(t, found, "ActionGoToTarget's generalized blind-search dispatch should have walked the bot close enough to resolve the real vault within %d dispatches", maxDispatches)
	t.Log("✓ ActionGoToTarget alone, with no other knowledge of the vault's location, led the bot to a real vault out of initial LOS")
}
