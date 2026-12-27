package agent

import (
	"fmt"
	"math"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
)

// startPositionHeartbeat starts a background goroutine that sends position packets at the specified TPS.
// This ensures the server sees continuous movement packets, which is required for certain interactions
// (e.g., opening loom/beacon containers in Minecraft 1.21.5+).
//
// The heartbeat runs until stopPositionHeartbeat() is called or the agent's context is cancelled.
func (a *agent) startPositionHeartbeat(tps int) {
	a.posHeartbeatMu.Lock()
	defer a.posHeartbeatMu.Unlock()

	if a.posHeartbeatActive {
		return // Already running
	}

	if a.moveExec == nil {
		a.logf("[Agent %s] Cannot start position heartbeat: movement executor not set", a.cfg.Name)
		return
	}

	a.posHeartbeatActive = true
	a.posHeartbeatStop = make(chan struct{})

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()

		ticker := time.NewTicker(time.Second / time.Duration(tps))
		defer ticker.Stop()

		a.logf("[Agent %s] Position heartbeat started at %d TPS", a.cfg.Name, tps)

		for {
			select {
			case <-a.posHeartbeatStop:
				a.logf("[Agent %s] Position heartbeat stopped", a.cfg.Name)
				return
			case <-a.ctx.Done():
				a.logf("[Agent %s] Position heartbeat stopped (context cancelled)", a.cfg.Name)
				return
			case <-ticker.C:
				// Send current position to server
				pos, yaw, pitch, initialized := a.GetPosition()
				if initialized && a.moveExec != nil {
					a.log().Debug(fmt.Sprintf("[YAW DEBUG] HEARTBEAT sending: pos=(%.2f, %.2f, %.2f) yaw=%.2f pitch=%.2f", pos.X, pos.Y, pos.Z, yaw, pitch))
					if err := a.moveExec.SendPositionAndRotation(pos.X, pos.Y, pos.Z, yaw, pitch, true); err != nil {
						// Don't spam logs on errors, just continue
						// a.logf("[Agent] Position heartbeat send error: %v", err)
					}
				}
			}
		}
	}()
}

// stopPositionHeartbeat stops the position heartbeat goroutine.
func (a *agent) stopPositionHeartbeat() {
	a.posHeartbeatMu.Lock()
	defer a.posHeartbeatMu.Unlock()

	if !a.posHeartbeatActive {
		return // Not running
	}

	close(a.posHeartbeatStop)
	a.posHeartbeatActive = false
	a.posHeartbeatStop = nil
}

// OpenContainer opens a container at the specified position and waits for the server to respond.
// This method:
// 1. Looks at the container
// 2. Calls the container helper to open the container
//
// Note: Continuous position packets are sent automatically by the agent's background heartbeat
// (started in Start() at 20 TPS, matching vanilla Minecraft client behavior).
//
// Returns the window ID assigned by the server, or error if timeout/failure.
func (a *agent) OpenContainer(pos models.V3, face models.BlockFace, timeout time.Duration, cursorX, cursorY, cursorZ float32) (byte, error) {
	ch := a.containerHelper
	if ch == nil {
		return 0, fmt.Errorf("container helper not initialized")
	}

	moveExec := a.moveExec
	if moveExec == nil {
		return 0, fmt.Errorf("movement executor not initialized")
	}

	face = a.chooseOpenFace(pos, face)
	center := models.V3{X: math.Floor(pos.X) + 0.5, Y: math.Floor(pos.Y) + 0.5, Z: math.Floor(pos.Z) + 0.5}
	return a.openContainerAimed(pos, face, center, timeout, cursorX, cursorY, cursorZ)
}

