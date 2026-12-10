// Package v1_21_4 provides version-specific packet handling for Minecraft 1.21.4.
package v1_21_4

import (
	"bytes"
	"fmt"
	"log/slog"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/reallyoldfogie/mc-agent/handler_versions/common"
	"github.com/reallyoldfogie/mc-agent/models"
	agent_models "github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/utils"
	"github.com/reallyoldfogie/mc-protocol-go/data/1.21.4/basetypes"
	cb "github.com/reallyoldfogie/mc-protocol-go/data/1.21.4/play/clientbound"
	sb "github.com/reallyoldfogie/mc-protocol-go/data/1.21.4/play/serverbound"
	protocol_models "github.com/reallyoldfogie/mc-protocol-go/models"
)

const (
	// Version is the Minecraft version string
	Version = "1.21.4"
	// ProtocolVersion is the protocol version number
	ProtocolVersion = 769
)

// Handler implements models.VersionHandler for Minecraft 1.21.4.
type Handler struct {
	packetMgr protocol_models.PacketMgr
	logger    *slog.Logger

	// Sub-handlers (lazily initialized)
	loginHandler  *loginHandler
	configHandler *configurationHandler
	playHandler   *playHandler
}

// NewHandler creates a new version handler for 1.21.4.
// The packetMgr parameter should be the mc-protocol-go PacketMgr for 1.21.4.
func NewHandler(packetMgr protocol_models.PacketMgr, logger *slog.Logger) *Handler {
	logger = utils.SafeLogger(logger)
	return &Handler{
		packetMgr: packetMgr,
		logger:    logger,
	}
}

// Version returns the Minecraft version string.
func (h *Handler) Version() string {
	return Version
}

// ProtocolVersion returns the protocol version number.
func (h *Handler) ProtocolVersion() uint {
	return ProtocolVersion
}

// PacketMgr returns the underlying packet manager.
func (h *Handler) PacketMgr() protocol_models.PacketMgr {
	return h.packetMgr
}

// Login returns the login phase handler.
func (h *Handler) Login() models.LoginHandler {
	if h.loginHandler == nil {
		h.loginHandler = &loginHandler{packetMgr: h.packetMgr, logger: h.logger}
	}
	return h.loginHandler
}

// Configuration returns the configuration phase handler.
func (h *Handler) Configuration() models.ConfigurationHandler {
	if h.configHandler == nil {
		h.configHandler = &configurationHandler{packetMgr: h.packetMgr, logger: h.logger}
	}
	return h.configHandler
}

// Play returns the play phase handler.
func (h *Handler) Play() models.PlayHandler {
	if h.playHandler == nil {
		h.playHandler = &playHandler{packetMgr: h.packetMgr, logger: h.logger}
	}
	return h.playHandler
}

// loginHandler is implemented in login.go

// configurationHandler is implemented in configuration.go

// playHandler implements models.PlayHandler for 1.21.4.
type playHandler struct {
	packetMgr protocol_models.PacketMgr
	logger    *slog.Logger

	// Sub-handlers (lazily initialized)
	movement   *movementHandler
	entities   *entityHandler
	containers *containerHandler
	chat       *chatHandler
	world      *worldHandler
	actions    *actionHandler
	lifecycle  *lifecycleHandler
}

func (p *playHandler) Lifecycle() models.LifecycleHandler {
	if p.lifecycle == nil {
		p.lifecycle = &lifecycleHandler{packetMgr: p.packetMgr, logger: p.logger}
	}
	return p.lifecycle
}

func (p *playHandler) Movement() models.MovementHandler {
	if p.movement == nil {
		p.movement = &movementHandler{packetMgr: p.packetMgr, logger: p.logger}
	}
	return p.movement
}

func (p *playHandler) Entities() models.EntityHandler {
	if p.entities == nil {
		p.entities = &entityHandler{packetMgr: p.packetMgr, logger: p.logger}
	}
	return p.entities
}

func (p *playHandler) Containers() models.ContainerHandler {
	if p.containers == nil {
		p.containers = &containerHandler{packetMgr: p.packetMgr, logger: p.logger}
	}
	return p.containers
}

