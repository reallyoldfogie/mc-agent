package agent

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/davecgh/go-spew/spew"
	"github.com/google/uuid"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/physics"
	mcworld "github.com/reallyoldfogie/mc-agent/world"
	bot "github.com/reallyoldfogie/mc-bot-go/bot"
)

// winGameRespawnDelaySeenCredits/winGameRespawnDelayAlreadySeenCredits are
// how long onGameEvent's win-game branch waits before sending
// PERFORM_RESPAWN. Vanilla lets a human player skip the end credits by
// pressing any key the moment they start scrolling, so neither value
// attempts to match the credits' real runtime - they only need to be "long
// enough not to race the server's own processing of the win-game event."
const (
	winGameRespawnDelaySeenCredits        = 2 * time.Second
	winGameRespawnDelayAlreadySeenCredits = 500 * time.Millisecond
)

// handlers returns set of packet handlers needed.
func (a *agent) handlers() []bot.PacketHandler {
	if a.packetMgr == nil {
		return nil
	}

	handlers := []bot.PacketHandler{
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundSound"),
			Name:     "ClientboundSound",
			Priority: 0,
			F:        a.onSoundPacket,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundAddEntity"),
			Name:     "ClientboundAddEntity",
			Priority: 0,
			F:        a.onAddEntity,
		},
		// MoveEntityPosRot (packet ID 47/0x2F) - entity position + rotation update
		// Aliases: "ClientboundEntityMoveLook" in 1.21.8+ (same packet ID)
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundMoveEntityPosRot"),
			Name:     "ClientboundMoveEntityPosRot",
			Priority: 0,
			F:        a.onMoveEntityPosRot,
		},
		// MoveEntityPos (packet ID 46/0x2E) - entity relative position update only
		// Aliases: "ClientboundRelEntityMove" in 1.21.8+ (same packet ID)
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundMoveEntityPos"),
			Name:     "ClientboundMoveEntityPos",
			Priority: 0,
			F:        a.onMoveEntityPos,
		},
		// SyncEntityPosition (packet ID 31/0x1F) - absolute position sync
		// Available in all 1.21+ versions, provides absolute position with implicit velocity
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundSyncEntityPosition"),
			Name:     "ClientboundSyncEntityPosition",
			Priority: 0,
			F:        a.onSyncEntityPosition,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundTeleportEntity"),
			Name:     "ClientboundTeleportEntity",
			Priority: 0,
			F:        a.onTeleportEntity,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundRemoveEntities"),
			Name:     "ClientboundRemoveEntities",
			Priority: 0,
			F:        a.onRemoveEntities,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundEntityMetadata"),
			Name:     "ClientboundEntityMetadata",
			Priority: 0,
			F:        a.onSetEntityMetadata,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundEntityVelocity"),
			Name:     "ClientboundEntityVelocity",
			Priority: 0,
			F:        a.onEntityVelocityUpdate,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundEntityStatus"),
			Name:     "ClientboundEntityStatus",
			Priority: 0,
			F:        a.onEntityStatus,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundDamageEvent"),
			Name:     "ClientboundDamageEvent",
			Priority: 0,
			F:        a.onDamageEvent,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundExplosion"),
			Name:     "ClientboundExplosion",
			Priority: 0,
			F:        a.onExplosion,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundSetPassengers"),
			Name:     "ClientboundSetPassengers",
			Priority: 0,
			F:        a.onSetPassengers,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundMoveVehicle"),
			Name:     "ClientboundMoveVehicle",
			Priority: 0,
			F:        a.onClientboundMoveVehicle,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundGameEvent"),
			Name:     "ClientboundGameEvent",
			Priority: 0,
			F:        a.onGameEvent,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundAbilities"),
			Name:     "ClientboundAbilities",
			Priority: 0,
			F:        a.onPlayerAbilities,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundEntityUpdateAttributes"),
			Name:     "ClientboundEntityUpdateAttributes",
			Priority: 0,
			F:        a.onEntityUpdateAttributes,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundEntityEquipment"),
			Name:     "ClientboundEntityEquipment",
			Priority: 0,
			F:        a.onEntityEquipment,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundEntityEffect"),
			Name:     "ClientboundEntityEffect",
			Priority: 0,
			F:        a.onEntityEffect,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundRemoveEntityEffect"),
			Name:     "ClientboundRemoveEntityEffect",
			Priority: 0,
			F:        a.onRemoveEntityEffect,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundEntityHeadRotation"),
			Name:     "ClientboundEntityHeadRotation",
			Priority: 0,
			F:        a.onEntityHeadRotation,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundEntityLook"),
			Name:     "ClientboundEntityLook",
			Priority: 0,
			F:        a.onEntityLook,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundLogin"),
			Name:     "ClientboundLogin",
			Priority: 100,
			F:        a.onLogin,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundRespawn"),
			Name:     "ClientboundRespawn",
			Priority: 100,
			F:        a.onRespawn,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundPosition"),
			Name:     "ClientboundPosition",
			Priority: 63,
			F:        a.onClientboundPosition,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundPlayerInfo"),
			Name:     "ClientboundPlayerInfo",
			Priority: 90,
			F: func(p pk.Packet) error {
				if a.moveMirror != nil {
					a.moveMirror.HandlePlayerInfo(p)
				}
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundTeams"),
			Name:     "ClientboundTeams",
			Priority: 0,
			F:        a.onTeams,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundSetChunkCacheRadius"),
			Name:     "ClientboundSetChunkCacheRadius",
			Priority: 0,
			F:        a.onUpdateViewDistance,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundSetSimulationDistance"),
			Name:     "ClientboundSetSimulationDistance",
			Priority: 0,
			F:        a.onSimulationDistance,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundDeclareRecipes"),
			Name:     "ClientboundDeclareRecipes",
			Priority: 0,
			F:        a.onUpdateRecipes,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundDisconnect"),
			Name:     "ClientboundDisconnect",
			Priority: 0,
			F:        a.onDisconnect2,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundSetSlot"),
			Name:     "ClientboundSetSlot",
			Priority: 0,
			F:        a.onSetSlot,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundContainerSetContent"),
			Name:     "ClientboundContainerSetContent",
			Priority: 0,
			F:        a.onWindowItems,
		},
		// NOTE: no separate ClientboundSetEquipment handler. That name is only an
		// alias for ClientboundEntityEquipment (both resolve to the same packet
		// ID), so registering it again would run two handlers for one packet.
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundUpdateTime"),
			Name:     "ClientboundUpdateTime",
			Priority: 0,
			F:        a.onUpdateTime,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundSetTickingState"),
			Name:     "ClientboundSetTickingState",
			Priority: 0,
			F:        a.onSetTickingState,
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundCustomPayload"),
			Name:     "ClientboundCustomPayload",
			Priority: 0,
			F:        a.onCustomPayload,
		},
	}
	// NOTE: Config-phase handlers (registryHandlers, FinishConfiguration) must NOT
	// be registered here. The event system dispatches by numeric packet ID with no
	// phase awareness, and config-phase IDs collide with play-phase IDs (e.g.
	// config RegistryData=7 vs play TileEntityData=7). This caused play-phase
	// packets to be misinterpreted as registry data, overwriting loaded registries
	// with empty/corrupt entries.
	//
	// Config-phase processing is handled during joinConfiguration:
	//   - RegistryData → onRegistryDataCallback (populates a.registries)
	//   - FinishConfiguration → ack sent by bot client
	// NotifyLoginSeen is called from onClientboundPosition on the first play-phase
	// position packet, which is the correct timing for replay mirror emissions.

	// Include world packet handlers when using mc-agent world with version handler
	handlers = append(handlers, a.worldPacketHandlers()...)

	return handlers
}

// onDisconnect handles cleanup on disconnect packet.
func (a *agent) onDisconnect2(p pk.Packet) error {
	a.setEntityID(-1)

	name := ""
	if a.client != nil {
		name = a.cfg.Name
	}

	if a.versionHandler == nil {
		a.logf("[Agent %s] Disconnected from server.", name)
		return nil
	}

	reason, err := a.versionHandler.Play().ParseDisconnect(p)
	if err != nil {
		a.logf("[Agent %s] Disconnected from server.", name)
		return nil
	}

	a.logf("[Agent %s] Disconnected from server: %s", name, reason)
	return nil
}

// onCustomPayload handles an inbound CustomPayload (plugin message) packet by
// parsing out its channel and raw payload bytes and fanning it out to every
// callback registered via RegisterPluginMessageCallback. This handler itself
// knows nothing about any particular mod's channel namespace or payload
// format - that's the registered callback's job (e.g. courier, for
// item_transfer:*).
func (a *agent) onCustomPayload(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	channel, data, err := a.versionHandler.Play().ParseCustomPayload(p)
	if err != nil {
		return err
	}

	a.callPluginMessageCallbacks(channel, data)
	return nil
}

// onAddEntity tracks new or respawned entities.
func (a *agent) onAddEntity(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, entityType, _, uuid, x, y, z, yaw, pitch, velX, velY, velZ, err := a.versionHandler.Play().Entities().ParseAddEntity(p)
	if err != nil {
		return err
	}

	// Debug logging: Log entity spawns with type name lookup
	var entityTypeName string
	reg := a.GetRegistry("minecraft:entity_type")
	if reg != nil && reg.IsReady() {
		if name, ok := reg.GetNameByID(entityType); ok {
			entityTypeName = name
		}
	}
	if entityTypeName == "minecraft:arrow" {
		a.logf("[onAddEntity] ARROW SPAWN: entityID=%d, pos=(%.2f, %.2f, %.2f), yaw=%d, pitch=%d, vel=(%.4f, %.4f, %.4f)", entityID, x, y, z, yaw, pitch, velX, velY, velZ)
	} else if entityTypeName != "" {
		a.logf("[onAddEntity] Entity spawn: entityID=%d, type=%s, pos=(%.2f, %.2f, %.2f), yaw=%d, pitch=%d, vel=(%.4f, %.4f, %.4f)", entityID, entityTypeName, x, y, z, yaw, pitch, velX, velY, velZ)
	}

	a.entitiesMu.Lock()
	now := time.Now()
	// Replace the record even when the ID already exists. The server may reuse
	// IDs after RemoveEntities, and mutating the old record would leak its
	// health/effects/equipment/removed state into the new entity.
	a.entities[entityID] = newTrackedEntityFromSpawn(entityID, entityType, uuid, x, y, z, yaw, pitch, velX, velY, velZ, now)
	a.entitiesMu.Unlock()

	// Register entity in the metadata handler's entity registry
	if a.entityRegistry != nil {
		var entityTypeStr models.EntityType
		reg := a.GetRegistry("minecraft:entity_type")
		if reg != nil && reg.IsReady() {
			if name, ok := reg.GetNameByID(entityType); ok {
				// Map registry name to EntityType (e.g., "minecraft:player" -> EntityTypePlayer).
				// GetNameByID returns the full namespaced registry name; models.EntityType
				// constants are all bare (no "minecraft:" prefix, see entity_registry.go),
				// so the prefix has to be stripped here for this to ever match one — this
				// was previously cast through unstripped, so entityRegistry.GetEntityType()
				// never matched any EntityType constant for any entity.
				localName := name
				if idx := strings.IndexByte(localName, ':'); idx >= 0 {
					localName = localName[idx+1:]
				}
				entityTypeStr = models.EntityType(localName)
			}
		} else {
			a.logf("[onAddEntity] Warning: Entity type registry not ready when registering entity %d. Type ID: %d", entityID, entityType)
		}
		if entityTypeStr == "" {
			entityTypeStr = models.EntityTypeUnknown
		}
		a.entityRegistry.RegisterEntity(entityID, entityTypeStr)
		a.logf("[onAddEntity] Registered entity %d as type %s in metadata handler", entityID, entityTypeStr)
	} else {
		a.logf("[onAddEntity] Warning: entityRegistry is nil, cannot register entity %d", entityID)
	}

	if a.moveMirror != nil && entityID == a.GetEntityID() {
		a.moveMirror.SetEntityType(entityType)
	}

	// Check if this is a projectile with a pending callback
	if reg != nil && reg.IsReady() {
		if name, ok := reg.GetNameByID(entityType); ok {
			if projType, isProjectile := projectileTypeFromEntityName(name); isProjectile {
				// Look for matching pending callback
				a.pendingProjectilesMu.Lock()
				for i, pending := range a.pendingProjectiles {
					if pending.projectileType == projType {
						// Found matching projectile - move to active tracking
						a.activeProjectilesMu.Lock()
						now := time.Now()
						spawnPos := models.V3{X: x, Y: y, Z: z}
						spawnVel := models.V3{X: velX, Y: velY, Z: velZ}
						a.activeProjectiles[entityID] = &activeProjectileInfo{
							projectileType: projType,
							firedAt:        now,
							callbacks:      pending.callbacks,
							callbacksFired: false,
							// Initialize position history with spawn position
							lastServerPos:     spawnPos,
							currentServerPos:  spawnPos,
							lastServerTime:    time.Time{}, // Zero time initially
							currentServerTime: now,
							interpolatedPos:   spawnPos,
							// Store spawn data for velocity-based interpolation before position updates
							spawnPos:      spawnPos,
							spawnTime:     now,
							spawnVelocity: spawnVel,
							// Target information for hit validation
							targetPos: pending.targetPos,
							hasTarget: pending.hasTarget,
							// Callback timeout tracking
							callbackRegisteredAt: now,
						}
						a.activeProjectilesMu.Unlock()

						// Remove from pending queue
						a.pendingProjectiles = append(a.pendingProjectiles[:i], a.pendingProjectiles[i+1:]...)
						a.logf("[onAddEntity] Matched projectile %s (entityID=%d) to pending callbacks (count=%d)", name, entityID, len(pending.callbacks))
						break
					}
				}
				a.pendingProjectilesMu.Unlock()
			}
		}
	}

	return nil
}

