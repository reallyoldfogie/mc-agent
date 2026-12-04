// Package world provides world state management for the Minecraft agent.
// It handles chunk loading/unloading, block state lookups, and block overrides.
package world

import (
	"log/slog"
	"math"
	"sync"

	semver "github.com/aquasecurity/go-version/pkg/version"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/utils"
)

// var _ models.World = (*Manager)(nil) confirms Manager satisfies the full
// merged World interface — see docs/plans/WORLD_STRUCT_CONSOLIDATION.md.
var _ models.World = (*Manager)(nil)

// ChunkPos represents a chunk position in the world.
type ChunkPos struct {
	X, Z int32
}

// localBlockPos is a block's position relative to its own chunk column -
// the inner key of Manager.blockOverrides' two-level map (see that
// field's own doc comment). X/Z are the block's offset within the
// column's 16x16 footprint (0-15, so int8 is already more than enough);
// Y is the raw world height as int16, comfortably covering every build
// height range Minecraft has ever shipped (current versions: -64..320).
// Packs to 4 bytes with no wasted padding (1+1+2, Y's own 2-byte
// alignment pulling it to offset 2) - a quarter the size of the flat,
// whole-world blockPos{X,Y,Z int64} (24 bytes) this replaced.
type localBlockPos struct {
	X, Z int8
	Y    int16
}

// chunkAndLocalPos splits a world block position into the ChunkPos it
// belongs to and its localBlockPos within that chunk - see
// Manager.blockOverrides' own doc comment for why overrides are keyed
// this way. >>4/&15 is the same chunk-local split GetBlockAt/GetBiomeAt
// already use elsewhere in this file; arithmetic right shift and
// bitwise AND both behave correctly on a negative x/z in Go's two's
// complement representation (e.g. -1 lands in chunk -1 at local offset
// 15, not chunk 0), so this needs no separate floor-division handling.
func chunkAndLocalPos(x, y, z int64) (ChunkPos, localBlockPos) {
	chunkPos := ChunkPos{X: int32(x) >> 4, Z: int32(z) >> 4}
	local := localBlockPos{X: int8(x & 15), Z: int8(z & 15), Y: int16(y)}
	return chunkPos, local
}

// EventsListener contains callbacks for world events.
type EventsListener struct {
	// LoadChunk is called when a new chunk is loaded
	LoadChunk func(pos ChunkPos) error
	// UnloadChunk is called when a chunk is unloaded
	UnloadChunk func(pos ChunkPos) error
}

