package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/assert"
)

// TestSeedStatusEffect_GivesViaRCONNotPlayerCommand mirrors
// TestSeedGiveItem_GivesViaRCONNotPlayerCommand exactly, for the "effect
// give" RCON command SeedStatusEffect issues instead of "give" - same
// training-only, RCON-direct convention (docs/plans/
// 28-trial-chamber-readiness.md, local to mc-rsi-trainer and untracked,
// gap 5).
func TestSeedStatusEffect_GivesViaRCONNotPlayerCommand(t *testing.T) {
	rc := &execOnlyRCON{response: "Made BuriedSmoke exhausted"}
	agentInt, err := New(models.AgentConfig{Version: "1.21.11", Address: "127.0.0.1:25565", Name: "BuriedSmoke", RCON: rc})
	if err != nil {
		t.Fatal(err)
	}
	a := agentInt.(*agent)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err = a.SeedStatusEffect(ctx, "minecraft:trial_omen", 900, 0)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SeedStatusEffect error = %v, want context.DeadlineExceeded (no live connection in this test to sync the effect)", err)
	}
	if want := "effect give BuriedSmoke minecraft:trial_omen 900 0"; len(rc.cmds) == 0 || rc.cmds[len(rc.cmds)-1] != want {
		t.Fatalf("RCON commands = %v, want last command %q", rc.cmds, want)
	}
	for _, cmd := range rc.cmds {
		if strings.Contains(cmd, "@s") {
			t.Errorf("RCON command %q looks like a player/chat command, not RCON's targeted form", cmd)
		}
	}
}

// TestSeedStatusEffect_NormalizesBareEffectName confirms a bare effect
// name (no "minecraft:" prefix) still works, same normalizeItemName
// reuse SeedGiveItem already relies on for item names.
func TestSeedStatusEffect_NormalizesBareEffectName(t *testing.T) {
	rc := &execOnlyRCON{response: "ok"}
	agentInt, err := New(models.AgentConfig{Version: "1.21.11", Address: "127.0.0.1:25565", Name: "BuriedSmoke", RCON: rc})
	if err != nil {
		t.Fatal(err)
	}
	a := agentInt.(*agent)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_ = a.SeedStatusEffect(ctx, "trial_omen", 900, 0)

	if want := "effect give BuriedSmoke minecraft:trial_omen 900 0"; len(rc.cmds) == 0 || rc.cmds[len(rc.cmds)-1] != want {
		t.Fatalf("RCON commands = %v, want last command %q", rc.cmds, want)
	}
}

// TestSeedStatusEffect_SucceedsOnceEffectSynced confirms SeedStatusEffect
// returns nil as soon as GetOwnActiveEffect reports the effect, mirroring
// SeedGiveItem's own InventoryCount poll - simulates the server's own
// async sync by setting a.ownEffects directly from a delayed goroutine,
// since this test has no live connection to actually sync one.
func TestSeedStatusEffect_SucceedsOnceEffectSynced(t *testing.T) {
	rc := &execOnlyRCON{response: "ok"}
	agentInt, err := New(models.AgentConfig{Version: "1.21.11", Address: "127.0.0.1:25565", Name: "BuriedSmoke", RCON: rc})
	if err != nil {
		t.Fatal(err)
	}
	a := agentInt.(*agent)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(20 * time.Millisecond)
		a.ownEffectsMu.Lock()
		a.ownEffects = map[string]models.ActiveEffect{
			"minecraft:trial_omen": {Amplifier: 0, DurationTicks: 18000},
		}
		a.ownEffectsMu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), seedSyncTimeout)
	defer cancel()
	err = a.SeedStatusEffect(ctx, "minecraft:trial_omen", 900, 0)
	wg.Wait()
	assert.NoError(t, err, "should succeed once the effect appears in the agent's own tracked effects")
}