// onMoveEntityPosRot updates incremental position and rotation.
func (a *agent) onMoveEntityPosRot(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, dx, dy, dz, yaw, pitch, _, err := a.versionHandler.Play().Entities().ParseMoveEntityPosRot(p)
	if err != nil {
		return err
	}

	// This whole handler logs at Debug, not Info: every one of its calls
	// below fires once per packet (or per matching entity-state branch)
	// for what's fundamentally routine per-tick entity tracking, not an
	// error condition - see onUpdateTime's own doc comment (2026-09-23)
	// for the same tick-rate/agent-count volume scaling this shares.
	a.log().Debug("Received pos/rot update", "agent", a.cfg.Name, "entityID", entityID,
		"deltaX", float64(dx)/(128*32), "deltaY", float64(dy)/(128*32), "deltaZ", float64(dz)/(128*32), "yaw", yaw, "pitch", pitch)

	// Snapshot entity data (MINIMAL LOCK SCOPE)
	now := time.Now()
	var oldX, oldY, oldZ, newX, newY, newZ float64
	var entityType int32
	var callbackPos *models.V3

	a.entitiesMu.Lock()
	if e, ok := a.entities[entityID]; ok {
		oldX, oldY, oldZ = e.X, e.Y, e.Z
		// Minecraft encodes position deltas as fixed-point: divide by (128*32=4096) to convert to block units
		e.X += float64(dx) / (128 * 32)
		e.Y += float64(dy) / (128 * 32)
		e.Z += float64(dz) / (128 * 32)
		e.Yaw, e.Pitch = yaw, pitch
		newX, newY, newZ = e.X, e.Y, e.Z
		entityType = e.EntityType

		if dx != 0 || dy != 0 || dz != 0 {
			e.lastServerX, e.lastServerY, e.lastServerZ = oldX, oldY, oldZ
			e.lastServerUpdateTime = e.currentServerUpdateTime
			e.currentServerUpdateTime = now
			e.LastPositionUpdate = now
		}
		callbackPos = &models.V3{X: newX, Y: newY, Z: newZ}
	}
	a.entitiesMu.Unlock()

	// All remaining work OUTSIDE the lock

	if callbackPos == nil {
		a.log().Debug("[onMoveEntityPosRot] Entity not found in map", "entityID", entityID)
		return nil
	}

	a.log().Debug("[onMoveEntityPosRot] Entity found in map", "entityID", entityID,
		"oldX", oldX, "oldY", oldY, "oldZ", oldZ,
		"deltaX", float64(dx)/(128*32), "deltaY", float64(dy)/(128*32), "deltaZ", float64(dz)/(128*32),
		"newX", newX, "newY", newY, "newZ", newZ)

	// Update active projectiles (separate lock, no entity lock held)
	if dx != 0 || dy != 0 || dz != 0 {
		a.activeProjectilesMu.Lock()
		if projInfo, exists := a.activeProjectiles[entityID]; exists {
			projInfo.lastServerPos = models.V3{X: oldX, Y: oldY, Z: oldZ}
			projInfo.lastServerTime = projInfo.currentServerTime
			projInfo.currentServerPos = models.V3{X: newX, Y: newY, Z: newZ}
			projInfo.currentServerTime = now
			projInfo.positionHistory = append(projInfo.positionHistory, projInfo.currentServerPos)
			a.log().Debug("[onMoveEntityPosRot] PROJECTILE", "entityID", entityID,
				"oldX", oldX, "oldY", oldY, "oldZ", oldZ,
				"deltaX", float64(dx)/(128*32), "deltaY", float64(dy)/(128*32), "deltaZ", float64(dz)/(128*32),
				"newX", newX, "newY", newY, "newZ", newZ, "yaw", yaw, "pitch", pitch)
		}
		a.activeProjectilesMu.Unlock()
	} else {
		a.activeProjectilesMu.Lock()
		if projInfo, exists := a.activeProjectiles[entityID]; exists {
			projInfo.currentServerTime = now
			a.log().Debug("[onMoveEntityPosRot] PROJECTILE: no position delta, updated time", "entityID", entityID)
		}
		a.activeProjectilesMu.Unlock()
	}

	// Debug logging (no locks held)
	if dx != 0 || dy != 0 || dz != 0 {
		if reg := a.GetRegistry("minecraft:entity_type"); reg != nil && reg.IsReady() {
			if name, ok := reg.GetNameByID(entityType); ok {
				deltaX := float64(dx) / (128 * 32)
				deltaY := float64(dy) / (128 * 32)
				deltaZ := float64(dz) / (128 * 32)
				a.log().Debug("[onMoveEntityPosRot]", "entityType", name, "entityID", entityID,
					"oldX", oldX, "oldY", oldY, "oldZ", oldZ,
					"deltaX", deltaX, "deltaY", deltaY, "deltaZ", deltaZ,
					"newX", newX, "newY", newY, "newZ", newZ, "yaw", yaw, "pitch", pitch)
			}
		}
	}

	// Sync mounted entity position (NO LOCK HELD - can block on physics calls)
	a.movementMu.RLock()
	moveExec := a.moveExec
	a.movementMu.RUnlock()
	if moveExec != nil {
		if isMountable, ok := moveExec.(interface{ GetMountedEntityID() int32 }); ok {
			if isMountable.GetMountedEntityID() == entityID {
				// Determine rotation type (minecart/boat are independent)
				isIndependentRotation := false
				if reg := a.GetRegistry("minecraft:entity_type"); reg != nil && reg.IsReady() {
					if name, ok := reg.GetNameByID(entityType); ok {
						isIndependentRotation = (name == "minecraft:minecart" || name == "minecraft:boat")
					}
				}

				if isIndependentRotation {
					if syncer, ok := moveExec.(interface {
						SyncMountedPosition(float64, float64, float64)
					}); ok {
						syncer.SyncMountedPosition(newX, newY, newZ)
						a.log().Debug("[onMoveEntityPosRot] Mounted minecart/boat position synced (rotation independent)", "entityID", entityID, "newX", newX, "newY", newY, "newZ", newZ)
					}
				} else {
					if syncer, ok := moveExec.(interface {
						SyncMountedPositionWithRotation(float64, float64, float64, float64, float64)
					}); ok {
						yawDegrees := float64(yaw) * 360.0 / 256.0
						pitchDegrees := float64(pitch) * 360.0 / 256.0
						syncer.SyncMountedPositionWithRotation(newX, newY, newZ, yawDegrees, pitchDegrees)
						a.log().Debug("[onMoveEntityPosRot] Mounted entity position synced", "entityID", entityID, "newX", newX, "newY", newY, "newZ", newZ, "yawDegrees", yawDegrees, "pitchDegrees", pitchDegrees)
					}
				}
			}
		}
	}

	// Call position update callbacks (outside all locks)
	a.log().Debug("[onMoveEntityPosRot] Calling position callbacks", "entityID", entityID, "x", callbackPos.X, "y", callbackPos.Y, "z", callbackPos.Z)
	a.callEntityPositionCallbacks(entityID, callbackPos.X, callbackPos.Y, callbackPos.Z)
	return nil
}

// onMoveEntityPos updates incremental position without rotation.
func (a *agent) onMoveEntityPos(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, dx, dy, dz, _, err := a.versionHandler.Play().Entities().ParseMoveEntityPos(p)
	if err != nil {
		return err
	}

	// Snapshot entity data (MINIMAL LOCK SCOPE)
	now := time.Now()
	var oldX, oldY, oldZ, newX, newY, newZ float64
	var callbackPos *models.V3

	a.entitiesMu.Lock()
	if e, ok := a.entities[entityID]; ok {
		oldX, oldY, oldZ = e.X, e.Y, e.Z
		e.X += float64(dx) / (128 * 32)
		e.Y += float64(dy) / (128 * 32)
		e.Z += float64(dz) / (128 * 32)
		newX, newY, newZ = e.X, e.Y, e.Z

		if dx != 0 || dy != 0 || dz != 0 {
			e.lastServerX, e.lastServerY, e.lastServerZ = oldX, oldY, oldZ
			e.lastServerUpdateTime = e.currentServerUpdateTime
			e.currentServerUpdateTime = now
			e.LastPositionUpdate = now
		}
		callbackPos = &models.V3{X: newX, Y: newY, Z: newZ}
	}
	a.entitiesMu.Unlock()

	// All remaining work OUTSIDE the lock

	// Update active projectiles (separate lock, no entity lock held)
	if dx != 0 || dy != 0 || dz != 0 {
		a.activeProjectilesMu.Lock()
		if projInfo, exists := a.activeProjectiles[entityID]; exists {
			projInfo.lastServerPos = models.V3{X: oldX, Y: oldY, Z: oldZ}
			projInfo.lastServerTime = projInfo.currentServerTime
			projInfo.currentServerPos = models.V3{X: newX, Y: newY, Z: newZ}
			projInfo.currentServerTime = now
			projInfo.positionHistory = append(projInfo.positionHistory, projInfo.currentServerPos)
			a.log().Debug("[onMoveEntityPos] PROJECTILE", "entityID", entityID,
				"oldX", oldX, "oldY", oldY, "oldZ", oldZ,
				"deltaX", float64(dx)/(128*32), "deltaY", float64(dy)/(128*32), "deltaZ", float64(dz)/(128*32),
				"newX", newX, "newY", newY, "newZ", newZ)
		}
		a.activeProjectilesMu.Unlock()
	} else {
		a.activeProjectilesMu.Lock()
		if projInfo, exists := a.activeProjectiles[entityID]; exists {
			projInfo.currentServerTime = now
			a.log().Debug("[onMoveEntityPos] PROJECTILE: no position delta, updated time", "entityID", entityID)
		}
		a.activeProjectilesMu.Unlock()
	}

	// Handle projectile not in entities map
	if callbackPos == nil {
		a.activeProjectilesMu.Lock()
		if _, exists := a.activeProjectiles[entityID]; exists {
			a.log().Debug("[onMoveEntityPos] PROJECTILE not in entities map yet", "entityID", entityID,
				"deltaX", float64(dx)/(128*32), "deltaY", float64(dy)/(128*32), "deltaZ", float64(dz)/(128*32))
		}
		a.activeProjectilesMu.Unlock()
		return nil
	}

	// Sync mounted entity position (NO LOCK HELD - can block on physics calls)
	a.movementMu.RLock()
	moveExec := a.moveExec
	a.movementMu.RUnlock()
	if moveExec != nil {
		if isMountable, ok := moveExec.(interface{ GetMountedEntityID() int32 }); ok {
			if isMountable.GetMountedEntityID() == entityID {
				if syncer, ok := moveExec.(interface {
					SyncMountedPosition(float64, float64, float64)
				}); ok {
					syncer.SyncMountedPosition(newX, newY, newZ)
					a.log().Debug("[onMoveEntityPos] Mounted entity position synced", "entityID", entityID, "newX", newX, "newY", newY, "newZ", newZ)
				}
			}
		}
	}

	// Call position update callbacks (outside all locks)
	a.log().Debug("[onMoveEntityPos] Calling position callbacks", "entityID", entityID, "x", callbackPos.X, "y", callbackPos.Y, "z", callbackPos.Z)
	a.callEntityPositionCallbacks(entityID, callbackPos.X, callbackPos.Y, callbackPos.Z)
	return nil
}

// onSyncEntityPosition handles absolute position sync packets.
// This packet provides absolute coordinates and is used for explicit position synchronization.
func (a *agent) onSyncEntityPosition(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, x, y, z, dx, dy, dz, yaw, pitch, onGround, err := a.versionHandler.Play().Entities().ParseSyncEntityPosition(p)
	if err != nil {
		return err
	}

	// Debug, not Info - see onUpdateTime's own doc comment for why
	// (2026-09-23 tick-rate/agent-count log-volume investigation).
	a.log().Debug("Received entity position sync", "agent", a.cfg.Name, "entityID", entityID,
		"x", x, "y", y, "z", z, "velX", dx, "velY", dy, "velZ", dz, "yaw", yaw, "pitch", pitch, "onGround", onGround)

	// Snapshot entity data (MINIMAL LOCK SCOPE)
	now := time.Now()
	var oldX, oldY, oldZ, oldServerX, oldServerY, oldServerZ float64
	var oldLastServerUpdateTime time.Time
	var entityType int32
	var callbackPos *models.V3

	a.entitiesMu.Lock()
	if e, ok := a.entities[entityID]; ok {
		oldX, oldY, oldZ = e.X, e.Y, e.Z
		oldServerX, oldServerY, oldServerZ = e.lastServerX, e.lastServerY, e.lastServerZ
		oldLastServerUpdateTime = e.lastServerUpdateTime
		entityType = e.EntityType

		e.lastServerX, e.lastServerY, e.lastServerZ = e.X, e.Y, e.Z
		e.lastServerUpdateTime = e.currentServerUpdateTime
		e.X, e.Y, e.Z = x, y, z
		e.Yaw, e.Pitch = yaw, pitch
		e.currentServerUpdateTime = now
		e.LastPositionUpdate = now

		callbackPos = &models.V3{X: x, Y: y, Z: z}
	}
	a.entitiesMu.Unlock()

	// All remaining work OUTSIDE the lock

	// Debug logging (no locks held)
	if reg := a.GetRegistry("minecraft:entity_type"); reg != nil && reg.IsReady() {
		if name, ok := reg.GetNameByID(entityType); ok && name == "minecraft:arrow" {
			a.logf("[onSyncEntityPosition] ARROW: entityID=%d, oldPos=(%.2f, %.2f, %.2f), newPos=(%.2f, %.2f, %.2f), vel=(%.4f, %.4f, %.4f), ground=%v",
				entityID, oldX, oldY, oldZ, x, y, z, dx, dy, dz, onGround)
		}
	}

	// Update active projectiles (separate lock, no entity lock held)
	a.activeProjectilesMu.Lock()
	if projInfo, exists := a.activeProjectiles[entityID]; exists {
		projInfo.lastServerPos = models.V3{X: oldServerX, Y: oldServerY, Z: oldServerZ}
		projInfo.lastServerTime = oldLastServerUpdateTime
		projInfo.currentServerPos = models.V3{X: x, Y: y, Z: z}
		projInfo.currentServerTime = now
		projInfo.positionHistory = append(projInfo.positionHistory, projInfo.currentServerPos)
		a.logf("[onSyncEntityPosition] PROJECTILE: entityID=%d, oldPos=(%.2f,%.2f,%.2f), newPos=(%.2f,%.2f,%.2f)",
			entityID, oldServerX, oldServerY, oldServerZ, x, y, z)

		// Check if this projectile has a pending callback waiting for server position confirmation
		if projInfo.pendingCallbackFire && !projInfo.callbacksFired && len(projInfo.callbacks) > 0 {
			serverPos := models.V3{X: x, Y: y, Z: z}
			flightTime := now.Sub(projInfo.spawnTime).Seconds()

			hitResult := models.ProjectileResultBlock
			hitEntityID := int32(-1)
			if projInfo.pendingHitType == models.ProjectileHitEntity {
				hitResult = models.ProjectileResultEntity
				hitEntityID = entityID
			}
			evt := models.ProjectileHitEvent{
				ProjectileEntityID: entityID,
				HitType:            projInfo.pendingHitType,
				ProjectileType:     projInfo.projectileType,
				Position:           serverPos,
				FiredAt:            projInfo.firedAt,
				HitAt:              now,
				HitResult:          hitResult,
				HitEntityID:        hitEntityID,
			}

			for _, cb := range projInfo.callbacks {
				go cb(evt)
			}

			projInfo.callbacksFired = true
			a.logf("[onSyncEntityPosition] Fired pending projectile callbacks with server position: projectileID=%d, type=%s, hitType=%v, count=%d, flightTime=%.3fs, clientPred=(%.2f, %.2f, %.2f), serverPos=(%.2f, %.2f, %.2f), delta=%.2f blocks",
				entityID, projInfo.projectileType, projInfo.pendingHitType, len(projInfo.callbacks), flightTime,
				projInfo.pendingHitPos.X, projInfo.pendingHitPos.Y, projInfo.pendingHitPos.Z,
				serverPos.X, serverPos.Y, serverPos.Z,
				projInfo.pendingHitPos.DistanceTo(serverPos))
		}
	}
	a.activeProjectilesMu.Unlock()

	// Call position update callbacks (outside all locks)
	if callbackPos != nil {
		a.callEntityPositionCallbacks(entityID, callbackPos.X, callbackPos.Y, callbackPos.Z)
	}
	return nil
}

// onTeleportEntity handles absolute teleports.
func (a *agent) onTeleportEntity(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, x, y, z, yaw, pitch, _, err := a.versionHandler.Play().Entities().ParseTeleportEntity(p)
	if err != nil {
		return err
	}

	// Snapshot entity data (MINIMAL LOCK SCOPE)
	now := time.Now()
	var oldX, oldY, oldZ, oldServerX, oldServerY, oldServerZ float64
	var oldLastServerUpdateTime time.Time
	var entityType int32
	var callbackPos *models.V3

	a.entitiesMu.Lock()
	if e, ok := a.entities[entityID]; ok {
		oldX, oldY, oldZ = e.X, e.Y, e.Z
		oldServerX, oldServerY, oldServerZ = e.lastServerX, e.lastServerY, e.lastServerZ
		oldLastServerUpdateTime = e.lastServerUpdateTime
		entityType = e.EntityType

		e.lastServerX, e.lastServerY, e.lastServerZ = e.X, e.Y, e.Z
		e.lastServerUpdateTime = e.currentServerUpdateTime
		e.X, e.Y, e.Z = x, y, z
		e.currentServerUpdateTime = now
		e.Yaw, e.Pitch = yaw, pitch
		e.LastPositionUpdate = now

		callbackPos = &models.V3{X: x, Y: y, Z: z}
	}
	a.entitiesMu.Unlock()

	// All remaining work OUTSIDE the lock

	// Debug logging (no locks held)
	if reg := a.GetRegistry("minecraft:entity_type"); reg != nil && reg.IsReady() {
		if name, ok := reg.GetNameByID(entityType); ok && name == "minecraft:arrow" {
			a.logf("[onTeleportEntity] ARROW: entityID=%d, oldPos=(%.2f, %.2f, %.2f), newPos=(%.2f, %.2f, %.2f), yaw=%d, pitch=%d",
				entityID, oldX, oldY, oldZ, x, y, z, yaw, pitch)
		}
	}

	// Update active projectiles (separate lock, no entity lock held)
	a.activeProjectilesMu.Lock()
	if projInfo, exists := a.activeProjectiles[entityID]; exists {
		projInfo.lastServerPos = models.V3{X: oldServerX, Y: oldServerY, Z: oldServerZ}
		projInfo.lastServerTime = oldLastServerUpdateTime
		projInfo.currentServerPos = models.V3{X: x, Y: y, Z: z}
		projInfo.currentServerTime = now
	}
	a.activeProjectilesMu.Unlock()

	// Call position update callbacks (outside all locks)
	if callbackPos != nil {
		a.callEntityPositionCallbacks(entityID, callbackPos.X, callbackPos.Y, callbackPos.Z)
	}
	return nil
}