// Manager implements the world state manager.
// It stores loaded chunks and provides block state lookups.
type Manager struct {
	versionHandler models.VersionHandler
	events         EventsListener

	// useCalculatedDataLen is true for 1.21.5+ where data array length
	// is calculated, not sent as VarInt
	useCalculatedDataLen bool

	// hasFluidCount is true for 26.1+, where LevelChunkSection.write() gained
	// a second short (fluidCount) after nonEmptyBlockCount, before the block
	// states container. See versionHasFluidCount.
	hasFluidCount bool

	logger *slog.Logger

	mu      sync.RWMutex
	Columns map[ChunkPos]*ChunkData

	// overridesMu protects blockOverrides, a two-level map
	// (chunk -> block-within-chunk -> state ID) of single-block changes
	// seen via HandleBlockUpdate/HandleSectionBlocksUpdate since that
	// chunk was last (re)loaded - checked first by GetBlockAt, ahead of
	// the chunk's own bulk-loaded data, since a block update packet is
	// always more current than whatever the chunk snapshot said.
	//
	// Keyed by chunk rather than a single flat map (ChunkPos ->
	// localBlockPos -> uint32, not blockPos{X,Y,Z int64} -> uint32)
	// for two reasons found live, 2026-11-23 (mc-rsi-trainer): first,
	// clearOverridesForChunk - called on every chunk load and unload -
	// used to be an O(n) scan of every override this Manager had ever
	// recorded, for every single call; grown past 9 million entries
	// (344MB) on a long-lived connection repeatedly digging the same
	// work area, that scan became a real, scaling CPU cost on every
	// chunk boundary crossing. Keyed by chunk, clearing one is a single
	// O(1) map delete. Second, localBlockPos packs a chunk-relative
	// position into 4 bytes (int8 X/Z, 0-15 within the chunk; int16 Y)
	// versus blockPos's 24 bytes (whole-world X/Y/Z as int64 each) -
	// roughly a 3x smaller key, since nothing here ever needed
	// world-scale range on the per-entry key once it's already bucketed
	// by chunk.
	overridesMu    sync.RWMutex
	blockOverrides map[ChunkPos]map[localBlockPos]uint32

	// worldTimeMu protects worldAge and timeOfDay
	worldTimeMu sync.RWMutex
	// worldAge is the current server world age in ticks.
	// Updated from ClientboundUpdateTime packets.
	// -1 indicates not yet initialized (no Update Time packet received).
	worldAge int64
	// timeOfDay is the current time of day in ticks (0-23999 per day).
	// Updated from ClientboundUpdateTime packets.
	// -1 indicates not yet initialized (no Update Time packet received).
	timeOfDay int64

	// entityProviderMu protects entityProvider
	entityProviderMu sync.RWMutex
	// entityProvider supplies entity snapshots for GetEntitiesInRange.
	// nil until WithEntityProvider is called; GetEntitiesInRange returns an
	// empty slice while nil.
	entityProvider models.EntityProvider

	// worldBorderMu protects worldBorder and hasWorldBorder
	worldBorderMu  sync.RWMutex
	worldBorder    models.WorldBorder
	hasWorldBorder bool

	// difficultyMu protects difficulty, difficultyLocked, and hasDifficulty
	difficultyMu     sync.RWMutex
	difficulty       uint8
	difficultyLocked bool
	hasDifficulty    bool

	// heightBoundsMu protects minSectionY/sectionCount — the active
	// dimension's build height range, in section-index terms. Defaults to
	// the Overworld's (MIN_SECTION_Y/SECTION_COUNT); SetHeightBounds
	// updates them from the dimension_type registry data once a
	// dimension's name is known (see agent.getDimensionHeightBounds).
	heightBoundsMu sync.RWMutex
	minSectionY    int32
	sectionCount   int32
}

// NewManager creates a new world manager.
func NewManager(versionHandler models.VersionHandler, events EventsListener, logger *slog.Logger) *Manager {
	// Determine if we should use calculated data length based on version
	// In 1.21.5+, the data array length is not sent as a VarInt but must be calculated
	useCalculatedLen := false
	hasFluidCount := false
	if versionHandler != nil {
		useCalculatedLen = versionRequiresCalculatedDataLen(versionHandler.Version())
		hasFluidCount = versionHasFluidCount(versionHandler.Version())
	}

	return &Manager{
		versionHandler:       versionHandler,
		events:               events,
		useCalculatedDataLen: useCalculatedLen,
		hasFluidCount:        hasFluidCount,
		logger:               utils.SafeLogger(logger),
		Columns:              make(map[ChunkPos]*ChunkData),
		blockOverrides:       make(map[ChunkPos]map[localBlockPos]uint32),
		worldAge:             -1, // Sentinel: not yet initialized
		timeOfDay:            -1, // Sentinel: not yet initialized
		minSectionY:          MIN_SECTION_Y,
		sectionCount:         SECTION_COUNT,
	}
}

// versionRequiresCalculatedDataLen returns true if the Minecraft version
// requires calculating data array length instead of reading it as a VarInt.
// This changed in 1.21.5.
func versionRequiresCalculatedDataLen(version string) bool {
	v, err := semver.Parse(version)
	if err != nil {
		return false // Unknown format, assume old behavior
	}
	c, err := semver.NewConstraints(">= 1.21.5")
	if err != nil {
		return false
	}
	return c.Check(v)
}

// versionHasFluidCount returns true if the Minecraft version's LevelChunkSection
// wire format includes a second short (fluidCount) after nonEmptyBlockCount,
// before the block states palette container. Confirmed present in 26.1's
// LevelChunkSection.write() (/net/minecraft/
// world/level/chunk/LevelChunkSection.java) and absent from 1.21.11's
// equivalent ChunkSection.writePacket() (/net/minecraft/world/chunk/ChunkSection.java), which writes only
// nonEmptyBlockCount.
func versionHasFluidCount(version string) bool {
	v, err := semver.Parse(version)
	if err != nil {
		return false // Unknown format, assume old behavior
	}
	c, err := semver.NewConstraints(">= 26.1")
	if err != nil {
		return false
	}
	return c.Check(v)
}