// openContainerAimed looks at lookAt (a point on the clicked face) and
// opens the container at pos via face. OpenContainerAt passes the visible
// hit point it computed the cursor from, so look, face and cursor agree.
func (a *agent) openContainerAimed(pos models.V3, face models.BlockFace, lookAt models.V3, timeout time.Duration, cursorX, cursorY, cursorZ float32) (byte, error) {
	ch := a.containerHelper
	if ch == nil {
		return 0, fmt.Errorf("container helper not initialized")
	}
	moveExec := a.moveExec
	if moveExec == nil {
		return 0, fmt.Errorf("movement executor not initialized")
	}

	// A sneaking player holding anything doesn't use the block it clicks:
	// vanilla's ServerPlayerGameMode.useItemOn skips the block when
	// isSecondaryUseActive() and either hand is non-empty, and replies
	// with nothing, so the open just times out. The RL policy sneaks
	// freely (startsneakquiet) with a pickaxe in hand; found live
	// 2026-12-25: 58% of crafting-table opens while the policy's last
	// sneak action was "start" timed out, vs 24% otherwise. Stand up for
	// the click and restore the sneak afterwards, as a player would.
	//
	// The policy's sneak is a standing-sneak stance, which the physics loop
	// re-asserts on every idle tick, so StopSneaking alone was undone 50ms
	// later, before the click went out (found live 2026-12-26: a sneaking
	// bot timed out on 4 opens in a row of a reachable table). Lift the
	// stance too for the click.
	standing := false
	if sr, ok := moveExec.(interface{ StandingSneakRequested() bool }); ok {
		standing = sr.StandingSneakRequested()
	}
	sneaking := a.IsSneaking()
	if standing || sneaking {
		if standing {
			moveExec.SetStandingSneak(false)
		}
		_ = a.StopSneaking()
		defer func() {
			if standing {
				moveExec.SetStandingSneak(true)
			}
			if sneaking || standing {
				_ = a.StartSneaking()
			}
		}()
	}

	// Look at the container before opening
	a.logf("[Agent %s] Looking at container at (%.2f, %.2f, %.2f)", a.cfg.Name, lookAt.X, lookAt.Y, lookAt.Z)
	if err := moveExec.LookAt(lookAt.X, lookAt.Y, lookAt.Z, true); err != nil {
		return 0, fmt.Errorf("look at container: %w", err)
	}

	// Small delay to ensure rotation packet is processed - 100ms, matching
	// MineBlockAt's own identical-purpose wait (agent/actions.go: "Small
	// delay so the server processes the rotation" before mining, the same
	// LookAt-then-interact sequence as here) rather than this call site's
	// own former 2s, an unexplained 20x-larger value with no documented
	// justification (git blame: introduced in a broad, unrelated
	// architecture-refactor commit, 57d38ff8, not a specific found-live
	// race). Confirmed too expensive in practice, not just theoretically:
	// every single table-based craft attempt (chest, bowl - anything not
	// fitting the 2x2 inventory grid) opens a fresh container each time
	// (CraftItem closes it after every attempt), so this alone cost 2 of
	// the roughly 4 real seconds cmd/rsi-train's own -parallel-envs x
	// tick-rate scaling investigation (2026-09-23) measured between
	// consecutive craft attempts for the same agent - a cost paid on
	// every attempt, successful or not, and entirely unaffected by
	// server tick rate (a plain wall-clock sleep, not tick-based).
	time.Sleep(100 * time.Millisecond)

	// Open the container using helper
	a.logf("[Agent %s] Opening container at (%.1f, %.1f, %.1f) face=%d", a.cfg.Name, pos.X, pos.Y, pos.Z, face)
	windowID, err := ch.OpenContainer(pos, face, timeout, cursorX, cursorY, cursorZ)
	if err != nil {
		return 0, fmt.Errorf("open container: %w", err)
	}

	// No further wait needed here: ch.OpenContainer (items/container_helper.go)
	// already polls waitForOpenScreen until the server confirms the new
	// window actually exists (screensNow >= screensBefore, matched by
	// findNewScreenID) before returning a windowID at all - a second
	// blind 2s sleep here, previously unconditional and undocumented (no
	// comment explaining what it was still waiting for), was purely
	// re-waiting on an already-confirmed fact. Found live in the same
	// 2026-09-23 investigation as the sleep above: pure waste, on every
	// single container open.
	a.logf("[Agent %s] Container opened successfully with window ID %d", a.cfg.Name, windowID)
	return windowID, nil
}

func (a *agent) chooseOpenFace(pos models.V3, fallback models.BlockFace) models.BlockFace {
	botPos, _, _, ok := a.GetPosition()
	if !ok {
		return fallback
	}
	return nearFace(
		math.Floor(pos.X)+0.5-botPos.X,
		math.Floor(pos.Y)+0.5-botPos.Y,
		math.Floor(pos.Z)+0.5-botPos.Z,
	)
}

// nearFace returns the face of a block turned toward a viewer, given the
// viewer->block-center offset: the one whose normal points back along the
// dominant axis. A block east of the viewer (dx > 0) is seen on its west
// face. (chooseOpenFace used to return the far face.)
func nearFace(dx, dy, dz float64) models.BlockFace {
	absX, absY, absZ := math.Abs(dx), math.Abs(dy), math.Abs(dz)
	switch {
	case absY >= absX && absY >= absZ:
		if dy >= 0 {
			return models.FaceDown
		}
		return models.FaceUp
	case absX >= absZ:
		if dx >= 0 {
			return models.FaceWest
		}
		return models.FaceEast
	default:
		if dz >= 0 {
			return models.FaceNorth
		}
		return models.FaceSouth
	}
}