// onEntityVelocityUpdate handles velocity changes for entities in flight.
// For projectiles, velocity updates allow tracking movement when position packets have zero deltas.
func (a *agent) onEntityVelocityUpdate(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, velX, velY, velZ, err := a.versionHandler.Play().Entities().ParseEntityVelocityUpdate(p)
	if err != nil {
		return err
	}
	botEntityID := a.GetEntityID()
	if entityID == botEntityID {
		err = a.moveExec.SetVelocity(velX, velY, velZ)
		if err != nil {
			a.logf("[onEntityVelocityUpdate] Error setting bot velocity: %v", err)
		} else {
			a.logf("[onEntityVelocityUpdate] EntityID=%d velocity update applied to bot: (%.4f, %.4f, %.4f)", entityID, velX, velY, velZ)
		}
	}

	// Check if this entity is the mounted vehicle
	a.movementMu.RLock()
	moveExec := a.moveExec
	a.movementMu.RUnlock()
	if moveExec != nil {
		if isMountable, ok := moveExec.(interface{ GetMountedEntityID() int32 }); ok {
			if isMountable.GetMountedEntityID() == entityID {
				if setter, ok := moveExec.(interface {
					SetMountedVelocity(float64, float64, float64)
				}); ok {
					setter.SetMountedVelocity(velX, velY, velZ)
					a.logf("[onEntityVelocityUpdate] Mounted entity %d velocity synced: (%.4f, %.4f, %.4f)", entityID, velX, velY, velZ)
				}
			}
		}
	}

	a.updateTrackedEntityVelocity(entityID, velX, velY, velZ)
	return nil
}

// updateTrackedEntityVelocity updates entity velocity without holding the
// entity lock while acquiring the projectile lock. Keeping the two critical
// sections separate prevents a lock-order inversion with renderTick.
func (a *agent) updateTrackedEntityVelocity(entityID int32, velX, velY, velZ float64) {
	a.activeProjectilesMu.Lock()
	isProjectile := a.activeProjectiles[entityID] != nil
	a.activeProjectilesMu.Unlock()

	if isProjectile {
		a.logf("[onEntityVelocityUpdate] PROJECTILE: entityID=%d, velocity=(%.4f, %.4f, %.4f)",
			entityID, velX, velY, velZ)
	}

	a.entitiesMu.Lock()
	if e, ok := a.entities[entityID]; ok {
		e.VelX = velX
		e.VelY = velY
		e.VelZ = velZ
		e.LastMetadataUpdate = time.Now()
	}
	a.entitiesMu.Unlock()
}

// onDamageEvent handles ClientboundDamageEvent packets.
// When the agent is damaged, this calculates and applies knockback based on the damage source.
// Knockback direction is determined from either:
//  1. The tracked position of the attacking entity (sourceDirectID or sourceCauseID)
//  2. The explicit source position provided in the packet
//
// This complements onEntityVelocityUpdate which handles server-applied velocity (used for
// knockback enchantment levels > 0, explosions, etc.). The DamageEvent handler provides
// a fallback for cases where the server doesn't send a velocity packet (e.g. fist attacks
// with no knockback enchantment that still cause visual/physics knockback).
func (a *agent) onDamageEvent(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, sourceTypeID, sourceCauseID, sourceDirectID, sourceX, sourceY, sourceZ, hasSourcePosition, err :=
		a.versionHandler.Play().Entities().ParseDamageEvent(p)
	if err != nil {
		return err
	}

	// Only process knockback for the agent itself
	botEntityID := a.GetEntityID()
	if entityID != botEntityID {
		return nil
	}

	a.logf("[onDamageEvent] Agent damaged: sourceType=%d causedBy=%d directBy=%d hasPos=%v pos=(%.2f,%.2f,%.2f)",
		sourceTypeID, sourceCauseID, sourceDirectID, hasSourcePosition, sourceX, sourceY, sourceZ)

	// Determine the attacker position for knockback direction.
	// Priority: sourceDirectID entity position > sourceCauseID entity position > explicit source position.
	var attackerX, attackerZ float64
	var hasAttackerPos bool

	// Try the direct source entity first (e.g. the arrow or the player hitting us)
	if sourceDirectID >= 0 {
		a.entitiesMu.RLock()
		if attackerEntity, ok := a.entities[sourceDirectID]; ok {
			attackerX = attackerEntity.X
			attackerZ = attackerEntity.Z
			hasAttackerPos = true
		}
		a.entitiesMu.RUnlock()
	}

	// Fall back to the cause entity (e.g. the player who shot the arrow)
	if !hasAttackerPos && sourceCauseID >= 0 {
		a.entitiesMu.RLock()
		if causeEntity, ok := a.entities[sourceCauseID]; ok {
			attackerX = causeEntity.X
			attackerZ = causeEntity.Z
			hasAttackerPos = true
		}
		a.entitiesMu.RUnlock()
	}

	// Fall back to the explicit source position from the packet
	if !hasAttackerPos && hasSourcePosition {
		attackerX = sourceX
		attackerZ = sourceZ
		hasAttackerPos = true
	}

	if !hasAttackerPos {
		a.logf("[onDamageEvent] No attacker position available for knockback calculation")
		return nil
	}

	// Calculate knockback direction: attacker → agent (push away from attacker)
	agentPos, _, _, initialized := a.GetPosition()
	if !initialized {
		return nil
	}
	agentX, agentZ := agentPos.X, agentPos.Z

	dirX := agentX - attackerX
	dirZ := agentZ - attackerZ

	// Normalize the direction vector
	magnitude := math.Sqrt(dirX*dirX + dirZ*dirZ)
	if magnitude < 0.01 {
		// Attacker at same position — no meaningful knockback direction
		a.logf("[onDamageEvent] Attacker too close for directional knockback (dist=%.4f)", magnitude)
		return nil
	}
	dirX /= magnitude
	dirZ /= magnitude

	// Apply knockback velocity (vanilla: 0.4 horizontal, 0.4 vertical)
	knockbackX := dirX * physics.KnockbackHorizontalStrength
	knockbackZ := dirZ * physics.KnockbackHorizontalStrength
	knockbackY := physics.KnockbackVerticalStrength

	if err := a.moveExec.SetVelocity(knockbackX, knockbackY, knockbackZ); err != nil {
		a.logf("[onDamageEvent] Error applying knockback velocity: %v", err)
		return nil
	}

	a.logf("[onDamageEvent] Applied knockback: vel=(%.4f, %.4f, %.4f) dir=(%.2f, %.2f) from attacker at (%.2f, %.2f)",
		knockbackX, knockbackY, knockbackZ, dirX, dirZ, attackerX, attackerZ)

	return nil
}

// onExplosion handles ClientboundExplosion packets.
// Applies player knockback as an ADDITIVE velocity delta (see
// models.WorldHandler.ParseExplosion's doc comment) — mirrors vanilla's
// Entity.addVelocityInternal, not a SetVelocity-style replacement of
// existing motion. This is the only path that observes explosion-sourced
// player knockback: vanilla delivers it via a dedicated field on this
// packet (PlayerKnockback), not through the generic per-entity
// ClientboundEntityVelocity path onEntityVelocityUpdate handles (that one
// covers melee/enchantment knockback and projectile motion instead).
//
// Covers every effect/mechanic that triggers a knockback-only explosion —
// Wind Charged (PHASE_4_PLAN.md §4.12) needs no code of its own beyond
// this: it's entirely server-driven, gated on a status effect that only
// matters to the entity that died, not to the surviving player's client.
func (a *agent) onExplosion(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	hasKnockback, kbX, kbY, kbZ, err := a.versionHandler.Play().World().ParseExplosion(p)
	if err != nil {
		return err
	}
	if !hasKnockback {
		return nil
	}

	if err := applyExplosionKnockback(a.logger, a.moveExec, kbX, kbY, kbZ); err != nil {
		return err
	}

	a.checkLedgeDangerAfterKnockback(kbX, kbZ)
	return nil
}

// ledgeDangerLookahead is how far along a knockback's own horizontal
// direction checkLedgeDangerAfterKnockback looks for a dangerous/lethal
// drop before triggering a ledge-recovery retreat - matched to roughly
// how far an explosion-strength knockback actually carries a player over
// the several ticks a real push plays out across (physics.
// KnockbackHorizontalStrength's own magnitude plus residual drift), not a
// full physics simulation of the resulting trajectory. Docs/plans/
// 28-trial-chamber-readiness.md (local to mc-rsi-trainer, untracked) gap
// 2's own "Resolved design" - a Breeze's wind-charge attack resolves as
// exactly this kind of explosion knockback, confirmed against decompiled
// source there.
const ledgeDangerLookahead = 3.0

// defaultLedgeDangerHealth is the health checkLedgeDangerAfterKnockback
// assumes when Health() hasn't synced yet (known=false) - full vanilla
// health, the same "don't treat an unknown state as already-critical"
// reasoning as using a fixed default elsewhere in this codebase, so a
// momentarily-unsynced health reading doesn't itself manufacture a false
// "lethal fall" classification.
const defaultLedgeDangerHealth = 20.0

// ledgeRecoveryExecutor is the optional capability
// checkLedgeDangerAfterKnockback uses, if the configured movement
// executor has it - movement.PhysicsMovementExecutor is the only real
// implementation. Type-asserted rather than added to
// models.MovementExecutor itself, same reasoning as WalkabilityAgent/
// ToolSeedAgent elsewhere in this codebase (rlenv/walkability.go,
// rlenv/seed.go): not every MovementExecutor needs this, and growing the
// required interface would force every test fake in this codebase to
// grow a new no-op method for a safety net most of them have no reason
// to exercise.
type ledgeRecoveryExecutor interface {
	TriggerLedgeRecovery(awayX, awayZ float64)
}

// checkLedgeDangerAfterKnockback runs once applyExplosionKnockback has
// already applied a real (server-dictated) knockback velocity unchanged -
// this never modifies or suppresses that velocity, only reacts to it.
// Projects ledgeDangerLookahead blocks along the knockback's own
// horizontal direction, and if physics.PredictFallDistance/GetDropSafety
// classify what's actually there as DropDangerous or DropLethal, calls
// TriggerLedgeRecovery with the opposite (away-from-the-drop) direction -
// see that method's own doc comment for what happens next. A purely
// vertical knockback (no horizontal component) or missing world/shape
// access is a silent no-op: there is nothing to walk into, or nothing to
// check with.
func (a *agent) checkLedgeDangerAfterKnockback(kbX, kbZ float64) {
	horizontalMag := math.Hypot(kbX, kbZ)
	if horizontalMag < 0.01 {
		return
	}
	pos, ok := a.GetPositionSimple()
	if !ok {
		return
	}
	world := a.GetWorld()
	shapeMgr := a.BlockShapeManager()
	if world == nil || shapeMgr == nil {
		return
	}

	dirX, dirZ := kbX/horizontalMag, kbZ/horizontalMag
	lookaheadStart := models.V3{X: pos.X + dirX*ledgeDangerLookahead, Y: pos.Y, Z: pos.Z + dirZ*ledgeDangerLookahead}
	fallDistance, landingY := physics.PredictFallDistance(lookaheadStart, world, shapeMgr)
	if fallDistance <= 0 {
		return
	}
	landingPos := models.V3{X: lookaheadStart.X, Y: landingY, Z: lookaheadStart.Z}

	health, _, _, healthKnown := a.Health()
	healthForCheck := float64(defaultLedgeDangerHealth)
	if healthKnown {
		healthForCheck = float64(health)
	}

	switch physics.GetDropSafety(lookaheadStart, landingPos, healthForCheck, world, shapeMgr) {
	case physics.DropDangerous, physics.DropLethal:
	default:
		return
	}

	recoveryExec, ok := a.moveExec.(ledgeRecoveryExecutor)
	if !ok {
		return
	}
	recoveryExec.TriggerLedgeRecovery(-dirX, -dirZ)
	a.logf("[onExplosion] Dangerous knockback detected toward (%.1f, %.1f, %.1f) (fall %.1f blocks) - triggering ledge recovery",
		landingPos.X, landingPos.Y, landingPos.Z, fallDistance)
}

// applyExplosionKnockback adds an explosion's knockback delta onto the
// executor's current velocity, mirroring vanilla's Entity.addVelocityInternal
// (an addition, not a SetVelocity-style replacement of existing motion).
// Split out from onExplosion so the additive-velocity behavior can be
// tested directly, without needing a real (and, for this packet, fairly
// elaborate — Particle/ItemSoundHolder trailing fields) wire-format packet.
func applyExplosionKnockback(logger *slog.Logger, moveExec models.MovementExecutor, kbX, kbY, kbZ float64) error {
	logger = safeLogger(logger)
	if moveExec == nil {
		return nil
	}

	curX, curY, curZ := moveExec.GetVelocity()
	newX, newY, newZ := curX+kbX, curY+kbY, curZ+kbZ

	if err := moveExec.SetVelocity(newX, newY, newZ); err != nil {
		logger.Warn("error applying explosion knockback", "error", err)
		return nil
	}

	logger.Info(fmt.Sprintf("[onExplosion] Applied explosion knockback delta=(%.4f, %.4f, %.4f) -> velocity=(%.4f, %.4f, %.4f)",
		kbX, kbY, kbZ, newX, newY, newZ))

	return nil
}