// GetBlockAt returns the block state ID at the given world coordinates.
// The second return value indicates whether the requested block payload is
// available and decoded. Light-only placeholders, isolated overrides and
// malformed sections are unknown, not air. Valid loaded air returns (0, true).
func (m *Manager) GetBlockAt(x, y, z float64) (uint32, bool) {
	// Convert floats to block coordinates using floor
	bx, by, bz := toBlockCoords(x, y, z)

	// Calculate chunk position
	chunkX := int32(bx) >> 4 // x / 16
	chunkZ := int32(bz) >> 4 // z / 16
	pos := ChunkPos{X: chunkX, Z: chunkZ}

	// Hold the chunk stable through lazy decode and override lookup.
	m.mu.RLock()
	defer m.mu.RUnlock()
	chunk, exists := m.Columns[pos]

	// Return false if chunk not loaded
	if !exists || chunk == nil {
		return 0, false
	}

	// Calculate chunk-relative coordinates
	relX := int(bx) & 15 // x % 16
	relZ := int(bz) & 15 // z % 16

	stateID, loaded := chunk.getBlockAtStatus(relX, int(by), relZ)
	if !loaded {
		return 0, false
	}
	// Overrides are meaningful only on top of available section data.
	if override, exists := m.getBlockOverride(bx, by, bz); exists {
		return override, true
	}
	return stateID, true
}

// GetBiomeAt returns the biome registry ID at the given block coordinates.
// The second return value mirrors GetBlockAt's chunk-loaded semantics.
func (m *Manager) GetBiomeAt(x, y, z int) (uint32, bool) {
	chunkX := int32(x) >> 4
	chunkZ := int32(z) >> 4
	pos := ChunkPos{X: chunkX, Z: chunkZ}

	m.mu.RLock()
	chunk, exists := m.Columns[pos]
	m.mu.RUnlock()

	if !exists || chunk == nil {
		return 0, false
	}

	relX := x & 15
	relZ := z & 15

	return chunk.GetBiomeAt(relX, y, relZ), true
}

// GetLightLevel returns sky/block light (0-15 each) at the given block
// coordinates. loaded is false if no light data has been received for the
// containing chunk section.
func (m *Manager) GetLightLevel(x, y, z int) (sky, block uint8, loaded bool) {
	chunkX := int32(x) >> 4
	chunkZ := int32(z) >> 4
	pos := ChunkPos{X: chunkX, Z: chunkZ}

	m.mu.RLock()
	chunk, exists := m.Columns[pos]
	m.mu.RUnlock()

	if !exists || chunk == nil {
		return 0, 0, false
	}

	relX := x & 15
	relZ := z & 15

	return chunk.GetLightLevel(relX, y, relZ)
}

// HandleChunkLight stores light data for a chunk, parsed from either
// ClientboundLevelChunkWithLight (chunk load) or the standalone
// ClientboundUpdateLight packet. If the chunk hasn't been loaded yet (light
// arrived before/without its chunk — not expected on the chunk-load path,
// possible in principle for a standalone update), a placeholder ChunkData is
// created to hold the light; a subsequent HandleChunkLoad for the same
// position replaces it wholesale and any such light is lost. Not expected to
// matter in practice: light updates for a chunk the client hasn't loaded are
// not useful data (nothing renders/queries it), and this repo doesn't
// currently do anything with light besides record it.
func (m *Manager) HandleChunkLight(chunkX, chunkZ int32, light models.ChunkLightData) {
	pos := ChunkPos{X: chunkX, Z: chunkZ}

	m.mu.Lock()
	chunk, exists := m.Columns[pos]
	if !exists || chunk == nil {
		chunk = &ChunkData{X: chunkX, Z: chunkZ, logger: m.logger}
		m.Columns[pos] = chunk
	}
	m.mu.Unlock()

	chunk.SetLightData(light.SkyLightMask, light.BlockLightMask, light.SkyLight, light.BlockLight)
}

