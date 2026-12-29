package agent

import (
	mcworld "github.com/reallyoldfogie/mc-agent/world"
	protocol_models "github.com/reallyoldfogie/mc-protocol-go/models"
)

// dimensionHeightFromNBT extracts a "minecraft:dimension_type" registry
// entry's min_y/height NBT fields (both TAG_Int) and returns the
// equivalent world-Y bounds [minY, maxY] (maxY = min_y + height - 1). ok
// is false if nbt is nil or either field is missing/not an int - callers
// should keep the Overworld's default bounds in that case rather than
// treating it as an error.
func dimensionHeightFromNBT(nbt *protocol_models.NBTCompound) (minY, maxY int32, ok bool) {
	if nbt == nil {
		return 0, 0, false
	}

	minYVal, found := nbt.Get("min_y")
	if !found {
		return 0, 0, false
	}
	minYInt, isInt := minYVal.(*protocol_models.NBTInt)
	if !isInt {
		return 0, 0, false
	}

	heightVal, found := nbt.Get("height")
	if !found {
		return 0, 0, false
	}
	heightInt, isInt := heightVal.(*protocol_models.NBTInt)
	if !isInt {
		return 0, 0, false
	}

	return minYInt.Value, minYInt.Value + heightInt.Value - 1, true
}

// getDimensionHeightBounds looks up the active dimension's world-Y build
// height range [minY, maxY] from the "minecraft:dimension_type" registry
// the server sent during configuration. The server always sends each
// entry's full NBT (min_y/height included) because mc-bot-go answers
// SelectKnownPacks with no known packs, so nothing is assumed locally.
//
// The registry is keyed by dimension TYPE, which the Login/Respawn packets
// give as dimensionTypeID (the entry's index). dimensionName is the
// world's own key ("minecraft:overworld"), which only matches a type name
// for vanilla's built-in worlds - it is tried only if the ID lookup fails.
//
// This reads mc-bot-go's own Client.RegistryData() - which stores each
// entry's full NBT - rather than mc-agent's ParseRegistryData path, which
// only keeps a name->index map. ok is false if the registry hasn't
// arrived, neither lookup finds an entry, or its NBT lacks min_y/height.
func (a *agent) getDimensionHeightBounds(dimensionTypeID int32, dimensionName string) (minY, maxY int32, ok bool) {
	if a.client == nil {
		return 0, 0, false
	}
	registries := a.client.RegistryData()
	if registries == nil {
		return 0, 0, false
	}
	dimTypes, found := registries["minecraft:dimension_type"]
	if !found || dimTypes == nil {
		return 0, 0, false
	}
	if dimensionTypeID >= 0 && int(dimensionTypeID) < len(dimTypes.Entries) {
		if entry := dimTypes.Entries[dimensionTypeID]; entry != nil {
			if minY, maxY, ok := dimensionHeightFromNBT(entry.NBT); ok {
				return minY, maxY, true
			}
		}
	}
	entry, found := dimTypes.ByName[dimensionName]
	if !found || entry == nil {
		return 0, 0, false
	}
	return dimensionHeightFromNBT(entry.NBT)
}

// applyDimensionHeightBounds sets the world manager's build height range
// for the dimension the server just put the bot in (Login or Respawn),
// from the server's own registry data. Falls back to the Overworld's
// bounds if the lookup fails, rather than keeping whatever dimension's
// bounds were active before.
func (a *agent) applyDimensionHeightBounds(dimensionTypeID int32, dimensionName string) {
	if a.worldMgr == nil {
		return
	}
	if minY, maxY, ok := a.getDimensionHeightBounds(dimensionTypeID, dimensionName); ok {
		a.logf("[Agent %s] Dimension %s height bounds: %d..%d", a.cfg.Name, dimensionName, minY, maxY)
		a.worldMgr.SetHeightBounds(minY, maxY)
		return
	}
	a.logf("[Agent %s][WARN] No height bounds found for dimension %s (type %d), defaulting to the Overworld's", a.cfg.Name, dimensionName, dimensionTypeID)
	a.worldMgr.SetHeightBounds(mcworld.MIN_SECTION_Y*mcworld.SECTION_HEIGHT, (mcworld.MIN_SECTION_Y+mcworld.SECTION_COUNT)*mcworld.SECTION_HEIGHT-1)
}