// onRemoveEntities marks entities as softly removed, allowing grace period before purge.
// Also fires projectile hit callbacks if a tracked projectile was removed.
func (a *agent) onRemoveEntities(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityIDs, err := a.versionHandler.Play().Entities().ParseRemoveEntities(p)
	if err != nil {
		return err
	}

	now := time.Now()
	a.entitiesMu.Lock()
	for _, id := range entityIDs {
		if e, ok := a.entities[id]; ok {
			e.Removed = true
			e.RemovedAt = now
		}
	}
	a.entitiesMu.Unlock()

	// If the removed entity is the vehicle we are currently riding, trigger a
	// clean dismount. This mirrors the vanilla client's removedPlayerVehicleId
	// mechanism: the server may remove the vehicle entity and follow up with a
	// SetPassengers or teleport. Without this, the agent stays mounted
	// indefinitely on a vehicle that no longer exists.
	currentMount := a.getMountedEntityID()
	for _, id := range entityIDs {
		if id == currentMount {
			a.logf("[onRemoveEntities] Mounted vehicle %d was removed; triggering clean dismount", id)
			a.setMountedEntity(-1, -1)
			a.movementMu.RLock()
			moveExec := a.moveExec
			a.movementMu.RUnlock()
			if moveExec != nil {
				if err := moveExec.SetDismounted(); err != nil {
					a.logf("[onRemoveEntities] Error clearing mounted state: %v", err)
				}
			}
			break
		}
	}

	// Check if any removed entities are tracked projectiles and fire callbacks
	a.activeProjectilesMu.Lock()
	for _, id := range entityIDs {
		if projInfo, exists := a.activeProjectiles[id]; exists && len(projInfo.callbacks) > 0 && !projInfo.callbacksFired {
			// Determine hit type based on projectile type and state
			hitType := models.ProjectileHitUnknown
			if projInfo.projectileType.IsPersistent() {
				// For persistent projectiles (arrows, tridents), check isInGround flag
				if projInfo.isInGround {
					// Arrow is stuck in block
					// If shake > 0, this is a pickup (arrow hasn't stopped shaking yet)
					// If shake == 0, arrow has finished shaking and despawned
					if projInfo.shake > 0 {
						// Arrow is being picked up while still in block
						hitType = models.ProjectileHitBlock
						a.logf("[onRemoveEntities] Arrow removal with shake=%d indicates PICKUP (not despawn)", projInfo.shake)
					} else {
						// Arrow has stopped shaking and is being despawned due to timeout
						hitType = models.ProjectileHitBlock
						a.logf("[onRemoveEntities] Arrow removal with shake=0 after IN_GROUND indicates DESPAWN/TIMEOUT")
					}
				} else {
					hitType = models.ProjectileHitEntity
				}
			}
			// For non-persistent projectiles (snowball, egg, ender pearl, potion):
			// We can't distinguish block vs entity hits, so use ProjectileHitUnknown

			// Get projectile position: use different strategies depending on what data we have
			var pos models.V3
			var positionSource string

			a.entitiesMu.RLock()
			e, entityExists := a.entities[id]
			a.entitiesMu.RUnlock()

			// Prefer most recent server position data if available
			if !projInfo.currentServerTime.IsZero() {
				// We have received position updates from the server
				pos = projInfo.currentServerPos
				positionSource = "latest server position"

				// For non-persistent projectiles (wind charges, snowballs, etc.), the server doesn't send
				// a position update at the exact impact point - it just removes the entity.
				// We need to estimate how far the projectile traveled from the last server position to impact.
				if !projInfo.projectileType.IsPersistent() {
					timeSinceLastPos := now.Sub(projInfo.currentServerTime).Seconds()
					if timeSinceLastPos > 0 {
						// Use physics simulation to estimate position at impact time
						estimatedPos := a.InterpolateProjectilePosition(projInfo, now.Sub(projInfo.spawnTime).Seconds())
						positionSource = fmt.Sprintf("server position + velocity estimate (%.3fs after last update)", timeSinceLastPos)
						a.logf("[onRemoveEntities] Projectile entityID=%d type=%s non-persistent: server pos=(%.2f,%.2f,%.2f) @ %.3fs ago, estimated impact pos=(%.2f,%.2f,%.2f)",
							id, projInfo.projectileType, projInfo.currentServerPos.X, projInfo.currentServerPos.Y, projInfo.currentServerPos.Z,
							timeSinceLastPos, estimatedPos.X, estimatedPos.Y, estimatedPos.Z)
						pos = estimatedPos
					}
				}
				a.logf("[onRemoveEntities] Projectile entityID=%d type=%s using %s: (%.2f, %.2f, %.2f) (spawn was %.2f,%.2f,%.2f)", id, projInfo.projectileType, positionSource, pos.X, pos.Y, pos.Z, projInfo.spawnPos.X, projInfo.spawnPos.Y, projInfo.spawnPos.Z)
			} else if projInfo.interpolatedPos != (models.V3{}) {
				// Use render loop's interpolated position if available
				pos = projInfo.interpolatedPos
				positionSource = "render loop interpolated"
				a.logf("[onRemoveEntities] Projectile entityID=%d type=%s using %s: (%.2f, %.2f, %.2f) (spawn was %.2f,%.2f,%.2f)", id, projInfo.projectileType, positionSource, pos.X, pos.Y, pos.Z, projInfo.spawnPos.X, projInfo.spawnPos.Y, projInfo.spawnPos.Z)
				// Calculate time in flight
				flightTime := now.Sub(projInfo.spawnTime).Seconds()
				if flightTime > 0 {
					// Use discrete physics simulation to estimate final position
					pos = a.InterpolateProjectilePosition(projInfo, flightTime)
					positionSource = fmt.Sprintf("velocity-based estimation (%.3fs flight)", flightTime)
					a.logf("[onRemoveEntities] Projectile entityID=%d type=%s using %s: (%.2f, %.2f, %.2f)", id, projInfo.projectileType, positionSource, pos.X, pos.Y, pos.Z)
				} else {
					// Very short flight time, use spawn position
					pos = projInfo.spawnPos
					positionSource = "spawn position (very short flight)"
					a.logf("[onRemoveEntities] Projectile entityID=%d type=%s using %s: (%.2f, %.2f, %.2f)", id, projInfo.projectileType, positionSource, pos.X, pos.Y, pos.Z)
				}
			} else if projInfo.lastServerTime.IsZero() && entityExists {
				// Persistent projectile or entity exists but no position data, use entity position
				pos = models.V3{X: e.X, Y: e.Y, Z: e.Z}
				positionSource = "last tracked entity position"
				a.logf("[onRemoveEntities] Projectile entityID=%d type=%s using %s: (%.2f, %.2f, %.2f) (spawn was %.2f,%.2f,%.2f)", id, projInfo.projectileType, positionSource, pos.X, pos.Y, pos.Z, projInfo.spawnPos.X, projInfo.spawnPos.Y, projInfo.spawnPos.Z)
			} else {
				positionSource = "interpolated position (fallback)"
				a.logf("[onRemoveEntities] Projectile entityID=%d type=%s using %s: (%.2f, %.2f, %.2f)", id, projInfo.projectileType, positionSource, pos.X, pos.Y, pos.Z)
			}

			// Determine hit result type
			hitResult := models.ProjectileResultBlock
			hitEntityID := int32(-1)
			if hitType == models.ProjectileHitEntity {
				hitResult = models.ProjectileResultEntity
				// Try to infer which entity was hit by finding nearest entity to projectile's last position
				// Only consider entities that are close enough to have been hit
				const hitDetectionRadius = 2.0 // Entities within 2 blocks of projectile position
				nearestEntityID := int32(-1)
				nearestDistance := hitDetectionRadius

				a.entitiesMu.RLock()
				for eid, entity := range a.entities {
					// Skip if it's the projectile itself or if removed
					if eid == id || entity.Removed {
						continue
					}
					// Calculate distance from projectile position to entity
					dx := pos.X - entity.X
					dy := pos.Y - entity.Y
					dz := pos.Z - entity.Z
					dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
					if dist < nearestDistance {
						nearestDistance = dist
						nearestEntityID = eid
					}
				}
				a.entitiesMu.RUnlock()

				if nearestEntityID >= 0 {
					hitEntityID = nearestEntityID
					a.logf("[onRemoveEntities] Inferred hit entity: entityID=%d at distance %.2f blocks from projectile position", nearestEntityID, nearestDistance)
				} else {
					a.logf("[onRemoveEntities] Entity hit but no nearby entities found to infer target (within %.1f blocks)", hitDetectionRadius)
				}
			}

			// Compute hit validation fields
			var hitDistance float64
			var trajectoryHit, isValidHit bool

			if projInfo.hasTarget {
				hitDistance = pos.DistanceTo(projInfo.targetPos)
				radius := projInfo.projectileType.HitAcceptanceRadius()
				isDirectHit := hitDistance <= radius

				if !isDirectHit {
					var checkTraj []models.TrajectoryPoint
					if len(projInfo.positionHistory) >= 2 {
						// Use server-confirmed positions for persistent projectiles
						for _, p := range projInfo.positionHistory {
							checkTraj = append(checkTraj, models.TrajectoryPoint{Pos: p})
						}
					} else if !projInfo.spawnTime.IsZero() {
						// Simulate from spawn data for non-persistent projectiles
						flightTicks := int(now.Sub(projInfo.spawnTime).Seconds() * 20)
						if flightTicks > 0 {
							checkTraj = physics.SimulateProjectileTrajectory(
								projInfo.projectileType, projInfo.spawnPos, projInfo.spawnVelocity, flightTicks)
						}
					}
					if len(checkTraj) > 0 {
						trajectoryHit = physics.TrajectoryPassesThroughRadius(checkTraj, projInfo.targetPos, radius)
					}
				}

				isValidHit = isDirectHit || trajectoryHit
				a.logf("[onRemoveEntities] Hit validation: type=%s, hitDist=%.2f, radius=%.2f, "+
					"directHit=%v, trajHit=%v, isValidHit=%v",
					projInfo.projectileType, hitDistance, radius, isDirectHit, trajectoryHit, isValidHit)
			}

			// Fire all callbacks
			evt := models.ProjectileHitEvent{
				ProjectileEntityID: id,
				HitType:            hitType,
				ProjectileType:     projInfo.projectileType,
				Position:           pos,
				FiredAt:            projInfo.firedAt,
				HitAt:              now,
				HitResult:          hitResult,
				HitEntityID:        hitEntityID,
				TargetPos:          projInfo.targetPos,
				TargetSet:          projInfo.hasTarget,
				HitDistance:        hitDistance,
				TrajectoryHit:      trajectoryHit,
				IsValidHit:         isValidHit,
			}
			for _, cb := range projInfo.callbacks {
				go cb(evt) // Fire asynchronously to not block handler
			}

			a.logf("[onRemoveEntities] Fired projectile hit callbacks: type=%s, hitType=%v, hitResult=%s, count=%d, pos=(%.2f, %.2f, %.2f). Entity tracked pos: X=%.2f, Y=%.2f, Z=%.2f",
				projInfo.projectileType, hitType, hitResult, len(projInfo.callbacks), pos.X, pos.Y, pos.Z, pos.X, pos.Y, pos.Z)

			// Visualize actual entity trajectory
			// For persistent projectiles (arrows, tridents), use recorded server positions
			if len(projInfo.positionHistory) > 0 {
				history := make([]models.V3, len(projInfo.positionHistory))
				copy(history, projInfo.positionHistory)
				go a.visualizeActualEntityTrajectory(projInfo.projectileType, history)
			} else if !projInfo.projectileType.IsPersistent() && !projInfo.spawnTime.IsZero() {
				// For non-persistent projectiles (wind charges, snowballs, eggs, etc.),
				// simulate trajectory from actual spawn velocity
				flightTicks := int(now.Sub(projInfo.spawnTime).Seconds() * 20)
				if flightTicks > 0 {
					simPositions := physics.SimulateProjectileTrajectory(
						projInfo.projectileType, projInfo.spawnPos, projInfo.spawnVelocity, flightTicks)
					positions := make([]models.V3, len(simPositions))
					for i, pt := range simPositions {
						positions[i] = pt.Pos
					}
					go a.visualizeActualEntityTrajectory(projInfo.projectileType, positions)
				}
			}

			// Remove from active tracking
			delete(a.activeProjectiles, id)
		}
	}
	a.activeProjectilesMu.Unlock()

	// Clean up entity registry
	if a.entityRegistry != nil {
		a.entityRegistry.RemoveEntities(entityIDs)
		a.logf("[onRemoveEntities] Cleaned up %d entities from metadata handler registry: %v", len(entityIDs), entityIDs)
	}

	return nil
}

