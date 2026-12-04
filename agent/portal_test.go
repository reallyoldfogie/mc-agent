package agent

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	protocol_models "github.com/reallyoldfogie/mc-protocol-go/models"
	"github.com/stretchr/testify/require"
)

// loadPortalTestChunks supplies actual 1.21.5 single-value air sections.
// Isolated block updates are not a replacement for a received chunk payload.
func loadPortalTestChunks(t *testing.T, bot *agent, minX, minZ, maxX, maxZ int) {
	t.Helper()
	payload := bytes.Repeat([]byte{0, 0, 0, 0, 0, 0}, 24)
	for chunkX := int32(minX) >> 4; chunkX <= int32(maxX)>>4; chunkX++ {
		for chunkZ := int32(minZ) >> 4; chunkZ <= int32(maxZ)>>4; chunkZ++ {
			require.NoError(t, bot.mcAgentWorld.HandleChunkLoad(chunkX, chunkZ, payload))
		}
	}
}

// findStateIDByName brute-force scans block IDs for a block whose name
// matches, returning a representative (minimum) state ID for it. There's
// no direct name->state-ID lookup on protocol_versions.BlockMgr - only the
// reverse (BlockIDByStateID + GetByID) - so this mirrors what a human
// reading the registry data by hand would do.
func findStateIDByName(t *testing.T, a *agent, name string) uint32 {
	t.Helper()
	for id := protocol_models.BlockID(0); id < 2048; id++ {
		block, ok := a.blockMgr.GetByID(id)
		if !ok {
			continue
		}
		if block.Name == name {
			return uint32(block.MinStateID)
		}
	}
	t.Fatalf("block %q not found in registry", name)
	return 0
}

// TestUsePortal_NoPortalFound confirms UsePortal fails closed (a clear
// error, not a hang or panic) when no portal block exists anywhere within
// range - the common case for a freshly-initialized agent with no chunks
// loaded.
func TestUsePortal_NoPortalFound(t *testing.T) {
	agentInt, err := New(models.AgentConfig{Version: "1.21.5", Address: "127.0.0.1:25565"})
	require.NoError(t, err)
	a := agentInt.(*agent)
	require.NoError(t, a.Init(context.Background()))

	a.UpdatePosition(models.V3{}, 0, 0)

	err = a.UsePortal(context.Background(), 5)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no portal block found")
}

// TestUsePortal_WalksInThenTimesOutWaitingForDimensionChange exercises the
// real FindNearestPortal -> MoveTo -> wait-for-dimension-change
// sequence end to end, with the agent starting exactly at the portal
// block's coordinates (so MoveTo's "already at target" shortcut applies
// and no real pathfinder run is needed) and nothing ever triggering a
// dimension change — confirming UsePortal correctly reports a timeout
// instead of hanging or silently returning success.
func TestUsePortal_WalksInThenTimesOutWaitingForDimensionChange(t *testing.T) {
	agentInt, err := New(models.AgentConfig{Version: "1.21.5", Address: "127.0.0.1:25565"})
	require.NoError(t, err)
	a := agentInt.(*agent)
	require.NoError(t, a.Init(context.Background()))

	portalStateID := findStateIDByName(t, a, "minecraft:nether_portal")
	require.NotNil(t, a.mcAgentWorld)
	loadPortalTestChunks(t, a, 5, 5, 15, 15)
	a.mcAgentWorld.HandleBlockUpdate(10, 64, 10, int32(portalStateID))

	a.UpdatePosition(models.V3{X: 10, Y: 64, Z: 10}, 0, 0)

	original := usePortalDimensionChangeTimeout
	usePortalDimensionChangeTimeout = 300 * time.Millisecond
	defer func() { usePortalDimensionChangeTimeout = original }()

	err = a.UsePortal(context.Background(), 5)
	require.Error(t, err)
	require.Contains(t, err.Error(), "timed out waiting for dimension change")
}

// TestFindNearestPortal_PicksNearestAcrossNames seeds an end_portal
// far away and a nether_portal close by, confirming the nearer one wins
// even though it isn't the first name searched (portalBlockNames searches
// nether_portal first) - a bug that only compared within one name at a
// time, or kept whichever matched last, wouldn't show up with only one
// portal type present.
func TestFindNearestPortal_PicksNearestAcrossNames(t *testing.T) {
	agentInt, err := New(models.AgentConfig{Version: "1.21.5", Address: "127.0.0.1:25565"})
	require.NoError(t, err)
	a := agentInt.(*agent)
	require.NoError(t, a.Init(context.Background()))

	netherStateID := findStateIDByName(t, a, "minecraft:nether_portal")
	endStateID := findStateIDByName(t, a, "minecraft:end_portal")

	a.UpdatePosition(models.V3{X: 0, Y: 64, Z: 0}, 0, 0)

	// The line-of-sight check needs real observed air along both rays.
	loadPortalTestChunks(t, a, -2, -2, 2, 22)
	a.mcAgentWorld.HandleBlockUpdate(0, 64, 20, int32(netherStateID)) // far
	a.mcAgentWorld.HandleBlockUpdate(0, 64, 3, int32(endStateID))     // near

	pos, found, err := a.FindNearestPortal(context.Background(), 30)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 0.0, pos.X)
	require.Equal(t, 64.0, pos.Y)
	require.Equal(t, 3.0, pos.Z)
}
