package items

import (
	"testing"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/reallyoldfogie/mc-agent/models"
	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"
	"github.com/stretchr/testify/require"
)

const (
	planksID = 36
	// A crafting table's window: result slot 0, grid 1-9, then the
	// player's main rows (10-36) and hotbar (37-45).
	tableContainerSlots = 10
	tableHotbar0        = tableContainerSlots + 27
)

func craftingTableScreen(t *testing.T) (*fakeScreenManager, *mcscreen.GenericContainer) {
	t.Helper()
	table := &mcscreen.GenericContainer{
		Type:            12,
		Slots:           make([]mcscreen.Slot, tableContainerSlots+36),
		ContainerSlots:  tableContainerSlots,
		PlayerSlotStart: tableContainerSlots,
	}
	mgr := &fakeScreenManager{
		screens:   map[int]mcscreen.Container{1: table},
		inventory: mcscreen.NewInventory(),
	}
	planks := *slotFromItemStack(models.ItemStack{ItemID: planksID, Count: 9})
	require.NoError(t, table.OnSetSlot(tableHotbar0, planks))
	require.NoError(t, mgr.inventory.OnSetSlot(int(mcscreen.HotbarSlotStart), planks))
	return mgr, table
}

func TestAdapterReadsAndWritesCraftingTableSlots(t *testing.T) {
	mgr, table := craftingTableScreen(t)
	adapter := screenManagerAdapter{manager: mgr}

	slot, ok := adapter.SlotAt(1, tableHotbar0)
	require.True(t, ok, "a crafting table's slots must be readable")
	require.Equal(t, pk.VarInt(9), slot.Count)

	require.True(t, adapter.SetSlotAt(1, 3, *slotFromItemStack(models.ItemStack{ItemID: planksID, Count: 1})))
	require.Equal(t, pk.VarInt(1), table.GetSlots()[3].Count)
}

func TestAdapterMirrorsContainerPlayerRowsIntoTheInventory(t *testing.T) {
	mgr, _ := craftingTableScreen(t)
	adapter := screenManagerAdapter{manager: mgr}
	seven := *slotFromItemStack(models.ItemStack{ItemID: planksID, Count: 7})

	require.True(t, adapter.SetSlotAt(1, tableHotbar0, seven))
	require.Equal(t, pk.VarInt(7), mgr.inventory.GetSlots()[mcscreen.HotbarSlotStart].Count, "hotbar row")

	require.True(t, adapter.SetSlotAt(1, tableContainerSlots+4, seven))
	require.Equal(t, pk.VarInt(7), mgr.inventory.GetSlots()[mcscreen.MainSlotStart+4].Count, "main row")

	// A grid slot is the table's own, not the player's: window 0's slot
	// with the same number (the 2x2 grid) must not change.
	require.True(t, adapter.SetSlotAt(1, 2, seven))
	require.Equal(t, pk.VarInt(0), mgr.inventory.GetSlots()[2].Count, "grid slot")
}

func TestAdapterMirrorsChestPlayerRowsIntoTheInventory(t *testing.T) {
	chest := &mcscreen.Chest{Slots: make([]mcscreen.Slot, 27+36), Rows: 3}
	mgr := &fakeScreenManager{
		screens:   map[int]mcscreen.Container{2: chest},
		inventory: mcscreen.NewInventory(),
	}
	adapter := screenManagerAdapter{manager: mgr}
	five := *slotFromItemStack(models.ItemStack{ItemID: planksID, Count: 5})

	require.True(t, adapter.SetSlotAt(2, 27+27, five))
	require.Equal(t, pk.VarInt(5), mgr.inventory.GetSlots()[mcscreen.HotbarSlotStart].Count)
	require.True(t, adapter.SetSlotAt(2, 0, five))
	require.Equal(t, pk.VarInt(0), mgr.inventory.GetSlots()[0].Count, "a chest slot is not a player slot")
}

// The live failure, 2026-12-31: place one plank into a crafting table's
// grid and return the rest to their slot. The window (and, through it,
// the player's inventory) must show the returned stack, because the
// server sends nothing back for a click it agrees with.
func TestPlacingOneIntoACraftingTableGridKeepsTheRestVisible(t *testing.T) {
	mgr, table := craftingTableScreen(t)
	im := NewInventoryManager(mgr).(*inventoryManager)
	im.SetWindow(1)
	planks := models.ItemStack{ItemID: planksID, Count: 9}

	require.NoError(t, im.LeftClickSlot(tableHotbar0, planks))
	require.NoError(t, im.RightClickSlot(1, models.ItemStack{}))
	require.NoError(t, im.LeftClickSlot(tableHotbar0, models.ItemStack{}))

	slots := table.GetSlots()
	require.Equal(t, pk.VarInt(1), slots[1].Count, "one plank in the grid")
	require.Equal(t, pk.VarInt(8), slots[tableHotbar0].Count, "the other eight back in their slot")
	require.True(t, im.GetCursorItem().IsEmpty())
	require.Equal(t, pk.VarInt(8), mgr.inventory.GetSlots()[mcscreen.HotbarSlotStart].Count, "window 0 agrees")

	// The next placement picks up the eight, not a stale nine.
	require.NoError(t, im.LeftClickSlot(tableHotbar0, planks))
	require.Equal(t, int32(8), int32(im.GetCursorItem().Count))
}