// onSetEntityMetadata updates entity health and other metadata.
// For arrows, detects block hits via isInGround flag and can fire callbacks early.
func (a *agent) onSetEntityMetadata(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, entries, err := a.versionHandler.Play().Entities().ParseSetEntityMetadata(p)
	if err != nil {
		a.logf("[Agent %s][onSetEntityMetadata] entityID=%d", a.cfg.Name, entityID)
		return err
	}

	a.activeProjectilesMu.Lock()
	projInfo, projectileTracked := a.activeProjectiles[entityID]
	a.activeProjectilesMu.Unlock()
	if projectileTracked {

		a.logf("[Agent %s][onSetEntityMetadata] %s entityID=%d %s)", a.cfg.Name, projInfo.projectileType.String(), entityID, spew.Sdump(projInfo))
	}

	// Process metadata through the handler system if available
	var metadataResults []models.MetadataProcessResult
	if a.metadataHandler != nil {
		for _, entry := range entries {
			// Process each metadata entry through the handler
			result, err := a.metadataHandler.HandleMetadata(entityID, entry)
			if err != nil {
				a.logf("[Agent %s][onSetEntityMetadata] Warning: failed to process metadata for entity %d: %v", a.cfg.Name, entityID, err)
				continue
			}
			metadataResults = append(metadataResults, result)
		}
	}

	// Extract metadata we care about
	health := float32(-1.0)    // -1 indicates not set
	maxHealth := float32(20.0) // Default max health
	isInGround := false        // Arrow projectile state
	var velocity *[3]float64   // Entity velocity from metadata
	shake := int8(0)           // Shake animation counter
	criticalHit := false       // Critical hit flag
	pierceLevel := int8(0)     // Piercing level
	potionColor := int32(-1)   // Potion color := no potion)
	hasPose := false           // Whether any result included a Pose entry
	poseOrdinal := int32(0)    // EntityPose wire varint
	poseName := ""             // Lowercased enum name (or "unknown_<n>")
	itemID := int32(0)
	itemCount := int32(0)
	hasItem := false

	for _, result := range metadataResults {
		// Apply health from metadata result
		if result.HasHealth {
			health = result.Health
			maxHealth = result.MaxHealth
		}
		// Apply isInGround from metadata result
		if result.IsInGround {
			isInGround = true
		}
		// Apply velocity from metadata result
		if result.HasVelocity && result.Velocity != nil {
			velocity = result.Velocity
		}
		// Apply projectile-specific metadata
		if result.HasShake {
			shake = result.Shake
		}
		if result.HasCritical {
			criticalHit = result.CriticalHit
		}
		if result.HasPierce {
			pierceLevel = result.PierceLevel
		}
		if result.HasColor {
			potionColor = result.PotionColor
		}
		if result.HasPose {
			hasPose = true
			poseOrdinal = result.Pose
			poseName = result.PoseName
		}
		if result.HasItem {
			itemID = result.ItemID
			itemCount = result.ItemCount
			hasItem = true
		}
	}

	// Air supply (key 8) is captured separately for the bot's own entity, the
	// same way onEntityEffect caches ownEffects - the bot's own entity is
	// never present in a.entities (no AddEntity spawn packet for ourselves).
	if entityID == a.GetEntityID() {
		for _, entry := range entries {
			if int(entry.Key) != int(models.EntityMetadataKeyAirSupply) {
				continue
			}
			if airVal, ok := entry.Value.(int32); ok {
				a.ownAirSupplyMu.Lock()
				a.ownAirSupply = airVal
				a.hasOwnAirSupply = true
				a.ownAirSupplyMu.Unlock()
			}
		}
	}

	a.entitiesMu.Lock()
	if e, ok := a.entities[entityID]; ok {
		// Only update if health was actually provided in metadata
		if health >= 0 {
			a.logf("[Agent %s] [ParseSetEntityMetadata] Entity %d health updated: %.1f / %.1f", a.cfg.Name, entityID, health, maxHealth)
			e.Health = health
		}
		e.MaxHealth = maxHealth
		// Apply velocity from metadata if present
		if velocity != nil {
			e.VelX = velocity[0]
			e.VelY = velocity[1]
			e.VelZ = velocity[2]
			a.logf("[Agent %s] [ParseSetEntityMetadata] Entity %d velocity updated: (%.4f, %.4f, %.4f)", a.cfg.Name, entityID, velocity[0], velocity[1], velocity[2])
		}
		// Store projectile-specific metadata
		e.shake = shake
		e.criticalHit = criticalHit
		e.pierceLevel = pierceLevel
		e.potionColor = potionColor

		// Persist pose if this update included a Pose entry. We keep both the
		// raw wire ordinal and the resolved name so consumers (e.g. the
		// mounted-camel logic) can match without re-looking up the registry.
		if hasPose {
			e.Pose = poseOrdinal
			e.PoseName = poseName
			e.HasPose = true
		}
		if hasItem {
			e.ItemID = itemID
			e.ItemCount = itemCount
			e.HasItem = true
		}

		// Handle boat-specific metadata
		// Check if this is a boat entity type and update paddle/variant metadata
		for _, entry := range entries {
			switch int(entry.Key) {
			case int(models.EntityMetadataKeyBoatVariant):
				// HandlerInteger entries decode to *pk.VarInt, not a bare
				// int32 - see models.BasicMetadataProcessor's own
				// HandlerInteger case for the authoritative pattern; the
				// direct .(int32) form here never matched (see
				// docs/bugs/metadata-key-type-assertions-never-match.md,
				// mc-rsi-trainer, untracked).
				if variantVal, ok := entry.Value.(*pk.VarInt); ok && variantVal != nil {
					e.BoatVariant = models.BoatVariant(*variantVal)
				}
			case int(models.EntityMetadataKeyBoatPaddleLeft):
				// HandlerBoolean entries decode to *pk.Boolean, not a bare
				// bool - the direct .(bool) form here never matched (same
				// bug as BoatVariant above).
				if paddleVal, ok := entry.Value.(*pk.Boolean); ok && paddleVal != nil {
					e.BoatPaddleLeft = bool(*paddleVal)
				}
			case int(models.EntityMetadataKeyBoatPaddleRight):
				if paddleVal, ok := entry.Value.(*pk.Boolean); ok && paddleVal != nil {
					e.BoatPaddleRight = bool(*paddleVal)
				}
			case int(models.EntityMetadataKeyPassiveChild):
				// Key 16 means different things on different entity-type
				// branches (same numeric-collision pattern as
				// EntityMetadataKeyFireworkShooterEntityID/
				// EntityMetadataKeyHealth, both 9), so both of its known
				// meanings share this one case, gated on entity type:
				// CHILD on every PassiveEntity-chain mount (only captured
				// for happy ghasts right now, needed for the
				// standable-surface isBaby() gate), or Warden's own
				// CLIENT_ANGER_LEVEL (models.EntityMetadataKeyWardenAnger,
				// same constant value 16 — a different hierarchy branch
				// entirely; see that constant's own doc comment, Phase B2
				// of docs/plans/27-stealth-avoidance-task-kind.md, local
				// to mc-rsi-trainer and untracked). Neither branch matching
				// means this entity type registers something else (or
				// nothing derived yet) at this index — left unread, same
				// as every other gated case here.
				switch {
				case a.IsMountedEntityHappyGhast(e.EntityType):
					// HandlerBoolean entries decode to *pk.Boolean, not a
					// bare bool - the direct .(bool) form here never
					// matched (see
					// docs/bugs/metadata-key-type-assertions-never-match.md,
					// mc-rsi-trainer, untracked; same bug the Warden case
					// below had for its own HandlerInteger entries).
					if babyVal, ok := entry.Value.(*pk.Boolean); ok && babyVal != nil {
						e.IsBaby = bool(*babyVal)
						e.HasIsBaby = true
						a.logf("[onSetEntityMetadata] Entity %d happy ghast is_baby=%v", entityID, e.IsBaby)
					}
				case a.isWardenEntityType(e.EntityType):
					// HandlerInteger entries decode to *pk.VarInt, not a
					// bare int32 - see models.BasicMetadataProcessor's own
					// HandlerInteger case (models/metadata_handler.go) for
					// the authoritative pattern; a direct .(int32)
					// assertion here never matches (confirmed live: a real
					// combat-provoked Warden reached NBT anger=149 while
					// this case's old .(int32) form left HasWardenAnger
					// false the entire time).
					if angerVal, ok := entry.Value.(*pk.VarInt); ok && angerVal != nil {
						e.WardenAnger = int32(*angerVal)
						e.HasWardenAnger = true
						a.logf("[onSetEntityMetadata] Entity %d warden anger=%d", entityID, e.WardenAnger)
					}
				}
			case int(models.EntityMetadataKeyHappyGhastStayingStill):
				// Key 18 is only HappyGhastEntity's STAYING_STILL flag on
				// that entity type; other entity types register a different
				// (or no) field at this index, so it has to be gated the
				// same way HORSE_FLAGS is.
				if !a.IsMountedEntityHappyGhast(e.EntityType) {
					continue
				}
				// HandlerBoolean entries decode to *pk.Boolean, not a bare
				// bool - the direct .(bool) form here never matched (see
				// docs/bugs/metadata-key-type-assertions-never-match.md,
				// mc-rsi-trainer, untracked).
				if stillVal, ok := entry.Value.(*pk.Boolean); ok && stillVal != nil {
					e.HappyGhastStayingStill = bool(*stillVal)
					e.HasHappyGhastStayingStill = true
					a.logf("[onSetEntityMetadata] Entity %d happy ghast staying_still=%v", entityID, e.HappyGhastStayingStill)
				}
			case int(models.EntityMetadataKeyHorseFlags):
				// Key 17 is only the horse flags byte on AbstractHorseEntity
				// subclasses; on a player it is the score VarInt, so the entity
				// type has to gate this or we would misread unrelated entities.
				if !a.isSaddleableMountType(e.EntityType) {
					continue
				}
				if flagsVal, ok := entry.Value.(*pk.Byte); ok && flagsVal != nil {
					e.HorseFlags = uint8(*flagsVal)
					e.HasHorseFlags = true
					a.logf("[onSetEntityMetadata] Entity %d horse flags=0x%02X (saddled=%v tamed=%v)",
						entityID, e.HorseFlags,
						models.HorseFlagSaddled.IsSet(e.HorseFlags),
						models.HorseFlagTamed.IsSet(e.HorseFlags))
				}
			case int(models.EntityMetadataKeyAirSupply):
				// Key 8 is AIR on every LivingEntity - ticks of air remaining
				// while submerged. See docs/plans/WATER_TRAVERSAL_PATHFINDING_PLAN.md's
				// Item 6: exposed for the pathfinder/movement layer to avoid
				// planning/executing a swim route that would drown the bot.
				if airVal, ok := entry.Value.(int32); ok {
					e.AirSupply = airVal
					e.HasAirSupply = true
				}
			case int(models.EntityMetadataKeyFireworkShooterEntityID):
				// Key 9 is only FireworkRocketEntity's SHOOTER_ENTITY_ID on
				// that entity type; on a living entity it's health, so the
				// entity type has to gate this or we would misread health as
				// a shooter reference (and vice versa).
				if !a.isFireworkRocketEntityType(e.EntityType) {
					continue
				}
				if shooterVal, ok := entry.Value.(*pk.VarInt); ok && shooterVal != nil {
					// HandlerOptionalInt wire convention: 0=absent, N=value-1.
					if *shooterVal == 0 {
						e.HasFireworkShooterEntityID = false
					} else {
						e.FireworkShooterEntityID = int32(*shooterVal) - 1
						e.HasFireworkShooterEntityID = true
						a.logf("[onSetEntityMetadata] Entity %d (firework_rocket) shooter=%d",
							entityID, e.FireworkShooterEntityID)
					}
				}
			}
		}

		// Update last metadata update timestamp
		e.LastMetadataUpdate = time.Now()
	}
	a.entitiesMu.Unlock()

	// If this entity is the bot's mount and the executor cares about vehicle
	// pose changes (e.g. camel sit/stand), forward the update. The interface
	// assertion keeps this loose so non-physics executors silently skip.
	if hasPose && entityID == a.getMountedEntityID() && a.moveExec != nil {
		if notifier, ok := a.moveExec.(interface {
			NotifyVehiclePose(entityID int32, poseName string, ordinal int32)
		}); ok {
			notifier.NotifyVehiclePose(entityID, poseName, poseOrdinal)
		}
	}

	// Track isInGround state for arrows (used to distinguish block vs entity hits)
	a.activeProjectilesMu.Lock()
	if projInfo, exists := a.activeProjectiles[entityID]; exists && projInfo.projectileType.IsPersistent() {
		prevInGround := projInfo.isInGround
		projInfo.isInGround = isInGround
		// Store projectile-specific metadata in active projectiles
		projInfo.shake = shake
		projInfo.criticalHit = criticalHit
		projInfo.pierceLevel = pierceLevel
		projInfo.potionColor = potionColor
		a.logf("[Agent %s][onSetEntityMetadata] %s entityID=%d isInGround=%v (was %v), shake=%d, critical=%v, pierce=%d, color=%d", a.cfg.Name, projInfo.projectileType.String(), entityID, isInGround, prevInGround, shake, criticalHit, pierceLevel, potionColor)

		// If arrow just hit a block (isInGround transitioned from false to true), queue callback for server-authoritative position
		if isInGround && !prevInGround && !projInfo.callbacksFired && len(projInfo.callbacks) > 0 {
			// For persistent projectiles, queue callback instead of firing immediately with stale client prediction
			if projInfo.projectileType.IsPersistent() {
				// If server has already sent a position update, fire immediately with authoritative position
				if !projInfo.currentServerTime.IsZero() {
					pos := projInfo.currentServerPos
					flightTime := time.Since(projInfo.spawnTime).Seconds()
					a.logf("[onSetEntityMetadata] Block hit: firing immediately with server position. entityID=%d, flightTime=%.3fs, serverPos=(%.2f,%.2f,%.2f)",
						entityID, flightTime, pos.X, pos.Y, pos.Z)

					evt := models.ProjectileHitEvent{
						ProjectileEntityID: entityID,
						HitType:            models.ProjectileHitBlock,
						ProjectileType:     projInfo.projectileType,
						Position:           pos,
						FiredAt:            projInfo.firedAt,
						HitAt:              time.Now(),
						HitResult:          models.ProjectileResultBlock,
						HitEntityID:        -1,
					}
					for _, cb := range projInfo.callbacks {
						go cb(evt) // Fire asynchronously
					}
					projInfo.callbacksFired = true
				} else {
					// No server position yet — queue and wait for onSyncEntityPosition
					projInfo.pendingCallbackFire = true
					projInfo.pendingHitType = models.ProjectileHitBlock
					projInfo.pendingHitPos = projInfo.interpolatedPos // fallback if server never responds
					projInfo.collisionDetectTime = time.Now()
					a.logf("[onSetEntityMetadata] Block hit: QUEUED callback (waiting for server position). entityID=%d, clientPos=(%.2f,%.2f,%.2f)",
						entityID, projInfo.interpolatedPos.X, projInfo.interpolatedPos.Y, projInfo.interpolatedPos.Z)
				}
			} else {
				// Non-persistent projectiles: fire immediately with client prediction (no server position available)
				pos := projInfo.interpolatedPos
				flightTime := time.Since(projInfo.spawnTime).Seconds()
				a.logf("[onSetEntityMetadata] Block hit (non-persistent): firing immediately. entityID=%d, flightTime=%.3fs, pos=(%.2f,%.2f,%.2f)",
					entityID, flightTime, pos.X, pos.Y, pos.Z)

				evt := models.ProjectileHitEvent{
					ProjectileEntityID: entityID,
					HitType:            models.ProjectileHitBlock,
					ProjectileType:     projInfo.projectileType,
					Position:           pos,
					FiredAt:            projInfo.firedAt,
					HitAt:              time.Now(),
					HitResult:          models.ProjectileResultBlock,
					HitEntityID:        -1,
				}
				for _, cb := range projInfo.callbacks {
					go cb(evt) // Fire asynchronously
				}
				projInfo.callbacksFired = true
			}
		}
	}
	a.activeProjectilesMu.Unlock()

	return nil
}

// onEntityStatus handles entity status effects and animations.
// For arrows, detects potion effect expiration.
func (a *agent) onEntityStatus(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, eventID, err := a.versionHandler.Play().Entities().ParseEntityEvent(p)
	if err != nil {
		return err
	}

	// Check for potion effect expiration (status byte = 0)
	if eventID == 0 {
		a.activeProjectilesMu.Lock()
		if projInfo, exists := a.activeProjectiles[entityID]; exists {
			a.logf("[onEntityStatus] Potion effect expiration for %s entityID=%d", projInfo.projectileType.String(), entityID)
		}
		a.activeProjectilesMu.Unlock()
	}

	// Log entity status for debugging
	a.logf("[onEntityStatus] Entity %d status event: %d", entityID, eventID)
	return nil
}

// onGameEvent handles game events like projectile impacts.
func (a *agent) onGameEvent(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	eventType, x, y, z, value, err := a.versionHandler.Play().ParseGameEvent(p)
	if err != nil {
		return err
	}

	// Log game event for debugging
	a.logf("[onGameEvent] Event type: %d, Position: (%.2f, %.2f, %.2f), Value: %.1f", eventType, x, y, z, value)

	// GAME_MODE_CHANGED (game event reason 3, per decompiled
	// GameStateChangeS2CPacket.java) - fired whenever the local player's
	// own game mode changes mid-session (e.g. an op running /gamemode).
	// The prior version of this check mislabeled reason 3 as
	// "PROJECTILE_LAND", which isn't a real vanilla GameEvent reason at
	// all; it was dead/log-only code with no other logic depending on it.
	const gameEventGameModeChanged = 3
	if eventType == gameEventGameModeChanged {
		gameMode := models.GameMode(int32(value))
		a.logf("[onGameEvent] Game mode changed to %s", gameMode)
		a.setGameMode(gameMode)
	}

	// LEVEL_CHUNKS_LOAD_START (game event reason 13) - sent shortly after a
	// ClientboundRespawn to tell the client the dimension transfer is a
	// clean reset and new terrain is about to stream in. onRespawn already
	// pauses outbound position updates (NotifyDead) the moment the Respawn
	// itself arrives, and onClientboundPosition already resumes them
	// (NotifyRespawned) on the teleport that always follows, so this event
	// carries no additional action for a bot with no renderer to hold off —
	// it's handled here only to keep the signal visible/logged rather than
	// silently ignored, and to pause defensively (idempotent — safe even if
	// already paused) in case some server implementation ever sends it
	// without a preceding Respawn.
	const gameEventStartWaitingForChunks = 13
	if eventType == gameEventStartWaitingForChunks {
		a.logf("[onGameEvent] Level chunks load start (dimension transfer in progress)")
		a.movementMu.RLock()
		moveExec := a.moveExec
		a.movementMu.RUnlock()
		if notifier, ok := moveExec.(interface{ NotifyDead() }); ok {
			notifier.NotifyDead()
		}
	}

	// WIN_GAME (game event reason 4) - sent when the local player touches
	// the End's exit portal after killing the Ender Dragon. The server does
	// NOT respawn the player on its own: the *client* is responsible for
	// sending ServerboundClientCommand(PERFORM_RESPAWN) - the exact same
	// packet models.Respawner.Respawn() already sends for death - once it's
	// done with the credits screen (or immediately, if value==0, meaning
	// this player has already seen them on a prior dragon kill/portal use).
	// Only then does the server send the ClientboundRespawn that actually
	// moves the player back to the Overworld, flowing through the same
	// onRespawn dispatch as any other dimension transfer - no special
	// casing needed there.
	const gameEventWinGame = 4
	if eventType == gameEventWinGame {
		// value!=0 signals the full first-time credits roll; vanilla lets a
		// player skip it immediately by pressing any key once it starts, so
		// this is deliberately a short, bot-appropriate wait rather than an
		// attempt to match the human-facing credits' real runtime - there's
		// no server-side minimum hold before PERFORM_RESPAWN is accepted.
		// TODO: confirm against a live capture if this ever needs to be
		// more than "long enough not to race the server."
		wait := winGameRespawnDelaySeenCredits
		if value == 0 {
			wait = winGameRespawnDelayAlreadySeenCredits
		}
		a.logf("[onGameEvent] Win game (value=%.1f) - sending PERFORM_RESPAWN after %s", value, wait)

		a.movementMu.RLock()
		moveExec := a.moveExec
		a.movementMu.RUnlock()
		if notifier, ok := moveExec.(interface{ NotifyDead() }); ok {
			notifier.NotifyDead()
		}

		if r := a.getRespawner(); r != nil {
			go func() {
				time.Sleep(wait)
				if err := r.Respawn(); err != nil {
					a.logf("[onGameEvent][ERROR] Win-game Respawn() failed: %v", err)
				}
			}()
		} else {
			a.logf("[onGameEvent][WARN] Win game: no Respawner available, bot will remain in the End")
		}
	}

	return nil
}

