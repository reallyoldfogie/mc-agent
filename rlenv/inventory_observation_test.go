package rlenv_test

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/inventoryobs"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// inventoryFakeAgent fills the inventory block with a recognizable
// pattern.
type inventoryFakeAgent struct {
	*fakeAgent
	calls int
}

func (a *inventoryFakeAgent) EncodeInventoryObservation(dst []float32) {
	a.calls++
	if len(dst) != inventoryobs.ObservationSize {
		panic("the inventory block must get exactly its own slice")
	}
	for i := range dst {
		dst[i] = 0.5
	}
}

func TestInventoryBlockAppendedAtFlagIndex(t *testing.T) {
	agent := &inventoryFakeAgent{fakeAgent: newFakeAgent(0, 0, 0)}
	env, err := rlenv.New(agent, actions.NewRegistry(), testConfig())
	if err != nil {
		t.Fatalf("rlenv.New: %v", err)
	}
	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if len(obs.Values) != env.ObservationSize() || agent.calls == 0 {
		t.Fatalf("len = %d, calls = %d", len(obs.Values), agent.calls)
	}
	if obs.Values[rlenv.InventoryFlagIndex-1] == 0.5 || obs.Values[rlenv.InventoryFlagIndex] != 0.5 || obs.Values[rlenv.TailObservationIndex-1] != 0.5 || obs.Values[rlenv.TailObservationIndex] == 0.5 {
		t.Fatal("inventory block not at indices InventoryFlagIndex..TailObservationIndex")
	}

	plain := newTestEnvironment(t, newFakeAgent(0, 0, 0), testConfig())
	obs, err = plain.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	for _, v := range obs.Values[rlenv.InventoryFlagIndex:] {
		if v != 0 {
			t.Fatal("an agent without inventory observation must produce the all-zero (unknown) block")
		}
	}
}

func TestInventoryObservationLayoutMatchesObservation(t *testing.T) {
	env := newTestEnvironment(t, newFakeAgent(0, 0, 0), testConfig())
	if err := rlenv.InventoryObservationLayout().Validate(env.ObservationSize()); err != nil {
		t.Fatal(err)
	}
}

// TestObservationLayoutIsAppendOnly pins the regions trained checkpoints
// depend on: the frozen 135-feature head, the inventory block at 135, and
// the tail after it. Changing any of these numbers breaks every
// checkpoint; a new feature grows only the tail (see observationSize).
func TestObservationLayoutIsAppendOnly(t *testing.T) {
	if rlenv.InventoryFlagIndex != 135 {
		t.Fatalf("InventoryFlagIndex = %d; it is pinned at 135 - add new features to the tail instead", rlenv.InventoryFlagIndex)
	}
	if rlenv.TailObservationIndex != 3496 {
		t.Fatalf("TailObservationIndex = %d, want 3496 (135 + the 3,361-feature inventory block)", rlenv.TailObservationIndex)
	}
	layout := rlenv.InventoryObservationLayout()
	if got := layout.SlotBlocks[0].Offset; got != rlenv.InventoryFlagIndex+1 {
		t.Fatalf("inventory slot records start at %d, want %d", got, rlenv.InventoryFlagIndex+1)
	}
	env, err := rlenv.New(newFakeAgent(0, 0, 0), actions.NewRegistry(), testConfig())
	if err != nil {
		t.Fatalf("rlenv.New: %v", err)
	}
	if env.ObservationSize() < rlenv.TailObservationIndex {
		t.Fatalf("ObservationSize() = %d, shorter than the head + inventory block", env.ObservationSize())
	}
	obs, err := env.Reset(context.Background())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if len(obs.Values) != env.ObservationSize() {
		t.Fatalf("observation has %d values, ObservationSize() = %d", len(obs.Values), env.ObservationSize())
	}
}
