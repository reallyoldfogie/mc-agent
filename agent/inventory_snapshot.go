package agent

import (
	"bytes"
	"errors"
	"io"

	"github.com/reallyoldfogie/mc-agent/inventoryobs"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"
)

// InventorySnapshot returns the player inventory in the form the RL
// observation encodes (inventoryobs), with every item and enchantment
// identified by its string id - never by a numeric registry id, which
// differs between versions. known is false until the server's first
// inventory sync has arrived (an unknown inventory must not look like an
// empty one).
func (a *agent) InventorySnapshot() (inventoryobs.Inventory, bool) {
	var inv inventoryobs.Inventory
	if a.screenMgr == nil {
		return inv, false
	}
	// mc-bot-go's screen manager counts server inventory/window updates;
	// zero means the post-join inventory sync hasn't arrived yet.
	if versioned, ok := a.screenMgr.(interface{ ServerUpdateVersion() int64 }); ok && versioned.ServerUpdateVersion() == 0 {
		return inv, false
	}
	_, itemMgr := a.getSlotInfoDeps()
	if itemMgr == nil {
		return inv, false
	}
	player := a.screenMgr.GetPlayerInventory()
	if player == nil {
		return inv, false
	}
	slots := append([]mcscreen.Slot(nil), player.GetSlots()...)
	if len(slots) <= int(mcscreen.OffHandSlot) {
		return inv, false
	}

	decoder := a.newSlotDecoder(itemMgr)
	for i := range inv.Hotbar {
		inv.Hotbar[i] = decoder.stack(slots[int(mcscreen.HotbarSlotStart)+i])
	}
	for i := range inv.Main {
		inv.Main[i] = decoder.stack(slots[int(mcscreen.MainSlotStart)+i])
	}
	for i := range inv.Armor {
		inv.Armor[i] = decoder.stack(slots[int(mcscreen.ArmorSlotStart)+i])
	}
	inv.Offhand = decoder.stack(slots[mcscreen.OffHandSlot])

	a.heldSlotMu.RLock()
	inv.Selected = int(a.heldSlot)
	a.heldSlotMu.RUnlock()
	return inv, true
}

// slotDecoder resolves one snapshot's slots to inventoryobs.Stacks.
type slotDecoder struct {
	itemMgr      models.ItemManager
	namer        models.SlotComponentNamer
	enchantments []string // minecraft:enchantment registry names by index
}

func (a *agent) newSlotDecoder(itemMgr models.ItemManager) slotDecoder {
	decoder := slotDecoder{itemMgr: itemMgr}
	if a.versionHandler != nil {
		if namer, ok := a.versionHandler.Play().Containers().(models.SlotComponentNamer); ok {
			decoder.namer = namer
		}
	}
	if a.client != nil {
		if registries := a.client.RegistryData(); registries != nil {
			if reg := registries["minecraft:enchantment"]; reg != nil {
				decoder.enchantments = make([]string, len(reg.Entries))
				for i, entry := range reg.Entries {
					decoder.enchantments[i] = entry.Name
				}
			}
		}
	}
	return decoder
}

func (d slotDecoder) stack(slot mcscreen.Slot) inventoryobs.Stack {
	if slot.Count <= 0 {
		return inventoryobs.Stack{}
	}
	stack := inventoryobs.Stack{
		ItemID: d.itemMgr.GetItemNameByID(int32(slot.ID)),
		Count:  int(slot.Count),
	}
	if stack.ItemID == "" {
		// Unknown to this version's item table: still present, encoded
		// as an unknown item rather than dropped.
		stack.ItemID = "mc-agent:unknown_item"
	}
	if d.namer == nil {
		return stack
	}
	for _, component := range slot.Components {
		name, ok := d.namer.SlotComponentName(int32(component.Type))
		if !ok {
			continue
		}
		switch name {
		case "damage", "max_damage", "enchantments", "stored_enchantments":
		default:
			continue
		}
		data, ok := componentBytes(component.Data)
		if !ok {
			continue
		}
		switch name {
		case "damage":
			if v, err := inventoryobs.ParseVarIntComponent(data); err == nil {
				stack.Damage = v
			}
		case "max_damage":
			if v, err := inventoryobs.ParseVarIntComponent(data); err == nil {
				stack.MaxDamage = v
			}
		case "enchantments":
			stack.Enchantments = d.enchantmentList(data)
		case "stored_enchantments":
			stack.StoredEnchantments = d.enchantmentList(data)
		}
	}
	return stack
}

func (d slotDecoder) enchantmentList(data []byte) []inventoryobs.Enchantment {
	raw, err := inventoryobs.ParseEnchantmentsComponent(data)
	if err != nil {
		return nil
	}
	out := make([]inventoryobs.Enchantment, 0, len(raw))
	for _, e := range raw {
		id := "mc-agent:unknown_enchantment"
		if e.RegistryIndex >= 0 && e.RegistryIndex < len(d.enchantments) {
			id = d.enchantments[e.RegistryIndex]
		}
		out = append(out, inventoryobs.Enchantment{ID: id, Level: e.Level})
	}
	return out
}

// componentBytes re-serializes a decoded component value (a generated,
// version-specific protocol type) back to its wire bytes, so the parsing
// in inventoryobs is one version-independent implementation.
func componentBytes(data any) ([]byte, bool) {
	writer, ok := data.(io.WriterTo)
	if !ok {
		return nil, false
	}
	var buf bytes.Buffer
	if _, err := writer.WriteTo(&buf); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

// EncodeInventoryObservation writes the inventory observation block
// (inventoryobs.ObservationSize values) into dst: the inventoryKnown
// flag, then the slot records. Without a synced inventory or item data
// it writes the all-zero "unknown" block.
func (a *agent) EncodeInventoryObservation(dst []float32) {
	inv, known := a.InventorySnapshot()
	var table *inventoryobs.Table
	if known {
		var err error
		table, err = a.inventoryTable()
		if err != nil {
			known = false
		}
	}
	inventoryobs.Encode(dst, inv, known, table)
}

// inventoryTable returns this version's item descriptor table, shared by
// every bot in the process (inventoryobs.SharedTable caches it). A load
// failure is logged once per agent.
func (a *agent) inventoryTable() (*inventoryobs.Table, error) {
	if a.dataBasePath == "" {
		return nil, errInventoryDataUnresolved
	}
	table, err := inventoryobs.SharedTable(a.dataBasePath, a.cfg.Version)
	if err != nil && a.inventoryTableErrLogged.CompareAndSwap(false, true) {
		a.logf("[Agent %s] inventory observation disabled: %v", a.cfg.Name, err)
	}
	return table, err
}

var errInventoryDataUnresolved = errors.New("inventory observation: mc-data-gen data path not resolved")

// The live agent fills rlenv's inventory observation block.
var _ rlenv.InventoryObservationAgent = (*agent)(nil)