// HandleChunkBiomesUpdate applies post-load biome changes from a
// ClientboundChunkBiomes packet to already-loaded chunks. Updates for a
// chunk that isn't currently loaded are silently dropped — there is no
// section data to patch, and the chunk's eventual real load will carry
// correct up-to-date biome data of its own.
func (m *Manager) HandleChunkBiomesUpdate(updates []models.ChunkBiomeUpdate) {
	for _, u := range updates {
		pos := ChunkPos{X: u.ChunkX, Z: u.ChunkZ}
		m.mu.RLock()
		chunk, exists := m.Columns[pos]
		m.mu.RUnlock()
		if !exists || chunk == nil {
			continue
		}
		if err := chunk.ApplyBiomeUpdate(u.Data, m.useCalculatedDataLen); err != nil {
			// Non-fatal: subsequent block/biome queries just fall back to
			// whichever biome data was already loaded for the affected
			// sections.
			continue
		}
	}
}

// GetWorldAge returns the current server world age in ticks and whether it's been initialized.
// Returns (0, false) if no Update Time packet has been received yet.
// Returns (worldAge, true) when the value is valid from the server.
func (m *Manager) GetWorldAge() (int64, bool) {
	m.worldTimeMu.RLock()
	defer m.worldTimeMu.RUnlock()
	if m.worldAge < 0 {
		return 0, false
	}
	return m.worldAge, true
}

// GetTimeOfDay returns the current time of day in ticks and whether it's been initialized.
// Time of day ranges from 0-23999 ticks per day.
// Returns (0, false) if no Update Time packet has been received yet.
// Returns (timeOfDay, true) when the value is valid from the server.
func (m *Manager) GetTimeOfDay() (int64, bool) {
	m.worldTimeMu.RLock()
	defer m.worldTimeMu.RUnlock()
	if m.timeOfDay < 0 {
		return 0, false
	}
	return m.timeOfDay, true
}

// ticksPerDay bounds GetTimeOfDay's own documented 0-23999 contract - see
// SetWorldTime's doc comment for why that normalization has to happen here.
const ticksPerDay = 24000

// SetWorldTime updates both world age and time of day from the server's Update Time packet.
// This should be called whenever a ClientboundUpdateTime packet is received.
//
// The protocol's own "time of day" field is not actually bounded to a
// single day - vanilla sends the same ever-increasing absolute daytime
// counter worldAge itself is cut from (negative only to signal
// doDaylightCycle is off), leaving it to the receiver to reduce it to a
// single day's 0-23999 the way a vanilla client does before rendering the
// sun/moon. GetTimeOfDay's own doc comment already promises that bounded
// range, but nothing normalized it to match - confirmed live
// (mc-agent/rlenv's Sleep action tests, 2026-10-27): a raw value of
// 24289 (one day plus 289 ticks) read straight through here, silently
// breaking any day-cycle-relative comparison past the first in-game day.
// timeOfDay's existing negative-sentinel meaning ("not yet initialized"
// below GetTimeOfDay, same as worldAge) is left alone - only a
// non-negative value is reduced.
func (m *Manager) SetWorldTime(worldAge, timeOfDay int64) {
	m.worldTimeMu.Lock()
	defer m.worldTimeMu.Unlock()
	m.worldAge = worldAge
	if timeOfDay >= 0 {
		timeOfDay %= ticksPerDay
	}
	m.timeOfDay = timeOfDay
}

// GetBlockStatus is GetBlockAt with integer coordinates.
//
// Deprecated: thin wrapper kept for existing int-coordinate callers — see
// models.World.GetBlockStatus's doc comment. Prefer GetBlockAt in new code.
func (m *Manager) GetBlockStatus(x, y, z int) (uint32, bool) {
	return m.GetBlockAt(float64(x), float64(y), float64(z))
}

// WithEntityProvider configures the source GetEntitiesInRange queries for
// entity snapshots. Returns m for chaining. Safe to call at any time; takes
// effect for subsequent GetEntitiesInRange calls.
func (m *Manager) WithEntityProvider(provider models.EntityProvider) *Manager {
	m.entityProviderMu.Lock()
	m.entityProvider = provider
	m.entityProviderMu.Unlock()
	return m
}

