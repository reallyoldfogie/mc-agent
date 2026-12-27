package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	pk "github.com/Tnze/go-mc/net/packet"
	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"

	"github.com/reallyoldfogie/mc-agent/models"
)

const (
	ackPlanksID       = 5
	ackButtonID       = 714
	ackPressurePlate  = 715
	ackCraftingTable  = 300
	ackServerLatency  = 30 * time.Millisecond
	ackInventorySlot  = 36
	ackPlanksInHand   = 10
	ackWindowZeroGrid = 1
)

var ackItemNames = fixedItemNames{
	ackPlanksID:      "minecraft:oak_planks",
	ackButtonID:      "minecraft:oak_button",
	ackPressurePlate: "minecraft:oak_pressure_plate",
	ackCraftingTable: "minecraft:crafting_table",
}

// ackServer stands in for the server and mc-bot-go's screen manager for a
// 2x2 craft in window 0. Clicks are predicted locally straight away, like
// the real inventory manager does; the server's reply to a grid change (the
// result slot, plus a bump of the update counter) lands ackServerLatency
// later. The result depends on how many planks are in the grid, like
// vanilla's 1 plank = button, 2 = pressure plate, 4 = crafting table.
type ackServer struct {
	t       *testing.T
	inv     mcscreen.Inventory
	mu      sync.Mutex
	version int64
	cursor  models.ItemStack
	// clicks records each click and whether every earlier grid placement
	// had been answered when it was sent.
	clicks   []string
	unacked  int
	violated []string
	shifted  []models.ItemStack
}

func newAckServer(t *testing.T) *ackServer {
	t.Helper()
	inv := mcscreen.NewInventory()
	if err := inv.OnSetSlot(ackInventorySlot, mcscreen.Slot{ID: ackPlanksID, Count: pk.VarInt(ackPlanksInHand)}); err != nil {
		t.Fatal(err)
	}
	return &ackServer{t: t, inv: inv, version: 1}
}

func (s *ackServer) GetScreenByID(int) mcscreen.Container   { return nil }
func (s *ackServer) GetPlayerInventory() mcscreen.Inventory { return s.inv }
func (s *ackServer) GetCursorSlot() mcscreen.Slot           { return mcscreen.Slot{} }

func (s *ackServer) ServerUpdateVersion() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version
}

func (s *ackServer) slot(i int) mcscreen.Slot { return s.inv.GetSlots()[i] }

func (s *ackServer) set(i int, id int32, count int) {
	if count <= 0 {
		id, count = 0, 0
	}
	if err := s.inv.OnSetSlot(i, mcscreen.Slot{ID: pk.VarInt(id), Count: pk.VarInt(count)}); err != nil {
		s.t.Error(err)
	}
}

func (s *ackServer) record(click string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unacked > 0 {
		s.violated = append(s.violated, click)
	}
	s.clicks = append(s.clicks, click)
}

// answerGridChange sends the server's result-slot reply after the latency.
func (s *ackServer) answerGridChange() {
	s.mu.Lock()
	s.unacked++
	s.mu.Unlock()
	time.AfterFunc(ackServerLatency, func() {
		planks := 0
		for i := ackWindowZeroGrid; i < ackWindowZeroGrid+4; i++ {
			if s.slot(i).ID == ackPlanksID {
				planks++
			}
		}
		switch planks {
		case 1:
			s.set(0, ackButtonID, 1)
		case 2:
			s.set(0, ackPressurePlate, 1)
		case 4:
			s.set(0, ackCraftingTable, 1)
		default:
			s.set(0, 0, 0)
		}
		s.mu.Lock()
		s.unacked--
		s.version++
		s.mu.Unlock()
	})
}

// ackInvMgr is the inventory manager half: left/right clicks with local
// prediction, as items.inventoryManager does.
type ackInvMgr struct {
	models.InventoryManager
	s *ackServer
}

func (m ackInvMgr) GetCursorItem() models.ItemStack {
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	return m.s.cursor
}

func (m ackInvMgr) LeftClickSlot(slot int16, _ models.ItemStack) error {
	m.s.record("left")
	cur := m.GetCursorItem()
	held := m.s.slot(int(slot))
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	if cur.IsEmpty() {
		m.s.cursor = models.ItemStack{ItemID: int32(held.ID), Count: int8(held.Count)}
		m.s.set(int(slot), 0, 0)
		return nil
	}
	m.s.set(int(slot), cur.ItemID, int(held.Count)+int(cur.Count))
	m.s.cursor = models.ItemStack{}
	return nil
}

func (m ackInvMgr) RightClickSlot(slot int16, _ models.ItemStack) error {
	m.s.record("right")
	m.s.mu.Lock()
	cur := m.s.cursor
	m.s.cursor.Count--
	if m.s.cursor.Count <= 0 {
		m.s.cursor = models.ItemStack{}
	}
	m.s.mu.Unlock()
	m.s.set(int(slot), cur.ItemID, int(m.s.slot(int(slot)).Count)+1)
	if slot >= ackWindowZeroGrid && slot < ackWindowZeroGrid+4 {
		m.s.answerGridChange()
	}
	return nil
}