// onPlayerAbilities handles the clientbound Abilities packet, sent at login
// and whenever the local player's flying-related abilities change.
func (a *agent) onPlayerAbilities(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	abilities, err := a.versionHandler.Play().ParseClientboundAbilities(p)
	if err != nil {
		return err
	}

	a.logf("[onPlayerAbilities] invulnerable=%v flying=%v allowFlying=%v creativeMode=%v flySpeed=%.3f walkSpeed=%.3f",
		abilities.Invulnerable, abilities.Flying, abilities.AllowFlying, abilities.CreativeMode, abilities.FlySpeed, abilities.WalkSpeed)
	a.setPlayerAbilities(abilities)

	return nil
}

// onEntityUpdateAttributes handles entity attribute updates (health, speed, etc.).
func (a *agent) onEntityUpdateAttributes(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, attrs, err := a.versionHandler.Play().Entities().ParseEntityUpdateAttributes(p)
	if err != nil {
		return err
	}

	a.entitiesMu.Lock()
	if entity, ok := a.entities[entityID]; ok {
		if entity.Attributes == nil {
			entity.Attributes = make(map[string]models.AttributeValue)
		}
		for key, value := range attrs {
			entity.Attributes[key] = value
		}
		a.logf("[onEntityUpdateAttributes] Updated attributes for entity %d: %v", entityID, attrs)
	}
	a.entitiesMu.Unlock()

	return nil
}

// onEntityEquipment handles entity equipment changes (held items, armor, saddle).
//
// The packet is also known as ClientboundSetEquipment; both names resolve to
// the same clientbound packet, so only one handler is registered for it.
//
// Equipment is recorded per entity so the riding dispatch can tell whether a
// mount is actually saddled. Vanilla only treats a rider as the controlling
// passenger when the mount is equipped (AbstractHorseEntity.isSaddled), and
// without this the executor drove unsaddled mounts as if they obeyed input.
func (a *agent) onEntityEquipment(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, equipment, err := a.versionHandler.Play().Entities().ParseEntityEquipment(p)
	if err != nil {
		return err
	}

	a.entitiesMu.Lock()
	if entity, ok := a.entities[entityID]; ok {
		if entity.Equipment == nil {
			entity.Equipment = make(map[models.EquipmentSlotType]models.InventorySlot)
		}
		for _, eq := range equipment {
			entity.Equipment[models.EquipmentSlotType(eq.InventorySlot)] = eq.Item
		}
	}
	a.entitiesMu.Unlock()

	for _, eq := range equipment {
		slot := models.EquipmentSlotType(eq.InventorySlot)
		a.logf("[onEntityEquipment] Entity %d equipment slot %d (%s): itemID=%d, count=%d",
			entityID, eq.InventorySlot, slot, eq.Item.ItemID, eq.Item.Count)
	}
	return nil
}

// effectNameByID resolves a minecraft:mob_effect registry ID to its full
// namespaced name (e.g. "minecraft:slow_falling"), the same way
// GetEntityTypeID resolves entity-type registry IDs elsewhere.
//
// Unlike entity_type, mob_effect is never actually populated this way on a
// real server: decompiled source confirms it (source-checked against
// extractedSrc/1.21.11/net/minecraft/registry/RegistryLoader.java's
// SYNCED_REGISTRIES list, which omits RegistryKeys.STATUS_EFFECT entirely,
// same as it omits RegistryKeys.ENTITY_TYPE — this is the same underlying
// gap as docs/bugs/entity-type-registry-never-populated.md in mc-rsi-trainer,
// not a separate, transient "not ready yet" timing issue). So the dynamic
// registry lookup below is tried first (in case some future version does
// start syncing it), but falls back to effectNameByVanillaOrder, a static
// table pinned to one confirmed version — see that table's own doc comment
// for why a hardcoded table is actually correct here, not the general
// "registry IDs aren't stable across versions" risk a reviewer would
// otherwise flag.
func (a *agent) effectNameByID(effectID int32) (string, bool) {
	if reg := a.GetRegistry("minecraft:mob_effect"); reg != nil && reg.IsReady() {
		if name, ok := reg.GetNameByID(effectID); ok {
			return name, true
		}
	}
	return effectNameByVanillaOrder(a.cfg.Version, effectID)
}

// effectNameByVanillaOrderTable1_21_11 is minecraft:mob_effect's actual wire
// ID assignment on 1.21.11 - not a guess: it's StatusEffects.java's own
// static registration order (extractedSrc/1.21.11/net/minecraft/entity/
// effect/StatusEffects.java), 0-indexed in source order, which is exactly
// what a dense protocol ID for a never-network-synced vanilla registry is -
// confirmed live 2026-12-11 (observed effectID=33 for a trial_omen "effect
// give", matching this table's own index 33 exactly). Vanilla only appends
// to this list release over release (an existing effect's own ID has never
// shifted across a version bump historically), so this table is safe to
// reuse unmodified for a later version that adds effects after
// breath_of_the_nautilus; it would need re-verifying against decompiled
// source only if a future version ever reordered or removed an existing
// entry, which has not happened across any past release.
var effectNameByVanillaOrderTable1_21_11 = []string{
	"minecraft:speed", "minecraft:slowness", "minecraft:haste", "minecraft:mining_fatigue",
	"minecraft:strength", "minecraft:instant_health", "minecraft:instant_damage", "minecraft:jump_boost",
	"minecraft:nausea", "minecraft:regeneration", "minecraft:resistance", "minecraft:fire_resistance",
	"minecraft:water_breathing", "minecraft:invisibility", "minecraft:blindness", "minecraft:night_vision",
	"minecraft:hunger", "minecraft:weakness", "minecraft:poison", "minecraft:wither",
	"minecraft:health_boost", "minecraft:absorption", "minecraft:saturation", "minecraft:glowing",
	"minecraft:levitation", "minecraft:luck", "minecraft:unluck", "minecraft:slow_falling",
	"minecraft:conduit_power", "minecraft:dolphins_grace", "minecraft:bad_omen", "minecraft:hero_of_the_village",
	"minecraft:darkness", "minecraft:trial_omen", "minecraft:raid_omen", "minecraft:wind_charged",
	"minecraft:weaving", "minecraft:oozing", "minecraft:infested", "minecraft:breath_of_the_nautilus",
}

// effectNameByVanillaOrder looks up effectNameByVanillaOrderTable1_21_11,
// gated on the connected version being one this table is actually confirmed
// against (deliberately not applied to every version — only 1.21.11 has
// been checked against decompiled source; an unverified version returns
// ("", false), the same miss behavior as before this fallback existed,
// rather than silently guessing).
func effectNameByVanillaOrder(version string, effectID int32) (string, bool) {
	if version != "1.21.11" {
		return "", false
	}
	if effectID < 0 || int(effectID) >= len(effectNameByVanillaOrderTable1_21_11) {
		return "", false
	}
	return effectNameByVanillaOrderTable1_21_11[effectID], true
}

// onEntityEffect handles a status effect being applied to (or updated on) an
// entity. Effects are recorded per-entity like Attributes/Equipment, and
// additionally cached separately for the agent's own entity (ownEffects),
// since the bot's own player entity is never present in a.entities — the
// server never sends us an AddEntity spawn packet for ourselves. See
// GetOwnActiveEffect, which is what movement/physics_executor.go's walking
// tick reads to apply Slow Falling/Levitation physics (Phase 4a).
func (a *agent) onEntityEffect(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, effectID, amplifier, durationTicks, ambient, showParticles, showIcon, err := a.versionHandler.Play().Entities().ParseEntityEffect(p)
	if err != nil {
		return err
	}

	effectName, ok := a.effectNameByID(effectID)
	if !ok {
		a.logf("[onEntityEffect] entity=%d effectID=%d could not be resolved via minecraft:mob_effect registry (not ready yet?)", entityID, effectID)
		return nil
	}

	effect := models.ActiveEffect{
		Amplifier:     amplifier,
		DurationTicks: durationTicks,
		Ambient:       ambient,
		ShowParticles: showParticles,
		ShowIcon:      showIcon,
	}

	if entityID == a.GetEntityID() {
		a.ownEffectsMu.Lock()
		if a.ownEffects == nil {
			a.ownEffects = make(map[string]models.ActiveEffect)
		}
		a.ownEffects[effectName] = effect
		a.ownEffectsMu.Unlock()
	}

	a.entitiesMu.Lock()
	if entity, ok := a.entities[entityID]; ok {
		if entity.Effects == nil {
			entity.Effects = make(map[string]models.ActiveEffect)
		}
		entity.Effects[effectName] = effect
	}
	a.entitiesMu.Unlock()

	a.logf("[onEntityEffect] entity=%d effect=%s amplifier=%d duration=%d ambient=%v particles=%v icon=%v",
		entityID, effectName, amplifier, durationTicks, ambient, showParticles, showIcon)
	return nil
}

// onRemoveEntityEffect handles a status effect being removed from an entity,
// clearing it from both a.entities and (if applicable) ownEffects — see
// onEntityEffect.
func (a *agent) onRemoveEntityEffect(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, effectID, err := a.versionHandler.Play().Entities().ParseRemoveEntityEffect(p)
	if err != nil {
		return err
	}

	effectName, ok := a.effectNameByID(effectID)
	if !ok {
		a.logf("[onRemoveEntityEffect] entity=%d effectID=%d could not be resolved via minecraft:mob_effect registry (not ready yet?)", entityID, effectID)
		return nil
	}

	if entityID == a.GetEntityID() {
		a.ownEffectsMu.Lock()
		delete(a.ownEffects, effectName)
		a.ownEffectsMu.Unlock()
	}

	a.entitiesMu.Lock()
	if entity, ok := a.entities[entityID]; ok && entity.Effects != nil {
		delete(entity.Effects, effectName)
	}
	a.entitiesMu.Unlock()

	a.logf("[onRemoveEntityEffect] entity=%d effect=%s", entityID, effectName)
	return nil
}

// onEntityHeadRotation handles entity head rotation updates.
func (a *agent) onEntityHeadRotation(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, headYaw, err := a.versionHandler.Play().Entities().ParseEntityHeadRotation(p)
	if err != nil {
		return err
	}

	a.entitiesMu.Lock()
	if e, ok := a.entities[entityID]; ok {
		e.HeadYaw = headYaw
	}
	a.entitiesMu.Unlock()

	a.log().Debug("[onEntityHeadRotation]", "entityID", entityID, "headYaw", headYaw)
	return nil
}

// onEntityLook handles entity look packets (rotation-only updates).
func (a *agent) onEntityLook(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, yaw, pitch, onGround, err := a.versionHandler.Play().Entities().ParseEntityLook(p)
	if err != nil {
		return err
	}

	a.entitiesMu.Lock()
	if e, ok := a.entities[entityID]; ok {
		e.Yaw, e.Pitch = yaw, pitch
		e.OnGround = onGround
	}
	a.entitiesMu.Unlock()

	a.logf("[onEntityLook] Entity %d look: yaw=%d, pitch=%d, onGround=%v", entityID, yaw, pitch, onGround)
	return nil
}

// onSetSlot handles inventory slot changes.
// When the offhand slot (index 45) changes, it emits an EntityEquipment packet
// to the replay mirror so the replay viewer can render the offhand item.
// When the currently-held hotbar slot changes (e.g., item consumed), it also
// re-emits the main hand equipment.
func (a *agent) onSetSlot(p pk.Packet) error {
	if a.versionHandler == nil {
		return nil
	}

	windowID, _, slotIndex, item, err := a.versionHandler.Play().Containers().ParseContainerSetSlot(p)
	if err != nil {
		return nil
	}

	// Keep any tracked entity container snapshot in step with single-slot
	// changes. Negative window IDs are the player's own inventory views, never
	// an entity container.
	if windowID > 0 {
		a.updateEntityWindowSlot(byte(windowID), slotIndex, item)
		// A passively-observed chest-slot change this agent's own
		// actions didn't necessarily cause — a concurrent player's own
		// edit, or a copper golem — see ReportSlotObserved's own doc
		// comment. A no-op if this window isn't a currently-open chest
		// this agent has a recorded position for.
		a.ReportSlotObserved(byte(windowID), slotIndex, item)
	}

	// The remainder is replay-mirror bookkeeping only.
	if a.moveMirror == nil {
		return nil
	}

	// Offhand slot is index 45 in the player inventory (windowID 0 or -2)
	const offhandSlotIndex int16 = 45
	if slotIndex == offhandSlotIndex {
		a.moveMirror.EmitEquipment(a.GetEntityID(), models.EquipmentSlotOffHand, item.ItemID, item.Count)
	}

	// Hotbar slots are 36-44. If the currently-held slot's contents changed,
	// re-emit main hand equipment so the replay stays in sync (e.g., after
	// consuming food, placing blocks, or picking up items).
	const hotbarSlotStart int16 = 36
	const hotbarSlotEnd int16 = 44
	if slotIndex >= hotbarSlotStart && slotIndex <= hotbarSlotEnd {
		a.heldSlotMu.RLock()
		heldSlot := a.heldSlot
		heldSlotSet := a.heldSlotSet
		a.heldSlotMu.RUnlock()
		if heldSlotSet && slotIndex == hotbarSlotStart+heldSlot {
			a.moveMirror.EmitEquipment(a.GetEntityID(), models.EquipmentSlotMainHand, item.ItemID, item.Count)
		}
	}

	// Armor slots (player inventory window 0/-2): 5=head, 6=chest, 7=legs,
	// 8=feet. Missing before this fix — onSetSlot only ever handled hand
	// slots, so equipping armor (including an elytra) never showed up in
	// the agent's own replay, since the server never sends a player their
	// own equipment broadcast (see EmitEquipment's doc comment).
	if armorSlot, ok := armorEquipmentSlot(slotIndex); ok {
		a.moveMirror.EmitEquipment(a.GetEntityID(), armorSlot, item.ItemID, item.Count)
	}

	return nil
}

// armorEquipmentSlot maps a player inventory (window 0/-2) armor slot index
// to its EquipmentSlotType, for mirroring armor changes into the agent's own
// replay the same way onSetSlot already does for hand slots.
func armorEquipmentSlot(slotIndex int16) (models.EquipmentSlotType, bool) {
	switch slotIndex {
	case 5:
		return models.EquipmentSlotHead, true
	case 6:
		return models.EquipmentSlotChest, true
	case 7:
		return models.EquipmentSlotLegs, true
	case 8:
		return models.EquipmentSlotFeet, true
	default:
		return 0, false
	}
}

// onWindowItems handles container/window inventory updates (ClientboundContainerSetContent).
//
// The player-facing inventory state is owned by the screen manager inside
// mc-bot-go. What this handler adds is entity attribution: when the window
// belongs to an entity container we opened (donkey/mule/llama chest, chest
// boat, chest minecart), the contents are cached against that entity so they
// remain readable after the window closes.
func (a *agent) onWindowItems(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	windowID, _, slots, _, err := a.versionHandler.Play().Containers().ParseContainerSetContent(p)
	if err != nil {
		return err
	}

	a.logf("[Agent %s] ClientboundContainerSetContent: windowID=%d slots=%d", a.cfg.Name, windowID, len(slots))

	// Negative window IDs address the player's own inventory views, which are
	// never an entity container.
	if windowID > 0 {
		a.storeEntityWindowContents(byte(windowID), slots)
		// A passively-observed full-window resync — see
		// ReportWindowObserved's own doc comment. A no-op if this
		// window isn't a currently-open chest this agent has a
		// recorded position for.
		a.ReportWindowObserved(byte(windowID), slots)
	}

	return nil
}

