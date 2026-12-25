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
	for i := range dst[:inventoryobs.ObservationSize] {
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
	if obs.Values[rlenv.InventoryFlagIndex-1] == 0.5 || obs.Values[rlenv.InventoryFlagIndex] != 0.5 || obs.Values[len(obs.Values)-1] != 0.5 {
		t.Fatal("inventory block not at indices InventoryFlagIndex..end")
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