func (p *playHandler) Chat() models.ChatHandler {
	if p.chat == nil {
		p.chat = &chatHandler{packetMgr: p.packetMgr, logger: p.logger}
	}
	return p.chat
}

func (p *playHandler) World() models.WorldHandler {
	if p.world == nil {
		p.world = &worldHandler{packetMgr: p.packetMgr, logger: p.logger}
	}
	return p.world
}

func (p *playHandler) Actions() models.ActionHandler {
	if p.actions == nil {
		p.actions = &actionHandler{packetMgr: p.packetMgr, logger: p.logger}
	}
	return p.actions
}

// SendClientInformation sends client settings/information.
// In 1.21.4+, CommonSettings has 9 fields (including ParticleStatus).
func (p *playHandler) SendClientInformation(conn models.PacketWriter, info models.ClientInfo) error {
	pkt := basetypes.NewCommonSettings()
	pkt.SetPacketID(int32(p.packetMgr.GetServerboundPacketID("ServerboundCommonSettings")))
	pkt.Locale = pk.String(info.Locale)
	pkt.ViewDistance = pk.Byte(info.ViewDistance)
	pkt.ChatFlags = pk.VarInt(info.ChatMode)
	pkt.ChatColors = pk.Boolean(info.ChatColors)
	pkt.SkinParts = pk.UnsignedByte(info.DisplayedSkinParts)
	pkt.MainHand = pk.VarInt(info.MainHand)
	pkt.EnableTextFiltering = pk.Boolean(info.EnableTextFiltering)
	pkt.EnableServerListing = pk.Boolean(info.AllowServerListings)
	pkt.ParticleStatus = basetypes.CommonSettingsParticleStatus{Value: "all"} // Default to "all"

	if err := conn.WritePacket(pkt.Marshal()); err != nil {
		return common.ErrPacketSend{PacketName: "CommonSettings", Cause: err}
	}
	return nil
}

// SendCustomPayload sends a custom payload packet (plugin channels).
func (p *playHandler) SendCustomPayload(conn models.PacketWriter, channel string, payload string) error {
	pkt := sb.NewCustomPayload()
	pkt.Channel = pk.String(channel)
	var buf bytes.Buffer
	if _, err := pk.String(payload).WriteTo(&buf); err != nil {
		return common.ErrPacketSend{PacketName: "CustomPayload", Cause: err}
	}
	pkt.Data = protocol_models.RestBuffer{Data: buf.Bytes()}

	if err := conn.WritePacket(pkt.Marshal()); err != nil {
		return common.ErrPacketSend{PacketName: "CustomPayload", Cause: err}
	}
	return nil
}

// SendCustomPayloadRaw sends a custom payload packet whose data is an
// arbitrary, already-encoded byte payload (see the interface doc comment on
// models.PlayHandler for why this differs from SendCustomPayload).
func (p *playHandler) SendCustomPayloadRaw(conn models.PacketWriter, channel string, data []byte) error {
	pkt := sb.NewCustomPayload()
	pkt.Channel = pk.String(channel)
	pkt.Data = protocol_models.RestBuffer{Data: data}

	if err := conn.WritePacket(pkt.Marshal()); err != nil {
		return common.ErrPacketSend{PacketName: "CustomPayload", Cause: err}
	}
	return nil
}

// ParseCustomPayload parses a ClientboundCustomPayload packet, returning the
// channel identifier and the raw, unparsed payload bytes.
func (p *playHandler) ParseCustomPayload(pkt pk.Packet) (channel string, data []byte, err error) {
	custom := cb.NewCustomPayload()
	if err = custom.Scan(pkt); err != nil {
		return "", nil, common.ErrPacketParse{PacketName: "CustomPayload", Cause: err}
	}
	return string(custom.Channel), custom.Data.Data, nil
}

// ParseLogin parses the ClientboundLogin packet to extract entity ID.
func (p *playHandler) ParseLogin(pkt pk.Packet) (entityID int32, gameMode agent_models.GameMode, dimensionTypeID int32, dimensionName string, err error) {
	login := cb.NewLogin()
	if err = login.Scan(pkt); err != nil {
		return 0, agent_models.GameModeSurvival, 0, "", common.ErrPacketParse{PacketName: "Login", Cause: err}
	}
	return int32(login.EntityId), agent_models.ParseGameModeString(login.WorldState.Gamemode.Value), int32(login.WorldState.Dimension), string(login.WorldState.Name), nil
}

