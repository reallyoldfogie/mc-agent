package testing

import (
	"fmt"
	"math"
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// PillarUpFlatSuite is agent.PillarUp's first live verification -
// docs/plans/PILLAR_JUMP_PLAN.md's Option B, not yet tested against a
// real server before this (see agent/pillar.go's own doc comment).
type PillarUpFlatSuite struct {
	VersionWorldSuite
}

func TestPillarUpFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: rlTrainTestVersion, MCVersion: rlTrainTestVersion}}, func() suite.TestingSuite {
		s := &PillarUpFlatSuite{}
		s.WorldGen = WorldGenFlat
		return s
	})
}

// TestClimbsOneBlockAndFillsTheVacatedCell confirms the real technique
// end to end: mine the block directly overhead, jump, and place a held
// block into the cell just vacated before falling back into it - net +1
// Y with solid ground where there wasn't one, not just a lucky landing.
func (s *PillarUpFlatSuite) TestClimbsOneBlockAndFillsTheVacatedCell() {
	t := s.T()

	leader, err := s.SpawnWorkingAreaAgent("PillarBot", "pillar_up")
	require.NoError(t, err, "spawn agent")

	liveAgent, ok := leader.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	x := int(math.Floor(leader.Origin.X))
	y := int(math.Floor(leader.Origin.Y))
	z := int(math.Floor(leader.Origin.Z))

	// Block the overhead cell so PillarUp actually has something to
	// mine, not just an already-open jump an ordinary AscendJump would
	// already cover.
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("setblock %d %d %d minecraft:stone", x, y+2, z))
	require.NoError(t, err, "place overhead obstruction")

	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("give %s minecraft:dirt 4", leader.Name))
	require.NoError(t, err, "give dirt")
	_, waitErr := leader.Agent.WaitForHotbarItem(s.Ctx, "minecraft:dirt", 3000)
	require.NoError(t, waitErr, "dirt should appear in inventory before PillarUp is dispatched")

	startPos, _, _, ok := liveAgent.GetPosition()
	require.True(t, ok, "position should be initialized")

	err = liveAgent.PillarUp(s.Ctx, "minecraft:dirt")
	require.NoError(t, err, "PillarUp")

	endPos, _, _, ok := liveAgent.GetPosition()
	require.True(t, ok, "position should be initialized after PillarUp")
	require.InDelta(t, startPos.Y+1, endPos.Y, 0.1,
		"bot should have climbed exactly one block: started at (%.2f,%.2f,%.2f), ended at (%.2f,%.2f,%.2f)",
		startPos.X, startPos.Y, startPos.Z, endPos.X, endPos.Y, endPos.Z)

	// Confirm the vacated cell actually got filled, not just that the
	// bot ended up higher by some other coincidence. "data get block"
	// only works for block *entities* (chests, signs, ...) - a plain
	// block like dirt has none, so that RCON query fails with "not a
	// block entity" regardless of what's actually there (same issue
	// structure_loader_test.go already found and worked around).
	// BlockNameAt reads the agent's own tracked block-update state
	// instead, which has no such limitation.
	require.Equal(t, "minecraft:dirt", liveAgent.BlockNameAt(x, y, z),
		"the cell just vacated should now hold the placed block")

	t.Logf("✓ pillared up: (%.2f,%.2f,%.2f) -> (%.2f,%.2f,%.2f), cell (%d,%d,%d) now holds the placed block",
		startPos.X, startPos.Y, startPos.Z, endPos.X, endPos.Y, endPos.Z, x, y, z)
}

// TestFailsCleanlyWithoutAPlaceableItem confirms PillarUp declines before
// touching anything (no overhead mining, no jump) when the bot holds none
// of itemName - the same "fail before acting" contract PlaceBlockAt's own
// inventory check already gives callers.
func (s *PillarUpFlatSuite) TestFailsCleanlyWithoutAPlaceableItem() {
	t := s.T()

	leader, err := s.SpawnWorkingAreaAgent("PillarBotNoItem", "pillar_up_no_item")
	require.NoError(t, err, "spawn agent")

	liveAgent, ok := leader.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	startPos, _, _, ok := liveAgent.GetPosition()
	require.True(t, ok, "position should be initialized")

	err = liveAgent.PillarUp(s.Ctx, "minecraft:dirt")
	require.Error(t, err, "PillarUp should fail without minecraft:dirt in the inventory")
	require.Contains(t, err.Error(), "none in the inventory")

	endPos, _, _, ok := liveAgent.GetPosition()
	require.True(t, ok, "position should be initialized")
	require.InDelta(t, startPos.Y, endPos.Y, 0.1, "a failed PillarUp must not move the bot at all")
}