// GetEntitiesInRange returns all entities whose AABBs overlap with the query
// box. Returns an empty slice if no EntityProvider has been configured.
func (m *Manager) GetEntitiesInRange(queryBB models.AABB) []models.EntityBounds {
	m.entityProviderMu.RLock()
	provider := m.entityProvider
	m.entityProviderMu.RUnlock()

	if provider == nil {
		return []models.EntityBounds{}
	}

	snapshots := provider.GetEntitiesSnapshot()
	result := make([]models.EntityBounds, 0, len(snapshots))

	for entityID, snapshot := range snapshots {
		dimensions := models.EntityDimensionsFor(snapshot.EntityType)
		entityBB := models.AABB{
			X: models.MinMax{
				Min: snapshot.Pos.X - dimensions.Width/2,
				Max: snapshot.Pos.X + dimensions.Width/2,
			},
			Y: models.MinMax{
				Min: snapshot.Pos.Y,
				Max: snapshot.Pos.Y + dimensions.Height,
			},
			Z: models.MinMax{
				Min: snapshot.Pos.Z - dimensions.Width/2,
				Max: snapshot.Pos.Z + dimensions.Width/2,
			},
		}

		// Check for AABB overlap (separate on each axis)
		if queryBB.X.Min < entityBB.X.Max && queryBB.X.Max > entityBB.X.Min &&
			queryBB.Y.Min < entityBB.Y.Max && queryBB.Y.Max > entityBB.Y.Min &&
			queryBB.Z.Min < entityBB.Z.Max && queryBB.Z.Max > entityBB.Z.Min {
			result = append(result, models.EntityBounds{
				EntityID:  entityID,
				AABB:      entityBB,
				Velocity:  snapshot.Vel,
				Standable: snapshot.IsStandableSurface,
			})
		}
	}

	return result
}

// GetWorldBorder returns the current world border state and whether a
// ClientboundInitializeWorldBorder packet has been received yet.
func (m *Manager) GetWorldBorder() (models.WorldBorder, bool) {
	m.worldBorderMu.RLock()
	defer m.worldBorderMu.RUnlock()
	return m.worldBorder, m.hasWorldBorder
}

// SetWorldBorder replaces the full world border state. Called when a
// ClientboundInitializeWorldBorder packet is received.
func (m *Manager) SetWorldBorder(b models.WorldBorder) {
	m.worldBorderMu.Lock()
	defer m.worldBorderMu.Unlock()
	m.worldBorder = b
	m.hasWorldBorder = true
}

// SetWorldBorderCenter updates the border's center. Called when a
// ClientboundSetBorderCenter packet is received.
func (m *Manager) SetWorldBorderCenter(x, z float64) {
	m.worldBorderMu.Lock()
	defer m.worldBorderMu.Unlock()
	m.worldBorder.CenterX = x
	m.worldBorder.CenterZ = z
	m.hasWorldBorder = true
}

// SetWorldBorderSize updates the border's diameter (no lerp in progress).
// Called when a ClientboundSetBorderSize packet is received.
func (m *Manager) SetWorldBorderSize(diameter float64) {
	m.worldBorderMu.Lock()
	defer m.worldBorderMu.Unlock()
	m.worldBorder.OldDiameter = diameter
	m.worldBorder.NewDiameter = diameter
	m.worldBorder.SpeedTicks = 0
	m.hasWorldBorder = true
}

// SetWorldBorderLerpSize starts (or updates) a border resize animation.
// Called when a ClientboundSetBorderLerpSize packet is received.
func (m *Manager) SetWorldBorderLerpSize(oldDiameter, newDiameter float64, speedTicks int64) {
	m.worldBorderMu.Lock()
	defer m.worldBorderMu.Unlock()
	m.worldBorder.OldDiameter = oldDiameter
	m.worldBorder.NewDiameter = newDiameter
	m.worldBorder.SpeedTicks = speedTicks
	m.hasWorldBorder = true
}

