package world

import (
	"bytes"
	"sync"
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadedAirPayload() []byte {
	return bytes.Repeat(buildSingleValueSection(0, 0), SECTION_COUNT)
}

func TestUnavailableBlockPayloadRemainsUnknown(t *testing.T) {
	for _, scenario := range []string{"absent", "light", "override", "empty", "malformed"} {
		t.Run(scenario, func(t *testing.T) {
			manager := NewManager(nil, EventsListener{}, nil)
			switch scenario {
			case "light":
				manager.HandleChunkLight(0, 0, models.ChunkLightData{})
			case "override":
				manager.HandleBlockUpdate(1, 64, 1, 42)
			case "empty":
				require.NoError(t, manager.HandleChunkLoad(0, 0, nil))
			case "malformed":
				require.NoError(t, manager.HandleChunkLoad(0, 0, []byte{0, 1, 255}))
			}
			_, loaded := manager.GetBlockAt(1, 64, 1)
			assert.False(t, loaded)
			_, loaded = manager.GetBlockStatus(1, 64, 1)
			assert.False(t, loaded)
		})
	}
}

func TestLoadedAirLifecycleAndNegativeFractions(t *testing.T) {
	manager := NewManager(nil, EventsListener{}, nil)
	require.NoError(t, manager.HandleChunkLoad(-1, -2, loadedAirPayload()))
	state, loaded := manager.GetBlockAt(-0.1, 64.9, -16.1)
	require.True(t, loaded)
	assert.Zero(t, state)
	manager.HandleBlockUpdate(-1, 64, -17, 42)
	state, loaded = manager.GetBlockAt(-0.1, 64.9, -16.1)
	require.True(t, loaded)
	assert.EqualValues(t, 42, state)
	manager.HandleChunkLight(-1, -2, models.ChunkLightData{})
	state, loaded = manager.GetBlockStatus(-1, 64, -17)
	require.True(t, loaded)
	assert.EqualValues(t, 42, state)
	require.NoError(t, manager.HandleChunkUnload(-1, -2))
	_, loaded = manager.GetBlockAt(-0.1, 64.9, -16.1)
	assert.False(t, loaded)
	require.NoError(t, manager.HandleChunkLoad(-1, -2, loadedAirPayload()))
	state, loaded = manager.GetBlockStatus(-1, 64, -17)
	require.True(t, loaded)
	assert.Zero(t, state, "reload clears overrides")
	manager.Reset()
	_, loaded = manager.GetBlockStatus(-1, 64, -17)
	assert.False(t, loaded)
}

func TestTruncatedLazySectionIsUnknown(t *testing.T) {
	manager := NewManager(nil, EventsListener{}, nil)
	require.NoError(t, manager.HandleChunkLoad(0, 0, buildSingleValueSection(0, 0)))
	state, loaded := manager.GetBlockStatus(0, -64, 0)
	require.True(t, loaded)
	assert.Zero(t, state, "valid decoded air stays loaded")
	manager.HandleBlockUpdate(0, -48, 0, 12)
	_, loaded = manager.GetBlockStatus(0, -48, 0)
	assert.False(t, loaded, "an override cannot replace missing section payload")
}

func TestConcurrentChunkAvailabilityQueries(t *testing.T) {
	manager := NewManager(nil, EventsListener{}, nil)
	payload := loadedAirPayload()
	var workers sync.WaitGroup
	for worker := range 4 {
		workers.Go(func() {
			for range 100 {
				if worker == 0 {
					require.NoError(t, manager.HandleChunkLoad(-1, -1, payload))
					manager.HandleBlockUpdate(-1, 64, -1, 4)
					require.NoError(t, manager.HandleChunkUnload(-1, -1))
					manager.Reset()
				} else {
					manager.GetBlockAt(-0.1, 64, -0.1)
					manager.HandleChunkLight(-1, -1, models.ChunkLightData{})
				}
			}
		})
	}
	workers.Wait()
}
