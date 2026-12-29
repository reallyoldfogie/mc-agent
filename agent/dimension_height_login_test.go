package agent

import (
	"context"
	"testing"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-bot-go/bot"
	cb "github.com/reallyoldfogie/mc-protocol-go/data/1.21.5/play/clientbound"
	protocol_models "github.com/reallyoldfogie/mc-protocol-go/models"
	"github.com/stretchr/testify/require"
)

// registryFakeClient is fakeClient plus a "minecraft:dimension_type"
// registry, as the server sends it during configuration.
type registryFakeClient struct {
	*fakeClient
	registries map[string]*bot.CustomRegistry
}

func (c *registryFakeClient) RegistryData() map[string]*bot.CustomRegistry { return c.registries }

// dimensionTypeRegistry builds a dimension_type registry whose entries are
// indexed in the order given, each with min_y/height NBT.
func dimensionTypeRegistry(entries ...struct {
	name         string
	minY, height int32
}) map[string]*bot.CustomRegistry {
	reg := &bot.CustomRegistry{ID: "minecraft:dimension_type", ByName: map[string]*bot.RegistryEntry{}}
	for i, e := range entries {
		entry := &bot.RegistryEntry{ID: int32(i), Name: e.name, NBT: dimensionTypeNBT(e.minY, e.height)}
		reg.Entries = append(reg.Entries, entry)
		reg.ByName[e.name] = entry
	}
	return map[string]*bot.CustomRegistry{"minecraft:dimension_type": reg}
}

type dimEntry = struct {
	name         string
	minY, height int32
}

// newRegistryAgent returns an initialised agent whose client reports the
// given registries.
func newRegistryAgent(t *testing.T, registries map[string]*bot.CustomRegistry) *agent {
	t.Helper()
	agentInt, err := New(models.AgentConfig{Version: "1.21.5", Address: "127.0.0.1:25565"})
	require.NoError(t, err)
	a := agentInt.(*agent)
	require.NoError(t, a.Init(context.Background()))
	a.client = &registryFakeClient{fakeClient: &fakeClient{}, registries: registries}
	return a
}

func buildLoginPacket(t *testing.T, dimensionTypeID int32, dimensionName string) pk.Packet {
	t.Helper()
	login := cb.NewLogin()
	worldNames := []pk.String{pk.String(dimensionName)}
	login.WorldNames.Ary = protocol_models.Ary[pk.VarInt]{Ary: &worldNames}
	login.WorldState.Dimension = pk.VarInt(dimensionTypeID)
	login.WorldState.Name = pk.String(dimensionName)
	login.WorldState.Gamemode.Value = "survival"
	return login.Marshal()
}

// A taller-than-vanilla Overworld type: the bounds must come from the
// server's registry, not the compiled-in -64..319.
var tallOverworld = dimEntry{"minecraft:overworld", -128, 512}

// TestOnLogin_AppliesServerHeightBounds: a fresh connection gets the
// server's bounds at Login, not only after its first Respawn.
func TestOnLogin_AppliesServerHeightBounds(t *testing.T) {
	a := newRegistryAgent(t, dimensionTypeRegistry(tallOverworld))

	require.NoError(t, a.onLogin(buildLoginPacket(t, 0, "minecraft:overworld")))

	minY, maxY := a.worldMgr.GetHeightBounds()
	require.Equal(t, int32(-128), minY)
	require.Equal(t, int32(383), maxY)
}

// TestOnRespawn_LooksUpHeightBoundsByTypeID: a world whose key isn't a
// dimension type name (a custom world using a vanilla type) still gets its
// bounds, via the type ID the packet carries.
func TestOnRespawn_LooksUpHeightBoundsByTypeID(t *testing.T) {
	a := newRegistryAgent(t, dimensionTypeRegistry(
		dimEntry{"minecraft:overworld", -64, 384},
		dimEntry{"minecraft:the_nether", 0, 256},
	))

	require.NoError(t, a.onRespawn(buildRespawnPacket(t, 1, "example:mining_world")))

	minY, maxY := a.worldMgr.GetHeightBounds()
	require.Equal(t, int32(0), minY)
	require.Equal(t, int32(255), maxY)
}

// TestGetDimensionHeightBounds_TypeIDWinsOverName: when the ID and the
// world name point at different types, the ID (what the server actually
// put the bot in) decides.
func TestGetDimensionHeightBounds_TypeIDWinsOverName(t *testing.T) {
	a := newRegistryAgent(t, dimensionTypeRegistry(
		dimEntry{"minecraft:overworld", -64, 384},
		dimEntry{"minecraft:the_nether", 0, 256},
	))

	minY, maxY, ok := a.getDimensionHeightBounds(1, "minecraft:overworld")
	require.True(t, ok)
	require.Equal(t, int32(0), minY)
	require.Equal(t, int32(255), maxY)
}

func TestGetDimensionHeightBounds_FallsBackToNameForAnUnknownID(t *testing.T) {
	a := newRegistryAgent(t, dimensionTypeRegistry(dimEntry{"minecraft:the_nether", 0, 256}))

	minY, maxY, ok := a.getDimensionHeightBounds(7, "minecraft:the_nether")
	require.True(t, ok)
	require.Equal(t, int32(0), minY)
	require.Equal(t, int32(255), maxY)
}

// TestOnLogin_DefaultsWithoutRegistryData: no registry, no crash, the
// Overworld's bounds.
func TestOnLogin_DefaultsWithoutRegistryData(t *testing.T) {
	a := newRegistryAgent(t, nil)
	a.worldMgr.SetHeightBounds(0, 255)

	require.NoError(t, a.onLogin(buildLoginPacket(t, 0, "minecraft:overworld")))

	minY, maxY := a.worldMgr.GetHeightBounds()
	require.Equal(t, int32(-64), minY)
	require.Equal(t, int32(319), maxY)
}