// SetWorldBorderWarningDelay updates the border's warning time in ticks.
// Called when a ClientboundSetBorderWarningDelay packet is received.
func (m *Manager) SetWorldBorderWarningDelay(warningTimeTicks int32) {
	m.worldBorderMu.Lock()
	defer m.worldBorderMu.Unlock()
	m.worldBorder.WarningTimeTicks = warningTimeTicks
	m.hasWorldBorder = true
}

// SetWorldBorderWarningDistance updates the border's warning distance in
// blocks. Called when a ClientboundSetBorderWarningDistance packet is
// received.
func (m *Manager) SetWorldBorderWarningDistance(warningBlocks int32) {
	m.worldBorderMu.Lock()
	defer m.worldBorderMu.Unlock()
	m.worldBorder.WarningBlocks = warningBlocks
	m.hasWorldBorder = true
}

// GetDifficulty returns the current difficulty, whether it's locked, and
// whether a ClientboundChangeDifficulty packet has been received yet.
func (m *Manager) GetDifficulty() (difficulty uint8, locked bool, ok bool) {
	m.difficultyMu.RLock()
	defer m.difficultyMu.RUnlock()
	return m.difficulty, m.difficultyLocked, m.hasDifficulty
}

// SetDifficulty updates difficulty and lock state. Called when a
// ClientboundChangeDifficulty packet is received.
func (m *Manager) SetDifficulty(difficulty uint8, locked bool) {
	m.difficultyMu.Lock()
	defer m.difficultyMu.Unlock()
	m.difficulty = difficulty
	m.difficultyLocked = locked
	m.hasDifficulty = true
}

// GetHeightBounds returns the active dimension's world-Y build height
// range [minY, maxY] inclusive. Defaults to the Overworld's -64..319 until
// SetHeightBounds is called with a different dimension's bounds.
func (m *Manager) GetHeightBounds() (minY, maxY int32) {
	m.heightBoundsMu.RLock()
	defer m.heightBoundsMu.RUnlock()
	minY = m.minSectionY * SECTION_HEIGHT
	maxY = (m.minSectionY+m.sectionCount)*SECTION_HEIGHT - 1
	return minY, maxY
}

// SetHeightBounds updates the active dimension's world-Y build height
// range from [minY, maxY] inclusive (e.g. from a dimension_type registry
// entry's min_y/height NBT fields: maxY = min_y + height - 1). Both are
// always 16-aligned in vanilla (every dimension's height is a whole number
// of 16-block sections). Called on a dimension change once the new
// dimension's name is known (see agent.getDimensionHeightBounds) — chunks
// loaded after this call (via HandleChunkLoad) use the new bounds; chunks
// already loaded keep whatever bounds they were created with (irrelevant
// in practice, since Reset() clears all chunks on every dimension change
// anyway).
func (m *Manager) SetHeightBounds(minY, maxY int32) {
	m.heightBoundsMu.Lock()
	defer m.heightBoundsMu.Unlock()
	m.minSectionY = minY / SECTION_HEIGHT
	m.sectionCount = (maxY - minY + 1) / SECTION_HEIGHT
}

// HandleChunkLoad processes a chunk data packet and stores the chunk.
func (m *Manager) HandleChunkLoad(chunkX, chunkZ int32, data []byte) error {
	pos := ChunkPos{X: chunkX, Z: chunkZ}

	m.heightBoundsMu.RLock()
	minSectionY, sectionCount := m.minSectionY, m.sectionCount
	m.heightBoundsMu.RUnlock()

	// Create chunk data with version-appropriate parsing flag
	chunk := &ChunkData{
		X:                    chunkX,
		Z:                    chunkZ,
		RawData:              data,
		UseCalculatedDataLen: m.useCalculatedDataLen,
		HasFluidCount:        m.hasFluidCount,
		MinSectionY:          minSectionY,
		SectionCount:         sectionCount,
		logger:               m.logger,
	}

	// Store the chunk
	m.mu.Lock()
	m.Columns[pos] = chunk
	// Clear any overrides for this chunk since we have fresh data
	m.clearOverridesForChunk(chunkX, chunkZ)
	m.mu.Unlock()

	// Notify listener
	if m.events.LoadChunk != nil {
		return m.events.LoadChunk(pos)
	}
	return nil
}

