package testing

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// lodestoneTargetGetter exposes agent.GetHeldLodestoneTarget
// (agent/lodestone.go), docs/plans/27-stealth-avoidance-task-kind.md gap 4
// (local to mc-rsi-trainer and untracked) - mirrors the
// wardenAngerGetter/heardWardenSoundGetter narrow-interface style already
// used by warden_metadata_test.go for a test-only capability check against
// leader.Agent (a models.Agent, which doesn't carry this new method - it's
// deliberately not load-bearing for every agent consumer, only
// rlenv.LiveAgent).
type lodestoneTargetGetter interface {
	GetHeldLodestoneTarget() (dimension string, x, y, z int64, tracked, known bool)
}

// LodestoneSuite live-confirms agent.GetHeldLodestoneTarget against a real
// server: a real lodestone block, a real compass bound to it via RCON's
// `item replace ... with minecraft:compass[lodestone_tracker=...]` (1.21+
// component-data command syntax - the same mechanism CompassItem.useOnBlock
// itself produces server-side when a player right-clicks a lodestone with a
// compass, just injected directly rather than simulated via a real
// right-click interaction, which would add real-interaction flakiness -
// place/line-of-sight/reach timing - to what this test actually needs to
// confirm: that a real server-sent Slot component payload decodes
// correctly), then equipped and read back through the real
// Set-Container-Content/Set-Slot sync path this feature's own doc comment
// (agent/lodestone.go) describes as "already local, client-side state."
//
// Run against an early+late pair (1.21.1, 1.21.11), the same two points
// WardenMetadataSuite uses - this confirms one mechanism holds across the
// span mc-protocol-go's own generated SlotComponentDataLodestoneTracker
// shape was confirmed to vary over (the inner global-position container's
// field names differ between these two versions even though its order
// doesn't - see parseLodestoneTrackerData's own doc comment), not new
// per-version protocol-handling surface needing a fuller pass.
type LodestoneSuite struct {
	VersionWorldSuite
}

func TestLodestoneSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{
		{Name: "1.21.1", MCVersion: "1.21.1"},
		{Name: "1.21.11", MCVersion: "1.21.11"},
	}, func() suite.TestingSuite {
		s := &LodestoneSuite{}
		s.WorldGen = WorldGenFlat
		s.Difficulty = DifficultyEasy
		return s
	})
}

func (s *LodestoneSuite) TestGetHeldLodestoneTargetDecodesRealBoundCompass() {
	t := s.T()

	leader, err := s.SpawnWorkingAreaAgentNoCam("LodestoneBot", "lodestone")
	require.NoError(t, err, "spawn agent")

	getter, ok := leader.Agent.(lodestoneTargetGetter)
	require.True(t, ok, "agent should expose GetHeldLodestoneTarget")

	// Before anything is given/bound: no compass held at all must read
	// known=false, not a zero-value target misread as "bound to 0,0,0."
	_, _, _, _, _, knownBefore := getter.GetHeldLodestoneTarget()
	require.False(t, knownBefore, "GetHeldLodestoneTarget should report known=false before any compass is held")

	lodestoneX := int(math.Floor(leader.Origin.X)) + 3
	lodestoneY := int(math.Floor(leader.Origin.Y))
	lodestoneZ := int(math.Floor(leader.Origin.Z))
	lodestonePos := models.V3{X: float64(lodestoneX), Y: float64(lodestoneY), Z: float64(lodestoneZ)}
	_, err = PlaceBlockAndWait(s.Ctx, s.Inst.RCON, leader.ManagedAgent, lodestonePos, "minecraft:lodestone", "lodestone", 10*time.Second)
	require.NoError(t, err, "place lodestone block")

	_, dimensionName, dimensionKnown := leader.Agent.GetDimension()
	require.True(t, dimensionKnown, "bot's own dimension should be known once connected")

	giveCmd := fmt.Sprintf(
		`item replace entity %s hotbar.0 with minecraft:compass[lodestone_tracker={target:{dimension:"%s",pos:[I;%d,%d,%d]},tracked:true}] 1`,
		leader.Name, dimensionName, lodestoneX, lodestoneY, lodestoneZ,
	)
	giveResp, err := s.Inst.RCON.Exec(s.Ctx, giveCmd)
	require.NoError(t, err, "give bound compass via item replace")
	t.Logf("item replace response: %s", giveResp)

	_, err = leader.Agent.WaitForHotbarItem(s.Ctx, "minecraft:compass", 5000)
	require.NoError(t, err, "compass never appeared in hotbar")

	require.NoError(t, leader.EquipItemByName(s.Ctx, "minecraft:compass"), "equip compass")

	var dimension string
	var x, y, z int64
	var tracked, known bool
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		dimension, x, y, z, tracked, known = getter.GetHeldLodestoneTarget()
		if known {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.True(t, known, "GetHeldLodestoneTarget should report known=true once a bound compass is held")
	require.True(t, tracked, "a freshly bound compass's own tracked field should be true")
	require.Equal(t, dimensionName, dimension, "decoded dimension should match the bot's own current dimension")
	require.Equal(t, int64(lodestoneX), x)
	require.Equal(t, int64(lodestoneY), y)
	require.Equal(t, int64(lodestoneZ), z)
}
