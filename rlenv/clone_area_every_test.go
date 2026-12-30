package rlenv_test

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// TakeReplacedBlocks satisfies rlenv.SeedJournal.
func (f *fakeAgent) TakeReplacedBlocks() []models.ReplacedBlock {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.replacedBlocks
	f.replacedBlocks = nil
	return out
}

func (f *fakeAgent) journal(x, y, z int, previous string) {
	f.mu.Lock()
	f.replacedBlocks = append(f.replacedBlocks, models.ReplacedBlock{X: x, Y: y, Z: z, Previous: previous})
	f.mu.Unlock()
}

func (f *fakeAgent) cloneCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.clonedAreas)
}

func (f *fakeAgent) restored() []restoredBlock {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]restoredBlock(nil), f.restoredBlocks...)
}

// cloneEveryConfig clones a radius-3 box (one /clone band) around origin
// (10,-60,5): x 7..13, y -63..-56, z 2..8.
func cloneEveryConfig(every int) rlenv.Config {
	origin := [3]float64{10, -60, 5}
	template := [3]float64{0, -60, 5000}
	cfg := testConfig()
	cfg.ResetOrigin = &origin
	cfg.CloneAreaFrom = &template
	cfg.CloneAreaRadius = 3
	cfg.CloneAreaDepth = 3
	cfg.CloneAreaEvery = every
	return cfg
}

func resetN(t *testing.T, env *rlenv.Environment, agent *fakeAgent, n int) []int {
	t.Helper()
	var counts []int
	for i := 0; i < n; i++ {
		if _, err := env.Reset(context.Background()); err != nil {
			t.Fatalf("Reset %d: %v", i+1, err)
		}
		counts = append(counts, agent.cloneCount())
	}
	return counts
}

func TestCloneAreaEveryClonesOnlyEveryNthReset(t *testing.T) {
	agent := newFakeAgent(10, -60, 5)
	env := newTestEnvironment(t, agent, cloneEveryConfig(3))
	got := resetN(t, env, agent, 7)
	want := []int{1, 1, 1, 2, 2, 2, 3} // Resets 1, 4 and 7 clone
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("clones after each Reset = %v, want %v", got, want)
		}
	}
}

func TestCloneAreaEveryZeroAndOneCloneEveryReset(t *testing.T) {
	for _, every := range []int{0, 1} {
		agent := newFakeAgent(10, -60, 5)
		env := newTestEnvironment(t, agent, cloneEveryConfig(every))
		if got := resetN(t, env, agent, 3); got[2] != 3 {
			t.Fatalf("CloneAreaEvery=%d: clones after each Reset = %v, want one per Reset", every, got)
		}
	}
}

func TestCloneAreaEveryNegativeClonesOnlyTheFirstReset(t *testing.T) {
	agent := newFakeAgent(10, -60, 5)
	env := newTestEnvironment(t, agent, cloneEveryConfig(-1))
	if got := resetN(t, env, agent, 4); got[3] != 1 {
		t.Fatalf("clones after each Reset = %v, want only the first Reset to clone", got)
	}
}

// A clone whose safety lift fails doesn't happen, so it must still be due
// at the next Reset rather than counted as done.
func TestCloneAreaEveryRetriesAClonePreventedByAFailedLift(t *testing.T) {
	agent := newFakeAgent(10, -60, 5)
	env := newTestEnvironment(t, agent, cloneEveryConfig(-1))
	agent.teleportFailFirstN = 1 // the pre-paste lift
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("first Reset: %v", err)
	}
	if n := agent.cloneCount(); n != 0 {
		t.Fatalf("clones = %d, want 0 (the lift failed)", n)
	}
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("second Reset: %v", err)
	}
	if n := agent.cloneCount(); n != 1 {
		t.Fatalf("clones = %d, want 1: the clone the failed lift prevented is still due", n)
	}
}

func TestResetSkipsRestoringBlocksTheCloneIsAboutToOverwrite(t *testing.T) {
	agent := newFakeAgent(10, -60, 5)
	env := newTestEnvironment(t, agent, cloneEveryConfig(1))
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	agent.journal(11, -61, 5, "minecraft:grass_block") // inside the box
	agent.journal(30, -61, 5, "minecraft:stone")       // outside it
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("second Reset: %v", err)
	}
	want := []restoredBlock{{30, -61, 5, "minecraft:stone"}}
	if got := agent.restored(); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("restored = %v, want only the block outside the clone box %v", got, want)
	}
}

func TestResetRestoresBlocksInsideTheBoxWhenTheCloneDoesNotHappen(t *testing.T) {
	agent := newFakeAgent(10, -60, 5)
	env := newTestEnvironment(t, agent, cloneEveryConfig(1))
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	agent.journal(11, -61, 5, "minecraft:grass_block")
	agent.teleportFailFirstN = 1 // the pre-paste lift: no clone this Reset
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("second Reset: %v", err)
	}
	if n := agent.cloneCount(); n != 1 {
		t.Fatalf("clones = %d, want only the first Reset's", n)
	}
	want := restoredBlock{11, -61, 5, "minecraft:grass_block"}
	if got := agent.restored(); len(got) != 1 || got[0] != want {
		t.Fatalf("restored = %v, want [%v]: the clone that would have covered it didn't happen", got, want)
	}
}

func TestRestoreOnlyResetPutsBackWhatASeedOverwrote(t *testing.T) {
	agent := newFakeAgent(10, -60, 5)
	env := newTestEnvironment(t, agent, cloneEveryConfig(-1))
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	// Two seeds at one cell: the first one's Previous is the real terrain.
	agent.journal(11, -61, 5, "minecraft:grass_block")
	agent.journal(11, -61, 5, "minecraft:coal_ore")
	agent.journal(12, -61, 5, "minecraft:stone")
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("second Reset: %v", err)
	}
	want := []restoredBlock{{11, -61, 5, "minecraft:grass_block"}, {12, -61, 5, "minecraft:stone"}}
	got := agent.restored()
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("restored = %v, want %v", got, want)
	}
	if n := agent.cloneCount(); n != 1 {
		t.Fatalf("clones = %d, want only the first Reset's", n)
	}
}

// A seeded ore the bot then mines is restored by the journal's terrain, not
// as the ore - otherwise ore piles up around a working area that is no
// longer re-cloned every Reset.
func TestMinedSeededBlockIsRestoredAsTheTerrainItReplaced(t *testing.T) {
	agent := newFakeAgent(10, -60, 5)
	agent.setMineBlock("minecraft:coal_ore", 12, -61, 5)
	cfg := cloneEveryConfig(-1)
	cfg.MineTargetBlock = "minecraft:coal_ore"
	env := newTestEnvironment(t, agent, cfg)
	ctx := context.Background()
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	agent.journal(12, -61, 5, "minecraft:grass_block")
	if _, err := env.Step(ctx, rlenv.ActionMine); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if _, err := env.Reset(ctx); err != nil {
		t.Fatalf("second Reset: %v", err)
	}
	want := restoredBlock{12, -61, 5, "minecraft:grass_block"}
	if got := agent.restored(); len(got) != 1 || got[0] != want {
		t.Fatalf("restored = %v, want exactly [%v]", got, want)
	}
}