func (m ackInvMgr) ShiftClickSlot(_ int16, item models.ItemStack) error {
	m.s.record("shift")
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	m.s.shifted = append(m.s.shifted, item)
	return nil
}

func ackAgent(t *testing.T) (*agent, *ackServer) {
	t.Helper()
	s := newAckServer(t)
	return &agent{screenMgr: s, invMgr: ackInvMgr{s: s}, itemMgr: ackItemNames}, s
}

func craftingTableRecipe() craftingRecipe {
	p := []string{"minecraft:oak_planks"}
	var r craftingRecipe
	for _, i := range []int{0, 1, 3, 4} {
		r.grid[i] = p
	}
	return r
}

// TestCraftWaitsForEachPlacementAndTheExpectedResult reproduces the
// 2026-12-27 03:09 failure: with every placement sent in one burst, the
// result slot still held the server's oak_button for the first plank when
// the bot checked it, and a good crafting-table craft was abandoned. Each
// grid placement must now be answered before the next click goes out, and
// the craft must collect the crafting table.
func TestCraftWaitsForEachPlacementAndTheExpectedResult(t *testing.T) {
	a, s := ackAgent(t)
	err := a.executeCraft(context.Background(), "minecraft:crafting_table", craftingTableRecipe(), inventoryGridLayout)
	if err != nil {
		t.Fatalf("executeCraft: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.violated) > 0 {
		t.Errorf("clicks sent before the server answered a placement: %v (all clicks %v)", s.violated, s.clicks)
	}
	if len(s.shifted) != 1 || s.shifted[0].ItemID != ackCraftingTable {
		t.Errorf("collected %v, want one crafting table", s.shifted)
	}
	// Each placement is pickup, place, return the rest: 3 clicks x 4, then
	// the collect.
	if want := 13; len(s.clicks) != want {
		t.Errorf("sent %d clicks %v, want %d", len(s.clicks), s.clicks, want)
	}
	if got := s.slot(ackInventorySlot); got.ID != ackPlanksID || int(got.Count) != ackPlanksInHand-4 {
		t.Errorf("inventory slot holds %d x id %d, want %d planks back", got.Count, got.ID, ackPlanksInHand-4)
	}
}

// TestWaitForCraftOutputWaitsPastAPartialGridResult: a result slot showing
// what a partly filled grid makes is not the answer yet.
func TestWaitForCraftOutputWaitsPastAPartialGridResult(t *testing.T) {
	a, s := ackAgent(t)
	s.set(0, ackButtonID, 1)
	time.AfterFunc(50*time.Millisecond, func() { s.set(0, ackCraftingTable, 1) })
	got, ok := a.waitForCraftOutput(context.Background(), inventoryGridLayout, "minecraft:crafting_table", time.Second)
	if !ok || got.ItemID != ackCraftingTable {
		t.Fatalf("waitForCraftOutput = %+v, %v; want the crafting table", got, ok)
	}
}

// TestCraftReportsAWrongResultThatStays: a grid that really makes another
// item is still refused once the wait runs out, naming that item.
func TestCraftReportsAWrongResultThatStays(t *testing.T) {
	a, s := ackAgent(t)
	got, ok := a.waitForCraftOutput(context.Background(), inventoryGridLayout, "minecraft:crafting_table", 0)
	if ok || !got.IsEmpty() {
		t.Fatalf("empty result slot: waitForCraftOutput = %+v, %v; want empty, false", got, ok)
	}

	// Two planks of a crafting-table recipe make a pressure plate.
	var twoCells craftingRecipe
	twoCells.grid[0] = []string{"minecraft:oak_planks"}
	twoCells.grid[1] = []string{"minecraft:oak_planks"}
	err := a.executeCraft(context.Background(), "minecraft:crafting_table", twoCells, inventoryGridLayout)
	if err == nil || !strings.Contains(err.Error(), "grid produced minecraft:oak_pressure_plate instead") {
		t.Fatalf("executeCraft err = %v, want a pressure-plate error", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.shifted) != 0 {
		t.Errorf("collected %v from a wrong-recipe grid", s.shifted)
	}
}

// TestPlacementTimesOutWithoutAServerReply: a server that never answers a
// placement fails the craft rather than clicking on blind.
func TestPlacementTimesOutWithoutAServerReply(t *testing.T) {
	a, _ := ackAgent(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	before, _ := a.serverUpdateVersion()
	if err := a.awaitServerUpdateAfter(ctx, before, time.Minute); err == nil {
		t.Fatal("awaitServerUpdateAfter returned nil with no server update")
	}
	if err := a.awaitServerUpdateAfter(context.Background(), before, 0); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("awaitServerUpdateAfter err = %v, want a timeout", err)
	}
	if err := a.awaitServerUpdateAfter(context.Background(), before-1, 0); err != nil {
		t.Fatalf("awaitServerUpdateAfter with an update already in: %v", err)
	}
}