// HandleChunkUnload removes a chunk from the world.
func (m *Manager) HandleChunkUnload(chunkX, chunkZ int32) error {
	pos := ChunkPos{X: chunkX, Z: chunkZ}

	// Remove the chunk
	m.mu.Lock()
	delete(m.Columns, pos)
	// Clear overrides for this chunk
	m.clearOverridesForChunk(chunkX, chunkZ)
	m.mu.Unlock()

	// Notify listener
	if m.events.UnloadChunk != nil {
		return m.events.UnloadChunk(pos)
	}
	return nil
}

// HandleBlockUpdate updates a single block in the world.
func (m *Manager) HandleBlockUpdate(x, y, z int64, blockStateID int32) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	m.setBlockOverride(x, y, z, uint32(blockStateID))
}

// HandleSectionBlocksUpdate updates multiple blocks in a section.
func (m *Manager) HandleSectionBlocksUpdate(blocks []models.BlockUpdate) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, block := range blocks {
		m.setBlockOverride(block.X, block.Y, block.Z, uint32(block.BlockStateID))
	}
}

// Reset clears all world data (called on respawn/dimension change). A
// Respawn is a protocol-level blanket wipe — the old dimension's chunks,
// world age/time of day, difficulty, and world border are all stale the
// instant it arrives, since the new dimension sends its own copies of all
// of these independently and there is no guarantee of when (world age/time
// and difficulty are typically resent immediately; a custom world border
// may not be resent at all if the new dimension uses the default border).
// Leaving any of them un-reset would let old-dimension values linger
// indefinitely if the new dimension's packet for that particular piece of
// state happens to arrive late, or never.
func (m *Manager) Reset() {
	m.mu.Lock()
	m.Columns = make(map[ChunkPos]*ChunkData)
	m.clearAllOverrides()
	m.mu.Unlock()

	m.worldTimeMu.Lock()
	m.worldAge = -1
	m.timeOfDay = -1
	m.worldTimeMu.Unlock()

	m.difficultyMu.Lock()
	m.difficulty = 0
	m.difficultyLocked = false
	m.hasDifficulty = false
	m.difficultyMu.Unlock()

	m.worldBorderMu.Lock()
	m.worldBorder = models.WorldBorder{}
	m.hasWorldBorder = false
	m.worldBorderMu.Unlock()
}

// Block override methods

func (m *Manager) getBlockOverride(x, y, z int64) (uint32, bool) {
	chunkPos, local := chunkAndLocalPos(x, y, z)
	m.overridesMu.RLock()
	defer m.overridesMu.RUnlock()
	chunkOverrides, ok := m.blockOverrides[chunkPos]
	if !ok {
		return 0, false
	}
	stateID, ok := chunkOverrides[local]
	return stateID, ok
}

func (m *Manager) setBlockOverride(x, y, z int64, state uint32) {
	chunkPos, local := chunkAndLocalPos(x, y, z)
	m.overridesMu.Lock()
	defer m.overridesMu.Unlock()
	chunkOverrides, ok := m.blockOverrides[chunkPos]
	if !ok {
		chunkOverrides = make(map[localBlockPos]uint32)
		m.blockOverrides[chunkPos] = chunkOverrides
	}
	chunkOverrides[local] = state
}

// clearOverridesForChunk discards every override recorded for one chunk
// column in a single map delete - see Manager.blockOverrides' own doc
// comment for why this used to be an O(n) scan of every override this
// Manager had ever recorded, for every call.
func (m *Manager) clearOverridesForChunk(chunkX, chunkZ int32) {
	m.overridesMu.Lock()
	defer m.overridesMu.Unlock()
	delete(m.blockOverrides, ChunkPos{X: chunkX, Z: chunkZ})
}

func (m *Manager) clearAllOverrides() {
	m.overridesMu.Lock()
	defer m.overridesMu.Unlock()
	m.blockOverrides = make(map[ChunkPos]map[localBlockPos]uint32)
}

// Utility functions

func toBlockCoords(x, y, z float64) (int64, int64, int64) {
	return int64(math.Floor(x)), int64(math.Floor(y)), int64(math.Floor(z))
}