// ParseRespawn parses the ClientboundRespawn packet to extract the
// destination dimension. Sent whenever the local player's dimension
// changes (portal use, /execute in); unlike Login this carries no new
// entity ID.
func (p *playHandler) ParseRespawn(pkt pk.Packet) (dimensionTypeID int32, dimensionName string, err error) {
	respawn := cb.NewRespawn()
	if err = respawn.Scan(pkt); err != nil {
		return 0, "", common.ErrPacketParse{PacketName: "Respawn", Cause: err}
	}
	return int32(respawn.WorldState.Dimension), string(respawn.WorldState.Name), nil
}

// ParseClientboundAbilities parses a ClientboundAbilities packet.
func (p *playHandler) ParseClientboundAbilities(pkt pk.Packet) (abilities agent_models.PlayerAbilities, err error) {
	abilitiesPkt := cb.NewAbilities()
	if err = abilitiesPkt.Scan(pkt); err != nil {
		return agent_models.PlayerAbilities{}, common.ErrPacketParse{PacketName: "Abilities", Cause: err}
	}
	invulnerable, flying, allowFlying, creativeMode := agent_models.DecodePlayerAbilitiesFlags(byte(abilitiesPkt.Flags))
	return agent_models.PlayerAbilities{
		Invulnerable: invulnerable,
		Flying:       flying,
		AllowFlying:  allowFlying,
		CreativeMode: creativeMode,
		FlySpeed:     float32(abilitiesPkt.FlyingSpeed),
		WalkSpeed:    float32(abilitiesPkt.WalkingSpeed),
	}, nil
}

// ParseSound parses a ClientboundSound packet.
func (p *playHandler) ParseSound(pkt pk.Packet) (soundID, category int32, x, y, z int32, volume, pitch float32, seed int64, err error) {
	var (
		soundIDVar          pk.VarInt
		categoryVar         pk.VarInt
		xVar, yVar, zVar    pk.Int
		volumeVar, pitchVar pk.Float
		seedVar             pk.Long
	)
	if err = pkt.Scan(&soundIDVar, &categoryVar, &xVar, &yVar, &zVar, &volumeVar, &pitchVar, &seedVar); err != nil {
		return 0, 0, 0, 0, 0, 0, 0, 0, common.ErrPacketParse{PacketName: "Sound", Cause: err}
	}
	return int32(soundIDVar), int32(categoryVar), int32(xVar), int32(yVar), int32(zVar), float32(volumeVar), float32(pitchVar), int64(seedVar), nil
}

// ParseViewDistance parses a ClientboundSetChunkCacheRadius packet.
func (p *playHandler) ParseViewDistance(pkt pk.Packet) (viewDistance int32, err error) {
	var vd pk.VarInt
	if err = pkt.Scan(&vd); err != nil {
		return 0, common.ErrPacketParse{PacketName: "SetChunkCacheRadius", Cause: err}
	}
	return int32(vd), nil
}

// ParseSimulationDistance parses a ClientboundSetSimulationDistance packet.
func (p *playHandler) ParseSimulationDistance(pkt pk.Packet) (simulationDistance int32, err error) {
	var sd pk.VarInt
	if err = pkt.Scan(&sd); err != nil {
		return 0, common.ErrPacketParse{PacketName: "SetSimulationDistance", Cause: err}
	}
	return int32(sd), nil
}

// ParseDisconnect parses a play-phase ClientboundKickDisconnect packet.
// Reason is an AnonymousNBT text component (not a plain string, as of the
// protocol's 1.20.3+ text-component migration), same as
// configurationHandler.ParseDisconnect already handles correctly for the
// configuration-phase Disconnect packet - see extractNBTString (chat.go)
// for how "text" vs "translate" compounds are resolved.
func (p *playHandler) ParseDisconnect(pkt pk.Packet) (reason string, err error) {
	kick := cb.NewKickDisconnect()
	if err = kick.Scan(pkt); err != nil {
		return "", common.ErrPacketParse{PacketName: "KickDisconnect", Cause: err}
	}
	return extractNBTString(kick.Reason), nil
}