// onLogin captures the bot's entity ID and resumes physics after respawn or reconnect.
func (a *agent) onLogin(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	entityID, gameMode, dimensionTypeID, dimensionName, err := a.versionHandler.Play().ParseLogin(p)
	if err != nil {
		return err
	}

	a.setEntityID(entityID)
	a.setGameMode(gameMode)
	a.setDimension(dimensionTypeID, dimensionName)
	if a.rec != nil {
		// Set selfId to -1 to match ReplayMod's standard behavior.
		// This indicates no special camera entity - all players render normally.
		a.rec.SetSelfID(-1)
	}
	if a.moveMirror != nil {
		var id [16]byte
		if parsed, err := uuid.Parse(a.cfg.Auth.UUID); err == nil {
			copy(id[:], parsed[:])
		}
		a.moveMirror.SetEntityMeta(entityID, a.cfg.Auth.Name, id)
		// Entity type is set via registry callback during configuration phase
	}
	// Resume position updates after respawn or reconnect.
	// If the agent was dead (isDead=true), this clears it so physics can send positions again.
	// Closes the race window between server respawn and NotifyRespawned() being called.
	a.movementMu.RLock()
	moveExec := a.moveExec
	a.movementMu.RUnlock()
	if notifier, ok := moveExec.(interface{ NotifyRespawned() }); ok {
		notifier.NotifyRespawned()
	}
	return nil
}

// onRespawn handles ClientboundRespawn — sent whenever the local player's
// dimension changes (nether/end portal use, the end's exit portal, or an
// operator's /execute in). Per the protocol, this is a blanket wipe: the
// server does not send individual Remove Entities/Unload Chunk packets for
// the dimension being left, so everything tied to that dimension's
// coordinate space needs to be discarded here rather than trickling out
// via packets that never arrive. Unlike onLogin, this does not carry a new
// entity ID (the connection and entity stay the same).
func (a *agent) onRespawn(p pk.Packet) error {
	a.cancelNavigation()
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	dimensionTypeID, dimensionName, err := a.versionHandler.Play().ParseRespawn(p)
	if err != nil {
		return err
	}

	a.logf("[Agent %s] Respawn: dimension=%s (type %d)", a.cfg.Name, dimensionName, dimensionTypeID)
	a.setDimension(dimensionTypeID, dimensionName)

	// Dimension-specific build height (Nether/End use min_y=0/height=256 —
	// 16 sections — vs the Overworld's -64..319/24 sections). Falls back
	// to the Overworld's own bounds if the lookup fails for any reason
	// (registry not yet received, unknown dimension, missing NBT fields)
	// rather than silently keeping whatever dimension's bounds were active
	// before this transfer.
	if a.worldMgr != nil {
		if minY, maxY, ok := a.getDimensionHeightBounds(dimensionName); ok {
			a.logf("[Agent %s] Dimension %s height bounds: %d..%d", a.cfg.Name, dimensionName, minY, maxY)
			a.worldMgr.SetHeightBounds(minY, maxY)
		} else {
			a.logf("[Agent %s][WARN] No height bounds found for dimension %s, defaulting to the Overworld's", a.cfg.Name, dimensionName)
			a.worldMgr.SetHeightBounds(mcworld.MIN_SECTION_Y*mcworld.SECTION_HEIGHT, (mcworld.MIN_SECTION_Y+mcworld.SECTION_COUNT)*mcworld.SECTION_HEIGHT-1)
		}
	}

	// Discard every chunk, block override, world-age/time-of-day,
	// difficulty, and world-border value tied to the dimension just left —
	// the new dimension sends its own copies of all of these independently,
	// on no particular guaranteed schedule.
	if a.worldMgr != nil {
		a.worldMgr.Reset()
	}

	// Entities visible before the transfer belonged to the old dimension.
	a.resetEntityTracking()

	// HPA* clusters/entrances are keyed by X/Z/Y only; the Overworld,
	// Nether, and End all reuse the same coordinate space, so without this
	// a stale cluster from the dimension just left could silently answer a
	// pathfinding query once the bot is physically in the new dimension at
	// the same coordinates.
	if a.hpaUpdateHandler != nil {
		a.hpaUpdateHandler.Reset()
	}

	// Re-arm ServerboundPlayerLoaded for the new dimension — the server
	// re-gates PlayerEntity.isLoaded() per dimension transfer, not just
	// once per TCP connection.
	a.resetPlayerLoadedGate()

	// Pause outbound position updates until the server's post-Respawn
	// ClientboundPosition places the bot at the new dimension's spawn —
	// mirrors onDeath's NotifyDead(), for the same reason: don't send a
	// position computed against a world that was just cleared out from
	// under the physics simulation. onClientboundPosition already calls
	// NotifyRespawned() unconditionally on every position packet, so no
	// separate resume call is needed here.
	a.movementMu.RLock()
	moveExec := a.moveExec
	a.movementMu.RUnlock()
	if notifier, ok := moveExec.(interface{ NotifyDead() }); ok {
		notifier.NotifyDead()
	}

	return nil
}

// sendPlayerLoadedOnce sends ServerboundPlayerLoaded exactly once per "load"
// (initial join, and again after every dimension change — see
// resetPlayerLoadedGate). Required for 1.21.4+ where the server keeps a
// per-player remainingLoadTicks=60 counter and silently drops
// interact/vehicle/use-entity packets while !PlayerEntity.isLoaded().
// Vanilla clients send this packet once after finishing each world load.
// For 1.21.1–1.21.3 the version-specific implementation is a no-op (the
// packet doesn't exist server-side).
func (a *agent) sendPlayerLoadedOnce() {
	if a.versionHandler == nil || a.client == nil {
		a.logf("[Agent %s][WARN] Version handler or client not available; cannot send PlayerLoaded", a.cfg.Name)
		return
	}

	lifecycle := a.versionHandler.Play().Lifecycle()
	if lifecycle == nil {
		a.logf("[Agent %s][WARN] Lifecycle handler not available; cannot send PlayerLoaded", a.cfg.Name)
		return
	}

	a.playerLoadedSentMu.Lock()
	alreadySent := a.playerLoadedSent
	a.playerLoadedSent = true
	a.playerLoadedSentMu.Unlock()
	if alreadySent {
		return
	}

	conn := a.client.Conn()
	if conn == nil {
		a.logf("[Agent %s][WARN] Client connection not available; skipping SendPlayerLoaded (likely in tests)", a.cfg.Name)
		return
	}
	if err := lifecycle.SendPlayerLoaded(conn); err != nil {
		a.logf("[Agent %s][ERROR] SendPlayerLoaded failed: %v", a.cfg.Name, err)
		return
	}
	a.logf("[Agent %s] Sent ServerboundPlayerLoaded (post first-teleport-ack)", a.cfg.Name)
}

// resetPlayerLoadedGate re-arms sendPlayerLoadedOnce so the next
// ClientboundPosition in the new dimension sends a fresh
// ServerboundPlayerLoaded. Called on ClientboundRespawn (dimension change) —
// the server re-gates PlayerEntity.isLoaded() per dimension transfer, not
// just once per TCP connection.
func (a *agent) resetPlayerLoadedGate() {
	a.playerLoadedSentMu.Lock()
	a.playerLoadedSent = false
	a.playerLoadedSentMu.Unlock()
}

// onClientboundPosition updates absolute position and applies rotation flags.
// While mounted on a vehicle, the vanilla client ignores the position part of
// PlayerPositionLookS2CPacket (ServerPlayerEntity.startRiding always calls
// requestTeleport, which the client must acknowledge to unblock VehicleMove
// processing). We replicate that: skip the position/physics update but still
// send TeleportConfirm so the server clears its pending-teleport gate.
func (a *agent) onClientboundPosition(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	TeleportID, X, Y, Z, Yaw, Pitch, Flags, err := a.versionHandler.Play().Movement().ParsePlayerPosition(p)
	if err != nil {
		return err
	}

	// Found 2026-11-30 chasing "position never synced... within 30s"
	// (docs/bugs/teleportto-position-sync-unreliable-under-load.md): the
	// success path below previously logged nothing at all, so there was
	// no way to tell live whether this packet - the one TeleportTo's own
	// poll loop is waiting on - ever arrived for a bot stuck failing to
	// confirm, only late, or never. This is a rare packet in practice
	// (server-initiated corrections, login/respawn, explicit teleports -
	// not sent every tick for ordinary client-authoritative movement), so
	// logging every occurrence at Info is cheap.
	a.logf("[onClientboundPosition] Received: teleportID=%d pos=(%.2f,%.2f,%.2f) flags=%#x mounted=%v",
		TeleportID, X, Y, Z, Flags, a.IsMounted())

	if a.moveMirror != nil {
		// First play-state packet; safe to allow replay mirror emissions now.
		a.moveMirror.NotifyLoginSeen()
	}

	// Snapshot moveExec and teleport before acquiring posMu to avoid nested lock dependencies
	a.movementMu.RLock()
	moveExec := a.moveExec
	a.movementMu.RUnlock()

	a.fallbackHandlersMu.RLock()
	teleport := a.teleport
	a.fallbackHandlersMu.RUnlock()

	// While mounted, ignore the position payload but still acknowledge the teleport.
	// The server sends PlayerPositionLook immediately after startRiding() and waits
	// for TeleportConfirm before accepting VehicleMove packets. Applying the position
	// here would overwrite the vehicle-seeded physicsState with the player's passenger
	// offset, causing every subsequent VehicleMove to carry the wrong Y coordinate.
	//
	// NOTE on packet ordering: ServerPlayerEntity.startRiding() sends PlayerPositionLook
	// *before* EntityPassengersSetS2CPacket, so IsMounted() is still false when this
	// handler fires for the initial mount teleport. The non-mounted path below also sends
	// TeleportConfirm; this branch covers subsequent corrections while already riding.
	if a.IsMounted() {
		a.logf("[onClientboundPosition] Mounted: skipping position update (%.2f,%.2f,%.2f), confirming teleportID=%d",
			X, Y, Z, TeleportID)
		t := a.player
		if t == nil {
			t = teleport
		}
		if t != nil {
			if err := t.AcceptTeleportation(pk.VarInt(TeleportID)); err != nil {
				a.logf("[onClientboundPosition] Warning: failed to send teleport confirmation (mounted): %v", err)
			}
		} else {
			a.logf("[onClientboundPosition] ERROR: no TeleportAccepter available to confirm teleport (mounted) ID=%d", TeleportID)
		}
		a.sendPlayerLoadedOnce()
		if notifier, ok := moveExec.(interface{ NotifyRespawned() }); ok {
			notifier.NotifyRespawned()
		}
		return nil
	}

	// Apply position and rotation with respect to relative flags.
	// Flag bits: 0x01=X relative, 0x02=Y relative, 0x04=Z relative, 0x08=Yaw relative, 0x10=Pitch relative
	a.posMu.Lock()
	if Flags&0x01 != 0 { // X relative
		a.posX += X
	} else {
		a.posX = X
	}
	if Flags&0x02 != 0 { // Y relative
		a.posY += Y
	} else {
		a.posY = Y
	}
	if Flags&0x04 != 0 { // Z relative
		a.posZ += Z
	} else {
		a.posZ = Z
	}
	if Flags&0x08 != 0 { // Yaw relative
		a.posYaw += Yaw
	} else {
		a.posYaw = Yaw
	}
	if Flags&0x10 != 0 { // Pitch relative
		a.posPitch += Pitch
	} else {
		a.posPitch = Pitch
	}
	a.posInitialized = true

	// Notify replay mirror of position update by creating a synthetic serverbound packet
	// This is critical for bot visibility in replays - the mirror needs movement packets
	// to trigger entity spawning via emitTeleport()
	if a.moveMirror != nil && a.packetMgr != nil {
		syntheticPacket := pk.Marshal(
			int32(a.packetMgr.GetServerboundPacketID("ServerboundMovePlayerPosRot")),
			pk.Double(a.posX),
			pk.Double(a.posY),
			pk.Double(a.posZ),
			pk.Float(a.posYaw),
			pk.Float(a.posPitch),
			pk.Boolean(true), // onGround
		)
		a.moveMirror.HandleServerbound(syntheticPacket)
	}
	if syncer, ok := moveExec.(interface {
		SyncWithServer(x, y, z float64, yaw, pitch float64, onGround bool)
	}); ok {
		syncer.SyncWithServer(a.posX, a.posY, a.posZ, a.posYaw, a.posPitch, true)
	}

	// Send teleport confirmation before resuming physics to prevent out-of-order packets.
	// Prefer auto-created player, fall back to injected teleport.
	// AcceptTeleportation handles its own connection internally (basic.Player uses p.c.Conn).
	t := a.player
	if t == nil {
		t = teleport
	}
	if t != nil {
		if err := t.AcceptTeleportation(pk.VarInt(TeleportID)); err != nil {
			a.logf("[onClientboundPosition] Warning: failed to send teleport confirmation: %v", err)
		}
	} else {
		a.logf("[onClientboundPosition] ERROR: no TeleportAccepter available to confirm teleport ID=%d", TeleportID)
	}
	a.sendPlayerLoadedOnce()
	if notifier, ok := moveExec.(interface{ NotifyRespawned() }); ok {
		notifier.NotifyRespawned()
	}

	a.posMu.Unlock()
	return nil
}

// onClientboundMoveVehicle handles the server-to-client vehicle position correction.
// When the server rejects a VehicleMove (e.g., because the position was wrong), it
// sends this packet with the authoritative vehicle position. The agent must update
// its physics state to the corrected position and reset riding velocity so the next
// VehicleMove starts from the server-approved location.
func (a *agent) onClientboundMoveVehicle(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	vx, vy, vz, vyaw, vpitch, err := a.versionHandler.Play().Movement().ParseClientboundMoveVehicle(p)
	if err != nil {
		a.logf("[onClientboundMoveVehicle] ERROR parsing packet: %v", err)
		return err
	}

	a.logf("[onClientboundMoveVehicle] Server correction: pos=(%.2f,%.2f,%.2f) yaw=%.2f pitch=%.2f",
		vx, vy, vz, vyaw, vpitch)

	if !a.IsMounted() {
		// Received while not mounted; could be a stale packet from a just-dismounted
		// vehicle. Update the entity tracker position if we have it.
		a.logf("[onClientboundMoveVehicle] Not mounted, ignoring position correction")
		return nil
	}

	a.movementMu.RLock()
	moveExec := a.moveExec
	a.movementMu.RUnlock()

	if syncer, ok := moveExec.(interface {
		SyncRidingPosition(x, y, z float64, yaw, pitch float64)
	}); ok {
		syncer.SyncRidingPosition(vx, vy, vz, vyaw, vpitch)
	}
	return nil
}

// onUpdateViewDistance handles server-sent view distance updates.
func (a *agent) onUpdateViewDistance(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	viewDistance, err := a.versionHandler.Play().ParseViewDistance(p)
	if err != nil {
		return err
	}

	// Currently just logging for awareness
	// Could be used to update client state if needed
	a.logf("view distance: %d", viewDistance)
	return nil
}

// onSimulationDistance handles server-sent simulation distance updates.
func (a *agent) onSimulationDistance(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	simulationDistance, err := a.versionHandler.Play().ParseSimulationDistance(p)
	if err != nil {
		return err
	}

	// Currently just logging for awareness
	// Could be used to update client state if needed
	a.logf("simulation distance: %d", simulationDistance)
	return nil
}