// OpenEntityContainer opens an entity container (horse, donkey, llama, chest boat, chest minecart).
// This method calls the container helper to open the entity container.
//
// Note: Continuous position packets are sent automatically by the agent's background heartbeat
// (started in Start() at 20 TPS, matching vanilla Minecraft client behavior).
//
// Returns the window ID assigned by the server, or error if timeout/failure.
func (a *agent) OpenEntityContainer(entityID int32, timeout time.Duration) (byte, error) {
	ch := a.containerHelper
	if ch == nil {
		return 0, fmt.Errorf("container helper not initialized")
	}

	// Note the entity BEFORE the request goes out. The server sends the window's
	// contents as part of opening it, and that is the very event OpenEntityContainer
	// blocks on, so ContainerSetContent routinely arrives while we are still inside
	// the call below and have no window ID to record yet. Marking the open in
	// flight lets those contents bind themselves once the window ID shows up.
	a.beginEntityContainerOpen(entityID)
	defer a.endEntityContainerOpen()

	// Open the entity container using helper
	a.logf("[Agent %s] Opening entity container for entity ID %d", a.cfg.Name, entityID)
	windowID, err := ch.OpenEntityContainer(entityID, timeout)
	if err != nil {
		return 0, fmt.Errorf("open entity container: %w", err)
	}

	// Record the mapping explicitly too, for the case where the contents have
	// not arrived yet. registerEntityWindow is idempotent with the in-flight
	// binding above.
	a.registerEntityWindow(windowID, entityID)

	// Total slot count for the window (entity slots + the 36-slot player
	// section) is the fastest way to tell what kind of container the server
	// actually opened — e.g. distinguishing a chested donkey/mule/llama's
	// larger window from a plain horse's saddle-only one.
	a.logf("[Agent %s] Window %d total slot count: %d", a.cfg.Name, windowID, ch.GetContainerSlotCount(windowID))

	// Report whether contents were actually captured. A container whose window
	// opens but never delivers ContainerSetContent would leave no snapshot, and
	// this is the only place that distinction is visible.
	if _, captured := a.GetEntityInventory(entityID); !captured {
		a.logf("[Agent %s][WARN] Entity container opened (window %d, entity %d) but no contents have been received yet; inventory snapshot is empty",
			a.cfg.Name, windowID, entityID)
	}

	a.logf("[Agent %s] Entity container opened successfully with window ID %d (entity %d)", a.cfg.Name, windowID, entityID)
	return windowID, nil
}

// CloseContainer closes the currently open container window.
func (a *agent) CloseContainer() error {
	ch := a.containerHelper
	if ch == nil {
		return fmt.Errorf("container helper not initialized")
	}

	a.logf("[Agent %s] Closing container", a.cfg.Name)
	if err := ch.CloseContainer(); err != nil {
		return fmt.Errorf("close container: %w", err)
	}

	// Any cached entity container contents stop tracking the server now. The
	// snapshot is kept but flagged not-live so callers know it can go stale.
	a.releaseEntityWindows()

	a.logf("[Agent %s] Container closed successfully", a.cfg.Name)
	return nil
}

// TakeItemFromChest takes an item from a chest slot and places it in the player's inventory.
func (a *agent) TakeItemFromChest(windowID byte, chestSlot int16) error {
	ch := a.containerHelper
	if ch == nil {
		return fmt.Errorf("container helper not initialized")
	}
	return ch.TakeItemFromChest(windowID, chestSlot)
}

// PutItemInChest puts an item from the player's inventory into a chest slot.
func (a *agent) PutItemInChest(windowID byte, playerInventorySlot int16, chestSlot int16) error {
	ch := a.containerHelper
	if ch == nil {
		return fmt.Errorf("container helper not initialized")
	}
	return ch.PutItemInChest(windowID, playerInventorySlot, chestSlot)
}

// FindItemInPlayerInventory finds an item in the player's inventory when a chest is open.
func (a *agent) FindItemInPlayerInventory(windowID byte, itemID int32) int16 {
	if a.containerHelper == nil {
		return -1
	}
	return a.containerHelper.FindItemInPlayerInventory(windowID, itemID)
}

// FindEmptyChestSlot finds an empty slot in a chest.
func (a *agent) FindEmptyChestSlot(windowID byte) int16 {
	if a.containerHelper == nil {
		return -1
	}
	return a.containerHelper.FindEmptyChestSlot(windowID)
}

// ChestSlots returns windowID's chest-section slots, or nil if windowID
// isn't a currently-open chest.
func (a *agent) ChestSlots(windowID byte) []models.ItemStack {
	if a.containerHelper == nil {
		return nil
	}
	return a.containerHelper.ChestSlots(windowID)
}