// ParseGameEvent parses a ClientboundGameStateChange packet (Game Event in 1.20 and earlier).
func (p *playHandler) ParseGameEvent(pkt pk.Packet) (eventType int, x, y, z, value float64, err error) {
	gameStateChange := cb.NewGameStateChange()
	if err = gameStateChange.Scan(pkt); err != nil {
		return 0, 0, 0, 0, 0, common.ErrPacketParse{PacketName: "GameStateChange", Cause: err}
	}

	return int(gameStateChange.Reason), 0, 0, 0, float64(gameStateChange.GameMode), nil
}

// ParseUpdateRecipes parses a ClientboundDeclareRecipes packet for 1.21.4.
// Uses protocol structs to parse property sets and stonecutter recipes.
func (p *playHandler) ParseUpdateRecipes(pkt pk.Packet) (*agent_models.UpdateRecipesPayload, error) {
	declareRecipes := cb.NewDeclareRecipes()
	if err := declareRecipes.Scan(pkt); err != nil {
		return nil, common.ErrPacketParse{PacketName: "DeclareRecipes", Cause: fmt.Errorf("failed to scan packet: %w", err)}
	}
	var payload agent_models.UpdateRecipesPayload

	// Parse property sets (recipes)
	recipes := declareRecipes.Recipes.Get()
	for _, recipe := range recipes {
		items := recipe.Items.Get()
		var itemList []int32
		for _, itemID := range items {
			itemList = append(itemList, int32(itemID))
		}
		payload.PropertySets = append(payload.PropertySets, agent_models.PropertySet{
			ID:    string(recipe.Name),
			Items: itemList,
		})
	}

	// Parse stonecutter entries
	stonecutterRecipes := declareRecipes.StoneCutterRecipes.Get()
	for _, recipe := range stonecutterRecipes {
		// Convert IDSet to SlotDisplay
		var input agent_models.SlotDisplay
		if recipe.Input.IsTagList {
			// Tag representation - not used in recipe inputs
			input = agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeEmpty}
		} else {
			// IDs list representation
			idsAry := recipe.Input.IDs.Get()
			if idsAry != nil {
				idsLength := len(idsAry)
				switch idsLength {
				case 0:
					input = agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeEmpty}
				case 1:
					input = agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeItem, Item: &agent_models.SlotDisplayItem{ItemID: int32(idsAry[0])}}
				default:
					// Multiple items - create composite
					options := make([]agent_models.SlotDisplay, idsLength)
					for optIdx, itemID := range idsAry {
						options[optIdx] = agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeItem, Item: &agent_models.SlotDisplayItem{ItemID: int32(itemID)}}
					}
					input = agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeComposite, Composite: options}
				}
			}
		}

		// Convert protocol SlotDisplay to agent model
		result := p.convertProtocolSlotDisplay(recipe.SlotDisplay)

		payload.StonecutterEntries = append(payload.StonecutterEntries, agent_models.StonecutterEntry{
			Input:   input,
			Results: []agent_models.SlotDisplay{result},
		})
	}

	return &payload, nil
}

// convertProtocolSlotDisplay converts protocol SlotDisplay to agent model SlotDisplay.
func (p *playHandler) convertProtocolSlotDisplay(slot cb.SlotDisplay) agent_models.SlotDisplay {
	switch slot.Type.Value {
	case "empty", "any_fuel":
		return agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeEmpty}
	case "item":
		if itemID, ok := slot.Data.(*pk.VarInt); ok && itemID != nil {
			return agent_models.SlotDisplay{
				Type: agent_models.SlotDisplayTypeItem,
				Item: &agent_models.SlotDisplayItem{ItemID: int32(*itemID)},
			}
		}
		return agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeEmpty}
	case "item_stack":
		if slotData, ok := slot.Data.(*basetypes.Slot); ok && slotData != nil && slotData.ItemCount > 0 {
			return agent_models.SlotDisplay{
				Type: agent_models.SlotDisplayTypeItem,
				Item: &agent_models.SlotDisplayItem{ItemID: int32(slotData.ItemCount)},
			}
		}
		return agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeEmpty}
	case "with_remainder":
		if wrData, ok := slot.Data.(*cb.SlotDisplayDataWithRemainder); ok && wrData != nil {
			ingredient := p.convertProtocolSlotDisplay(wrData.Input)
			remainder := p.convertProtocolSlotDisplay(wrData.Remainder)
			return agent_models.SlotDisplay{
				Type: agent_models.SlotDisplayTypeWithRemainder,
				WithRemainder: &agent_models.SlotDisplayWithRemainder{
					Ingredient: ingredient,
					Remainder:  remainder,
				},
			}
		}
		return agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeEmpty}
	default:
		return agent_models.SlotDisplay{Type: agent_models.SlotDisplayTypeEmpty}
	}
}

