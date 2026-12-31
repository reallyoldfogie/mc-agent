package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-bot-go/bot"
	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"
	v1_21_1 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.1"
)

// ClearInventory's resync fallback, found live 2026-12-31: the server
// reported a bot's inventory empty after /clear, but the bot's own copy kept a
// stick it had missed an update for, and the wait failed on every Reset until
// the trainer crashed.

const ghostStickID = 5

// resyncScreen holds an inventory and, when resyncFixes is set, empties it on
// RequestInventoryResync, as the server's full resend would.
type resyncScreen struct {
	inventoryOnlyScreen
	resyncFixes bool
	resyncs     int
}

func (s *resyncScreen) RequestInventoryResync() error {
	s.resyncs++
	if s.resyncFixes {
		return s.inv.OnSetSlot(36, mcscreen.Slot{})
	}
	return nil
}

func shortClearWait(t *testing.T) {
	t.Helper()
	prev := clearInventorySyncTimeout
	clearInventorySyncTimeout = 300 * time.Millisecond
	t.Cleanup(func() { clearInventorySyncTimeout = prev })
}

func ghostStickAgent(t *testing.T, screen models.ScreenSubsystem) *agent {
	t.Helper()
	return &agent{
		cfg:       models.AgentConfig{Name: "GhostBot", RCON: &execOnlyRCON{response: "Removed 1 item(s) from player GhostBot"}},
		screenMgr: screen,
		itemMgr:   fixedItemNames{ghostStickID: "minecraft:stick"},
	}
}

func inventoryWithStick(t *testing.T) mcscreen.Inventory {
	t.Helper()
	inv := mcscreen.NewInventory()
	if err := inv.OnSetSlot(36, mcscreen.Slot{ID: ghostStickID, Count: pk.VarInt(1)}); err != nil {
		t.Fatal(err)
	}
	return inv
}

func TestClearInventoryResyncsAStaleInventory(t *testing.T) {
	shortClearWait(t)
	screen := &resyncScreen{inventoryOnlyScreen: inventoryOnlyScreen{inventoryWithStick(t)}, resyncFixes: true}
	a := ghostStickAgent(t, screen)
	if err := a.ClearInventory(context.Background()); err != nil {
		t.Fatalf("ClearInventory: %v, want nil once the resync empties the inventory", err)
	}
	if screen.resyncs != 1 {
		t.Fatalf("resyncs = %d, want 1", screen.resyncs)
	}
	if cmds := a.cfg.RCON.(*execOnlyRCON).cmds; len(cmds) != 1 || cmds[0] != "clear GhostBot" {
		t.Fatalf("RCON commands %q, want one clear", cmds)
	}
}

func TestClearInventoryNeedsNoResyncWhenAlreadyEmpty(t *testing.T) {
	shortClearWait(t)
	screen := &resyncScreen{inventoryOnlyScreen: inventoryOnlyScreen{mcscreen.NewInventory()}}
	if err := ghostStickAgent(t, screen).ClearInventory(context.Background()); err != nil {
		t.Fatalf("ClearInventory: %v", err)
	}
	if screen.resyncs != 0 {
		t.Fatalf("resyncs = %d, want 0", screen.resyncs)
	}
}

func TestClearInventoryFailsWhenTheResyncDoesNotHelp(t *testing.T) {
	shortClearWait(t)
	screen := &resyncScreen{inventoryOnlyScreen: inventoryOnlyScreen{inventoryWithStick(t)}}
	err := ghostStickAgent(t, screen).ClearInventory(context.Background())
	if err == nil || !strings.Contains(err.Error(), "even after a full resync") {
		t.Fatalf("ClearInventory error %v, want the after-resync timeout", err)
	}
	if screen.resyncs != 1 {
		t.Fatalf("resyncs = %d, want 1", screen.resyncs)
	}
}

func TestClearInventoryWithoutResyncSupportTimesOut(t *testing.T) {
	shortClearWait(t)
	err := ghostStickAgent(t, inventoryOnlyScreen{inventoryWithStick(t)}).ClearInventory(context.Background())
	if err == nil || !strings.Contains(err.Error(), "never emptied") {
		t.Fatalf("ClearInventory error %v, want the timeout", err)
	}
}

// The real screen manager must satisfy the assertion ClearInventory makes, or
// the fallback silently never runs.
func TestRealScreenManagerSupportsInventoryResync(t *testing.T) {
	var s models.ScreenSubsystem = mcscreen.NewManager(bot.NewClient(v1_21_1.Packets{}), nil, v1_21_1.Packets{})
	if _, ok := s.(inventoryResyncer); !ok {
		t.Fatal("mc-bot-go's screen manager has no RequestInventoryResync")
	}
}
