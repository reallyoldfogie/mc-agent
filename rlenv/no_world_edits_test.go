package rlenv_test

import (
	"context"
	"math/rand"
	"strings"
	"testing"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// Config.NoWorldEdits is for running a policy on a server the trainer
// doesn't own: it must never be combined with something that edits the
// world at Reset, and New says which setting conflicts.
func TestNoWorldEditsRejectsSettingsThatEditTheWorld(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	origin := [3]float64{1, 64, 1}
	for name, set := range map[string]func(*rlenv.Config){
		"Seeder":          func(c *rlenv.Config) { c.Seeder = rlenv.DefaultEpisodeSeeder },
		"ResetOrigin":     func(c *rlenv.Config) { c.ResetOrigin = &origin },
		"CloneAreaFrom":   func(c *rlenv.Config) { c.CloneAreaFrom = &origin },
		"ClearAreaRadius": func(c *rlenv.Config) { c.ClearAreaRadius = 4 },
		"SubgoalSeedSelector": func(c *rlenv.Config) {
			c.SubgoalSeedSelector = func(int, *rand.Rand) []rlenv.TaskOverride { return nil }
		},
		"SubgoalGapFill": func(c *rlenv.Config) { c.SubgoalGapFill = true },
	} {
		cfg := testConfig()
		cfg.NoWorldEdits = true
		set(&cfg)
		_, err := rlenv.New(agent, actions.NewRegistry(), cfg)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("NoWorldEdits with %s: err = %v, want a conflict naming %s", name, err, name)
		}
		cfg.NoWorldEdits = false
		if _, err := rlenv.New(agent, actions.NewRegistry(), cfg); err != nil {
			t.Errorf("%s without NoWorldEdits: %v", name, err)
		}
	}
	cfg := testConfig()
	cfg.NoWorldEdits = true
	if _, err := rlenv.New(agent, actions.NewRegistry(), cfg); err != nil {
		t.Fatalf("NoWorldEdits alone: %v", err)
	}
}

// What the bot mined on someone else's world stays mined.
func TestNoWorldEditsLeavesMinedBlocksMined(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.setMineBlock("minecraft:dirt", 5, -1, 0)
	cfg := testConfig()
	cfg.MineTargetBlock = "minecraft:dirt"
	cfg.NoWorldEdits = true
	env := newTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if _, err := env.Step(ctx, rlenv.ActionMine); err != nil {
		t.Fatalf("Step: %v", err)
	}
	for range 2 {
		if _, err := env.Reset(ctx); err != nil {
			t.Fatalf("Reset: %v", err)
		}
	}
	if len(agent.restoredBlocks) != 0 {
		t.Fatalf("restored = %v, want nothing restored under NoWorldEdits", agent.restoredBlocks)
	}
}

// A mob of the previous episode's avoid type near the bot isn't the
// trainer's to kill.
func TestNoWorldEditsLeavesMobsAlone(t *testing.T) {
	agent := &fakeEntitySeedAgent{fakeAgent: newFakeAgent(10, 64, 20)}
	cfg := testConfig()
	cfg.AvoidTargetMobType = "minecraft:zombie"
	cfg.RideVehicleType = "minecraft:horse"
	cfg.NoWorldEdits = true
	env, err := rlenv.New(agent, actions.NewRegistry(), cfg)
	if err != nil {
		t.Fatalf("rlenv.New: %v", err)
	}
	for range 2 {
		if _, err := env.Reset(context.Background()); err != nil {
			t.Fatalf("Reset: %v", err)
		}
	}
	if len(agent.clearEntitiesOfTypeCalls) != 0 {
		t.Fatalf("ClearEntitiesOfType calls = %v, want none under NoWorldEdits", agent.clearEntitiesOfTypeCalls)
	}
}

// A chain episode's drops aren't swept up either.
func TestNoWorldEditsLeavesChainDropsAlone(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	cfg := testConfig()
	cfg.ChainStage = 1
	cfg.CraftTargetItem = "minecraft:wooden_pickaxe"
	cfg.NoWorldEdits = true
	env := newTestEnvironment(t, agent, cfg)
	for range 2 {
		if _, err := env.Reset(context.Background()); err != nil {
			t.Fatalf("Reset: %v", err)
		}
	}
	if len(agent.clearedDropAreas) != 0 {
		t.Fatalf("cleared drop areas = %v, want none under NoWorldEdits", agent.clearedDropAreas)
	}
}

// A curriculum task carrying its own reset origin (a structure's
// location) contradicts NoWorldEdits; Reset says so rather than
// teleporting.
func TestNoWorldEditsRejectsAnOverrideResetOrigin(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	structure := [3]float64{100, 40, 100}
	cfg := testConfig()
	cfg.NoWorldEdits = true
	cfg.TaskSelector = func(int, *rand.Rand) rlenv.TaskOverride {
		return rlenv.TaskOverride{ResetOrigin: &structure}
	}
	env := newTestEnvironment(t, agent, cfg)
	_, err := env.Reset(context.Background())
	if err == nil || !strings.Contains(err.Error(), "NoWorldEdits") {
		t.Fatalf("Reset err = %v, want the NoWorldEdits/ResetOrigin conflict", err)
	}
	if len(agent.teleportCalls) != 0 {
		t.Fatalf("teleports = %v, want none", agent.teleportCalls)
	}
}