// BuildPlayerInfoPacket builds a PlayerInfo packet for replay recording (v1.21.4).
func (p *playHandler) BuildPlayerInfoPacket(uuid [16]byte, name string, properties []models.ProfileProperty) (int32, []byte, error) {
	action := cb.PlayerInfoActionBitflags{}
	action.SetAddPlayer(true)
	action.SetUpdateGameMode(true)
	action.SetUpdateListed(true)
	action.SetUpdateLatency(true)

	props := make([]basetypes.GameProfilePropertiesArrayType, 0, len(properties))
	for _, prop := range properties {
		if prop.Name == "" || prop.Value == "" {
			continue
		}
		var sig protocol_models.Option[pk.String]
		if prop.Signature != "" {
			sigVal := pk.String(prop.Signature)
			sig = protocol_models.Option[pk.String]{Has: true, Val: &sigVal}
		}
		props = append(props, basetypes.GameProfilePropertiesArrayType{
			Name:      pk.String(prop.Name),
			Value:     pk.String(prop.Value),
			Signature: sig,
		})
	}
	profile := basetypes.GameProfile{
		Name: pk.String(name),
	}
	profile.Properties.Ary.Ary = props

	entry := cb.PlayerInfoDataArrayType{
		Uuid:         pk.UUID(uuid),
		Player:       &profile,
		Gamemode:     ptrVarInt(0),
		Listed:       ptrVarInt(1),
		Latency:      ptrVarInt(0),
		ChatSession:  &protocol_models.Void{},
		ListPriority: &protocol_models.Void{},
		ShowHat:      &protocol_models.Void{},
		DisplayName:  &protocol_models.Void{},
	}

	data := protocol_models.Array[pk.VarInt, cb.PlayerInfoDataArrayType]{
		Ary: protocol_models.Ary[pk.VarInt]{Ary: []cb.PlayerInfoDataArrayType{entry}},
	}
	ctx := protocol_models.NewParentContext()
	ctx.SetField("action/add_player", action.AddPlayer)
	ctx.SetField("action/initialize_chat", action.InitializeChat)
	ctx.SetField("action/update_game_mode", action.UpdateGameMode)
	ctx.SetField("action/update_listed", action.UpdateListed)
	ctx.SetField("action/update_latency", action.UpdateLatency)
	ctx.SetField("action/update_display_name", action.UpdateDisplayName)
	ctx.SetField("action/update_list_order", action.UpdateListOrder)
	ctx.SetField("action/update_hat", action.UpdateHat)
	data.SetParentContext(ctx)

	pkt := cb.NewPlayerInfo()
	pkt.Action = action
	pkt.Data = data
	packetID := int32(pkt.PacketID())
	packetData := pkt.Marshal().Data

	return packetID, packetData, nil
}