// onUpdateRecipes handles the ClientboundUpdateRecipes packet (also known as DeclareRecipes).
func (a *agent) onUpdateRecipes(p pk.Packet) error {
	if a.versionHandler == nil {
		return nil
	}

	payload, err := a.versionHandler.Play().ParseUpdateRecipes(p)
	if err != nil {
		a.logf("[Agent %s] Failed to parse UpdateRecipes: %v", a.cfg.Name, err)
		return nil // Don't fail on parse errors
	}

	if payload == nil {
		return nil // Not supported for this version
	}

	a.recipesMu.Lock()
	a.lastUpdateRecipes = payload
	a.recipesMu.Unlock()
	return nil
}

// onSetPassengers handles the ClientboundSetPassengers packet to track mount state.
func (a *agent) onSetPassengers(p pk.Packet) error {
	if a.versionHandler == nil {
		return fmt.Errorf("missing version handler")
	}

	vehicleID, passengerIDs, err := a.versionHandler.Play().Entities().ParseSetPassengers(p)
	if err != nil {
		a.logf("[onSetPassengers] ERROR parsing packet: %v", err)
		return err
	}

	// Record our index in the passenger list, not merely our membership. The
	// list is ordered, and index 0 is the controlling passenger: vehicles that
	// seat several players (boat, camel, happy ghast) ignore input from anyone
	// else, so a later index means we are a passive rider and must not predict
	// the vehicle's movement.
	agentID := a.GetEntityID()
	passengerIndex := -1
	for idx, pid := range passengerIDs {
		if pid == agentID {
			passengerIndex = idx
			break
		}
	}
	isPassenger := passengerIndex >= 0

	currentMount := a.getMountedEntityID()
	a.logf("[onSetPassengers] RECEIVED: vehicleID=%d isPassenger=%v passengerIndex=%d currentMount=%d passengerCount=%d", vehicleID, isPassenger, passengerIndex, currentMount, len(passengerIDs))

	// A seat change without a mount/dismount happens when another passenger
	// boards or leaves: e.g. the driver of a happy ghast dismounts and the
	// remaining riders rotate up, promoting one of them to controlling
	// passenger. Keep our recorded index current so the dispatch follows.
	if isPassenger && currentMount == vehicleID {
		a.setMountedEntity(vehicleID, passengerIndex)
	}

	if isPassenger && currentMount != vehicleID {
		// Agent just mounted a vehicle
		a.logf("[onSetPassengers] Agent mounted entity %d at passenger index %d (vehicle with %d passengers)", vehicleID, passengerIndex, len(passengerIDs))
		a.setMountedEntity(vehicleID, passengerIndex)
		if a.moveExec != nil {
			if err := a.moveExec.SetMounted(vehicleID); err != nil {
				a.logf("[onSetPassengers] Error setting movement executor mounted state: %v", err)
			}
			// Seed the executor with the mount's currently-tracked pose so
			// vehicle-specific state (e.g. CamelState) reflects whether the
			// camel is already sitting at mount time instead of defaulting
			// to standing.
			a.entitiesMu.RLock()
			ent, ok := a.entities[vehicleID]
			var seedPose int32
			var seedName string
			var hasSeed bool
			if ok && ent.HasPose {
				seedPose = ent.Pose
				seedName = ent.PoseName
				hasSeed = true
			}
			a.entitiesMu.RUnlock()
			if hasSeed {
				if notifier, ok := a.moveExec.(interface {
					NotifyVehiclePose(entityID int32, poseName string, ordinal int32)
				}); ok {
					notifier.NotifyVehiclePose(vehicleID, seedName, seedPose)
				}
			}
		}
	} else if !isPassenger && currentMount == vehicleID {
		// Agent just dismounted from the vehicle
		a.logf("[onSetPassengers] Agent dismounted from entity %d", vehicleID)
		a.setMountedEntity(-1, -1)
		if a.moveExec != nil {
			if err := a.moveExec.SetDismounted(); err != nil {
				a.logf("[onSetPassengers] Error setting movement executor dismounted state: %v", err)
			}
		}
	} else {
		a.logf("[onSetPassengers] No mount state change (isPassenger=%v, currentMount=%d, vehicleID=%d)", isPassenger, currentMount, vehicleID)
	}

	return nil
}

// onUpdateTime handles the ClientboundUpdateTime packet.
// This packet contains the world age and time of day from the server.
// We extract the world age and store it for time-dependent mechanics like camel dash cooldowns.
func (a *agent) onUpdateTime(p pk.Packet) error {
	if a.versionHandler == nil {
		return nil // No version handler, skip
	}

	// Parse the UpdateTime packet using the version handler
	worldAge, timeOfDay, err := a.versionHandler.Play().World().ParseUpdateTime(p)
	if err != nil {
		a.logf("[Agent %s] Failed to parse UpdateTime packet: %v", a.cfg.Name, err)
		return nil // Non-fatal: just log and continue
	}

	// Update world manager with server's world age and time of day.
	// Logged at Debug, not Info: this fires once per ClientboundUpdateTime
	// packet - i.e. every server tick a world-time change is sent - so its
	// volume scales directly with tick rate and, in -parallel-envs mode,
	// with agent count too. Found responsible for a large share of one
	// run's entire log volume (210k of 948k lines) during cmd/rsi-train's
	// -parallel-envs x tick-rate scaling investigation (2026-09-23) -
	// structured fields, not a pre-formatted a.logf string, so Debug being
	// disabled (the default) also skips the formatting cost, not just the
	// write.
	if a.mcAgentWorld != nil {
		a.mcAgentWorld.SetWorldTime(worldAge, timeOfDay)
		a.log().Debug("Updated world time", "agent", a.cfg.Name, "ageTicks", worldAge, "days", float64(worldAge)/24000.0, "timeOfDay", timeOfDay)
	}

	return nil
}

// tickRateSetter is the optional capability onSetTickingState uses, if
// a.moveExec implements it, to keep this agent's own physics simulation
// in sync with the server's actual pacing — see
// movement.PhysicsMovementExecutor.SetTickRate's own doc comment for
// why. Optional and type-asserted (matching this file's own
// SetStuckRecoveryCallback wiring in agent.go) so a moveExec that
// doesn't implement it — a test fake, or a future alternate executor —
// degrades gracefully rather than requiring every models.MovementExecutor
// implementation to grow a method most of them have no use for.
type tickRateSetter interface {
	SetTickRate(ticksPerSecond float32)
}

// onSetTickingState handles the ClientboundSetTickingState packet — sent
// whenever the server's tick rate changes, via the vanilla /tick command
// (added 1.20.5: /tick rate|freeze|unfreeze|sprint), and once on join
// reflecting whatever's already in effect. Without this, this agent's
// own physics executor kept simulating at a hardcoded 20 TPS regardless
// of what the server was actually doing — harmless at the server's
// default rate, but a real source of drift (this executor's local
// movement/gravity prediction running at a different cadence than the
// server's authoritative one) once an operator changes it, confirmed
// live via cmd/rsi-train's own -tick-rate experiments (see that repo's
// history around 2026-09-23): a 2x-4x server speedup ran without any
// disconnect or protocol error even before this handler existed, but
// with a mild, rate-proportional increase in the physics executor's own
// stuck-detector firing spuriously (successfully self-recovering every
// time, per PhysicsMovementExecutor's own zero-step-path fix, just more
// often than the true baseline) — the signature of exactly this
// client/server pacing mismatch, not a correctness bug on either side.
func (a *agent) onSetTickingState(p pk.Packet) error {
	if a.versionHandler == nil {
		return nil
	}

	tickRate, isFrozen, err := a.versionHandler.Play().World().ParseSetTickingState(p)
	if err != nil {
		a.logf("[Agent %s] Failed to parse SetTickingState packet: %v", a.cfg.Name, err)
		return nil
	}
	a.logf("[Agent %s] Server tick rate changed: %.1f TPS (frozen=%v)", a.cfg.Name, tickRate, isFrozen)

	if tickRate > 0 {
		a.serverTickRateBits.Store(math.Float32bits(tickRate))
	}

	if setter, ok := a.moveExec.(tickRateSetter); ok {
		setter.SetTickRate(tickRate)
	}

	return nil
}

// worldPacketHandlers returns packet handlers for world packets when using mc-agent world.
// These handlers use the version handler to parse packets and feed data to the mc-agent world manager.
func (a *agent) worldPacketHandlers() []bot.PacketHandler {
	// Only register handlers when using mc-agent world with version handler
	if a.versionHandler == nil || a.mcAgentWorld == nil {
		a.logf("[Agent %s] worldPacketHandlers: NOT registering (versionHandler=%v, mcAgentWorld=%v)",
			a.cfg.Name, a.versionHandler != nil, a.mcAgentWorld != nil)
		return nil
	}

	a.logf("[Agent %s] worldPacketHandlers: Registering world packet handlers", a.cfg.Name)
	worldHandler := a.versionHandler.Play().World()

	chunkPacketID := a.packetMgr.GetClientboundPacketID("ClientboundMapChunk")
	blockUpdateID := a.packetMgr.GetClientboundPacketID("ClientboundBlockUpdate")
	a.logf("[Agent %s] Registering chunk handler for packet ID %d", a.cfg.Name, chunkPacketID)
	a.logf("[Agent %s] Registering block update handler for packet ID %d", a.cfg.Name, blockUpdateID)

	handlers := []bot.PacketHandler{
		{
			ID:       chunkPacketID,
			Priority: 50, // Higher priority than other handlers to process chunk data first
			F: func(p pk.Packet) error {
				a.logf("[Agent %s] Received ClientboundLevelChunkWithLight packet", a.cfg.Name)
				chunkX, chunkZ, data, err := worldHandler.ParseChunkData(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse chunk data: %v", a.cfg.Name, err)
					return nil // Don't fail on parse errors
				}
				a.logf("[Agent %s] Loaded chunk at (%d, %d), data size: %d", a.cfg.Name, chunkX, chunkZ, len(data))
				if err := a.mcAgentWorld.HandleChunkLoad(chunkX, chunkZ, data); err != nil {
					return err
				}
				if light, lerr := worldHandler.ParseChunkLight(p); lerr != nil {
					a.logf("[Agent %s] Warning: failed to parse chunk light: %v", a.cfg.Name, lerr)
				} else {
					a.mcAgentWorld.HandleChunkLight(chunkX, chunkZ, light)
				}
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundForgetLevelChunk"),
			Priority: 50,
			F: func(p pk.Packet) error {
				chunkX, chunkZ, err := worldHandler.ParseUnloadChunk(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse unload chunk: %v", a.cfg.Name, err)
					return nil
				}
				return a.mcAgentWorld.HandleChunkUnload(chunkX, chunkZ)
			},
		},
		{
			ID:       blockUpdateID,
			Priority: 50,
			F: func(p pk.Packet) error {
				x, y, z, blockStateID, err := worldHandler.ParseBlockUpdate(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse blocks update: %v", a.cfg.Name, err)
					return nil // Ignore parse errors
				}
				a.logf("[Agent %s] Block update at (%d, %d, %d) -> state %d", a.cfg.Name, x, y, z, blockStateID)
				a.mcAgentWorld.HandleBlockUpdate(x, y, z, blockStateID)
				if a.hpaUpdateHandler != nil {
					a.hpaUpdateHandler.OnBlockChange(models.V3{X: float64(x), Y: float64(y), Z: float64(z)})
				}
				a.notifyNavigationWorldChange(models.ChunkPos{X: int32(x) >> 4, Z: int32(z) >> 4})
				// A real-time, post-load block change this agent's own
				// connection just observed — keeps world memory accurate
				// regardless of what caused the change (see
				// observeBlockChange's own doc comment).
				a.observeBlockChange(int(x), int(y), int(z), uint32(blockStateID))
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundSectionBlocksUpdate"),
			Priority: 50,
			F: func(p pk.Packet) error {
				_, blocks, err := worldHandler.ParseSectionBlocksUpdate(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse section blocks update: %v", a.cfg.Name, err)
					return nil // Ignore parse errors
				}
				a.mcAgentWorld.HandleSectionBlocksUpdate(blocks)
				changedPositions := make([]models.V3, 0, len(blocks))
				for _, block := range blocks {
					changedPositions = append(changedPositions, models.V3{X: float64(block.X), Y: float64(block.Y), Z: float64(block.Z)})
					a.notifyNavigationWorldChange(models.ChunkPos{X: int32(block.X) >> 4, Z: int32(block.Z) >> 4})
				}
				if a.hpaUpdateHandler != nil {
					a.hpaUpdateHandler.OnMultipleBlockChanges(changedPositions)
				}
				for _, b := range blocks {
					a.observeBlockChange(int(b.X), int(b.Y), int(b.Z), uint32(b.BlockStateID))
				}
				return nil
			},
		},
		{
			// ChunkBatchFinished: Server signals end of a chunk batch, client must acknowledge
			// to receive more chunks. Required in 1.20.2+ or server stops sending chunks.
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundChunkBatchFinished"),
			Priority: 50,
			F: func(p pk.Packet) error {
				// Increment batch counter
				a.chunkBatchCount++

				// Send acknowledgment immediately
				if err := worldHandler.SendChunkBatchReceived(a.client.Conn(), a.chunkBatchCount); err != nil {
					a.logf("[Agent %s] Error sending chunk batch acknowledgement: %v", a.cfg.Name, err)
					return nil // Don't fail on ack errors
				}

				// Log progress periodically
				if int(a.chunkBatchCount)%10 == 0 || int(a.chunkBatchCount) <= 3 {
					a.logf("[Agent %s] Acknowledged %d chunk batches", a.cfg.Name, int(a.chunkBatchCount))
				}
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundDifficulty"),
			Priority: 50,
			F: func(p pk.Packet) error {
				difficulty, locked, err := worldHandler.ParseDifficulty(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse difficulty: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.SetDifficulty(difficulty, locked)
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundInitializeWorldBorder"),
			Priority: 50,
			F: func(p pk.Packet) error {
				b, err := worldHandler.ParseInitializeWorldBorder(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse initialize world border: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.SetWorldBorder(b)
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundWorldBorderCenter"),
			Priority: 50,
			F: func(p pk.Packet) error {
				x, z, err := worldHandler.ParseWorldBorderCenter(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse world border center: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.SetWorldBorderCenter(x, z)
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundWorldBorderSize"),
			Priority: 50,
			F: func(p pk.Packet) error {
				diameter, err := worldHandler.ParseWorldBorderSize(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse world border size: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.SetWorldBorderSize(diameter)
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundWorldBorderLerpSize"),
			Priority: 50,
			F: func(p pk.Packet) error {
				oldD, newD, speed, err := worldHandler.ParseWorldBorderLerpSize(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse world border lerp size: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.SetWorldBorderLerpSize(oldD, newD, speed)
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundWorldBorderWarningDelay"),
			Priority: 50,
			F: func(p pk.Packet) error {
				warningTimeTicks, err := worldHandler.ParseWorldBorderWarningDelay(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse world border warning delay: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.SetWorldBorderWarningDelay(warningTimeTicks)
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundWorldBorderWarningReach"),
			Priority: 50,
			F: func(p pk.Packet) error {
				warningBlocks, err := worldHandler.ParseWorldBorderWarningDistance(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse world border warning distance: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.SetWorldBorderWarningDistance(warningBlocks)
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundChunkBiomes"),
			Priority: 50,
			F: func(p pk.Packet) error {
				updates, err := worldHandler.ParseChunkBiomes(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse chunk biomes: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.HandleChunkBiomesUpdate(updates)
				return nil
			},
		},
		{
			ID:       a.packetMgr.GetClientboundPacketID("ClientboundUpdateLight"),
			Priority: 50,
			F: func(p pk.Packet) error {
				chunkX, chunkZ, light, err := worldHandler.ParseLightUpdate(p)
				if err != nil {
					a.logf("[Agent %s] Warning: failed to parse light update: %v", a.cfg.Name, err)
					return nil
				}
				a.mcAgentWorld.HandleChunkLight(chunkX, chunkZ, light)
				return nil
			},
		},
	}

	a.logf("[Agent %s] worldPacketHandlers: Returning %d world packet handlers", a.cfg.Name, len(handlers))
	return handlers
}