// ReportSlotObserved forwards a passively-observed single-slot change to
// the container helper — see
// items.ContainerHelper.ReportSlotObserved's own doc comment. A no-op
// (not an error) if the container helper isn't initialized, since
// nothing is actively waiting on this the way other container actions
// above are.
func (a *agent) ReportSlotObserved(windowID byte, slotIndex int16, item models.InventorySlot) {
	if a.containerHelper == nil {
		return
	}
	a.containerHelper.ReportSlotObserved(windowID, slotIndex, item)
}

// ReportWindowObserved forwards a passively-observed full-window resync
// to the container helper — see
// items.ContainerHelper.ReportWindowObserved's own doc comment.
func (a *agent) ReportWindowObserved(windowID byte, slots []models.InventorySlot) {
	if a.containerHelper == nil {
		return
	}
	a.containerHelper.ReportWindowObserved(windowID, slots)
}

// GetChestRows returns the number of rows in a chest window.
func (a *agent) GetChestRows(windowID byte) int {
	if a.containerHelper == nil {
		return -1
	}
	return a.containerHelper.GetChestRows(windowID)
}

// GetContainerSlotCount returns the number of slots in a container window.
func (a *agent) GetContainerSlotCount(windowID byte) int {
	if a.containerHelper == nil {
		return -1
	}
	return a.containerHelper.GetContainerSlotCount(windowID)
}

// InventoryManager pass-through methods.
// Each delegates to the internally-managed InventoryManager.

func (a *agent) SetWindow(windowID byte) {
	if a.invMgr != nil {
		a.invMgr.SetWindow(windowID)
	}
}

func (a *agent) GetWindow() byte {
	if a.invMgr != nil {
		return a.invMgr.GetWindow()
	}
	return 0
}

func (a *agent) SetCursorItem(item models.ItemStack) {
	if a.invMgr != nil {
		a.invMgr.SetCursorItem(item)
	}
}

func (a *agent) GetCursorItem() models.ItemStack {
	if a.invMgr != nil {
		return a.invMgr.GetCursorItem()
	}
	return models.ItemStack{}
}

func (a *agent) SetWaitForUpdates(wait bool) {
	if a.invMgr != nil {
		a.invMgr.SetWaitForUpdates(wait)
	}
}

func (a *agent) SetUpdateWaitDelay(delay time.Duration) {
	if a.invMgr != nil {
		a.invMgr.SetUpdateWaitDelay(delay)
	}
}

func (a *agent) LeftClickSlot(slot int16, slotItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.LeftClickSlot(slot, slotItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) RightClickSlot(slot int16, slotItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.RightClickSlot(slot, slotItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) ShiftClickSlot(slot int16, slotItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.ShiftClickSlot(slot, slotItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) SwapWithHotbar(slot int16, slotItem models.ItemStack, hotbarSlot int, hotbarItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.SwapWithHotbar(slot, slotItem, hotbarSlot, hotbarItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) DropItem(slot int16, slotItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.DropItem(slot, slotItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) DropStack(slot int16, slotItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.DropStack(slot, slotItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) DoubleClick(slot int16, slotItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	return a.invMgr.DoubleClick(slot, slotItem)
}

func (a *agent) StartDrag(dragType byte) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	return a.invMgr.StartDrag(dragType)
}

func (a *agent) AddDragSlot(slot int16, dragType byte) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	return a.invMgr.AddDragSlot(slot, dragType)
}

func (a *agent) EndDrag(dragType byte, changedSlots []models.ChangedSlot) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	return a.invMgr.EndDrag(dragType, changedSlots)
}

func (a *agent) MoveItem(fromSlot, toSlot int16, fromItem, toItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.MoveItem(fromSlot, toSlot, fromItem, toItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) MoveSingle(fromSlot, toSlot int16, fromItem, toItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.MoveSingle(fromSlot, toSlot, fromItem, toItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) TransferItem(fromWindowID byte, fromSlot int16, toWindowID byte, toSlot int16, fromItem, toItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.TransferItem(fromWindowID, fromSlot, toWindowID, toSlot, fromItem, toItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) TransferStack(slot int16, slotItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	err := a.invMgr.TransferStack(slot, slotItem)
	a.resyncHandEquipment()
	return err
}

func (a *agent) SplitStack(sourceSlot, destSlot int16, sourceItem, destItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	return a.invMgr.SplitStack(sourceSlot, destSlot, sourceItem, destItem)
}

func (a *agent) DistributeItems(slots []int16, evenlyDistribute bool, changedSlots []models.ChangedSlot) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	return a.invMgr.DistributeItems(slots, evenlyDistribute, changedSlots)
}