// BuildSpawnEntityPacket builds a SpawnEntity packet for replay recording (v1.21.4).
// Uses separate velocity X/Y/Z fields (i16).
func (p *playHandler) BuildSpawnEntityPacket(entityID int32, uuid [16]byte, entityType int32, x, y, z float64, yaw, pitch int8, objectData int32, velX, velY, velZ float64) (int32, []byte, error) {
	pkt := cb.NewSpawnEntity()
	pkt.EntityId = pk.VarInt(entityID)
	pkt.ObjectUUID = pk.UUID(uuid)
	pkt.Type = pk.VarInt(entityType)
	pkt.X = pk.Double(x)
	pkt.Y = pk.Double(y)
	pkt.Z = pk.Double(z)
	pkt.Pitch = pk.Byte(pitch)
	pkt.Yaw = pk.Byte(yaw)
	pkt.HeadPitch = pk.Byte(yaw)
	pkt.ObjectData = pk.VarInt(objectData)
	pkt.Velocity.X = pk.Short(int16(velX * 8000))
	pkt.Velocity.Y = pk.Short(int16(velY * 8000))
	pkt.Velocity.Z = pk.Short(int16(velZ * 8000))
	packetID := int32(pkt.PacketID())
	packetData := pkt.Marshal().Data
	return packetID, packetData, nil
}

// BuildEntityEquipmentPacket builds an EntityEquipment packet for replay recording (v1.21.4).
func (p *playHandler) BuildEntityEquipmentPacket(entityID int32, slot models.EquipmentSlotType, itemID int32, count int32) (int32, []byte, error) {
	pkt := cb.NewEntityEquipment()
	pkt.EntityId = pk.VarInt(entityID)

	entry := cb.EntityEquipmentEquipmentsEntry{
		Slot: pk.Byte(slot),
	}
	if count > 0 {
		entry.Item.ItemCount = pk.VarInt(count)
		entry.Item.UnnamedType0001 = &basetypes.SlotUnnamedType0001Default{
			ItemId:                pk.VarInt(itemID),
			AddedComponentCount:   0,
			RemovedComponentCount: 0,
		}
	} else {
		entry.Item.ItemCount = 0
		entry.Item.UnnamedType0001 = &protocol_models.Void{}
	}

	pkt.Equipments.Values = []*cb.EntityEquipmentEquipmentsEntry{&entry}

	packetID := int32(pkt.PacketID())
	packetData := pkt.Marshal().Data
	return packetID, packetData, nil
}

func ptrVarInt(v int32) *pk.VarInt {
	val := pk.VarInt(v)
	return &val
}

// ExtractPlayerInfoProperties extracts game profile properties from a PlayerInfo packet (v1.21.4).
func (p *playHandler) ExtractPlayerInfoProperties(packet pk.Packet) []models.ProfileProperty {
	// Create a new PlayerInfo packet and scan the raw packet data
	playerInfoPkt := cb.NewPlayerInfo()
	if err := playerInfoPkt.Scan(packet); err != nil {
		return nil
	}

	data := playerInfoPkt.GetData()
	dataEntries := data.Get()
	if len(dataEntries) == 0 {
		return nil
	}

	// Get first entry's GameProfile
	firstEntry := dataEntries[0]
	if firstEntry.Player == nil {
		return nil
	}

	gp, ok := firstEntry.Player.(*basetypes.GameProfile)
	if !ok || gp == nil {
		return nil
	}

	// Extract properties
	gpProps := gp.Properties.Get()
	props := make([]models.ProfileProperty, 0, len(gpProps))
	for _, prop := range gpProps {
		name := string(prop.Name)
		value := string(prop.Value)
		if name == "" || value == "" {
			continue
		}
		profileProp := models.ProfileProperty{Name: name, Value: value}
		if prop.Signature.Has && prop.Signature.Val != nil {
			profileProp.Signature = string(*prop.Signature.Val)
		}
		props = append(props, profileProp)
	}
	return props
}

// ParsePlayerInfo parses a complete PlayerInfo packet and extracts all entries and action data (v1.21.4).
func (p *playHandler) ParsePlayerInfo(packet pk.Packet) (*models.PlayerInfoUpdate, error) {
	playerInfoPkt := cb.NewPlayerInfo()
	if err := playerInfoPkt.Scan(packet); err != nil {
		return nil, fmt.Errorf("failed to scan PlayerInfo packet: %w", err)
	}

	action := playerInfoPkt.GetAction()
	dataEntries := playerInfoPkt.GetData().Get()
	update := &models.PlayerInfoUpdate{
		Action:  uint8(action.UnsignedByte),
		Entries: make([]models.PlayerInfoEntry, 0, len(dataEntries)),
	}

	for _, entry := range dataEntries {
		infoEntry := models.PlayerInfoEntry{
			UUID: [16]byte(entry.Uuid),
		}

		if action.AddPlayer() && entry.Player != nil {
			infoEntry.AddPlayer = true
			if gameProfile, ok := entry.Player.(*basetypes.GameProfile); ok && gameProfile != nil {
				infoEntry.Name = string(gameProfile.Name)
				gameProfileProperties := gameProfile.Properties.Get()
				infoEntry.Properties = make([]models.ProfileProperty, 0, len(gameProfileProperties))
				for _, property := range gameProfileProperties {
					propertyName := string(property.Name)
					propertyValue := string(property.Value)
					if propertyName == "" || propertyValue == "" {
						continue
					}
					profileProperty := models.ProfileProperty{Name: propertyName, Value: propertyValue}
					if property.Signature.Has && property.Signature.Val != nil {
						profileProperty.Signature = string(*property.Signature.Val)
					}
					infoEntry.Properties = append(infoEntry.Properties, profileProperty)
				}
			}
		}

		if action.UpdateGameMode() && entry.Gamemode != nil {
			if gameModeValue, ok := entry.Gamemode.(*pk.VarInt); ok && gameModeValue != nil {
				gameMode := int32(*gameModeValue)
				infoEntry.GameMode = &gameMode
			}
		}

		if action.UpdateListed() && entry.Listed != nil {
			if listedValue, ok := entry.Listed.(*pk.VarInt); ok && listedValue != nil {
				listed := *listedValue != 0
				infoEntry.Listed = &listed
			}
		}

		if action.UpdateLatency() && entry.Latency != nil {
			if latencyValue, ok := entry.Latency.(*pk.VarInt); ok && latencyValue != nil {
				latency := int32(*latencyValue)
				infoEntry.Latency = &latency
			}
		}

		update.Entries = append(update.Entries, infoEntry)
	}

	return update, nil
}

// ParseTeams parses a complete Teams (scoreboard) packet — see
// models.TeamsUpdate's own doc comment. This version's generated packet
// represents Mode as a raw byte (0=add,1=remove,2=change,3=join,4=leave)
// and splits the add/change variant into separate top-level switch
// fields (Name/FriendlyFire/NameTagVisibility/...) rather than one
// bundled struct — see handler_versions/v1_21_11/handler.go's own
// ParseTeams for the newer, bundled shape later versions use.
func (p *playHandler) ParseTeams(packet pk.Packet) (*models.TeamsUpdate, error) {
	teamsPkt := cb.NewTeams()
	if err := teamsPkt.Scan(packet); err != nil {
		return nil, fmt.Errorf("failed to scan Teams packet: %w", err)
	}
	update := &models.TeamsUpdate{Team: string(teamsPkt.Team)}
	switch int8(teamsPkt.Mode) {
	case 0:
		update.Mode = "add"
		if flags, ok := teamsPkt.FriendlyFire.(*pk.Byte); ok {
			update.FriendlyFire = byte(*flags)&0x01 != 0
		}
		if players, ok := teamsPkt.Players.(*cb.TeamsPlayers0); ok {
			for _, name := range players.Get() {
				update.Players = append(update.Players, string(name))
			}
		}
	case 1:
		update.Mode = "remove"
	case 2:
		update.Mode = "change"
		if flags, ok := teamsPkt.FriendlyFire.(*pk.Byte); ok {
			update.FriendlyFire = byte(*flags)&0x01 != 0
		}
	case 3:
		update.Mode = "join"
		if players, ok := teamsPkt.Players.(*cb.TeamsPlayers3); ok {
			for _, name := range players.Get() {
				update.Players = append(update.Players, string(name))
			}
		}
	case 4:
		update.Mode = "leave"
		if players, ok := teamsPkt.Players.(*cb.TeamsPlayers4); ok {
			for _, name := range players.Get() {
				update.Players = append(update.Players, string(name))
			}
		}
	}
	return update, nil
}

// entityHandler is implemented in entities.go

// containerHandler is implemented in containers.go

// chatHandler is implemented in chat.go

// worldHandler is implemented in world.go
