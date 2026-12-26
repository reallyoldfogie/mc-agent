package rlenv_test

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// Tests for Config.SubgoalGapFill - docs/plans/37's option (iv): the
// activation-time gap detector and its fill rule.

type grantCall struct {
	item         string
	enchantments map[string]int
	count        int
}

// gapAgent is a fakeAgent that also implements rlenv.GapFillAgent.
type gapAgent struct {
	*fakeAgent
	gmu        sync.Mutex
	needsTable map[string]bool
	missing    map[string][]rlenv.IngredientShortfall
	grants     []grantCall
	reachable  []seedNearbyBlockCall
}

func (g *gapAgent) SeedReachableBlock(_ context.Context, block string, radius int) error {
	g.gmu.Lock()
	defer g.gmu.Unlock()
	g.reachable = append(g.reachable, seedNearbyBlockCall{blockName: block, radius: radius})
	return nil
}

func (g *gapAgent) GrantItem(_ context.Context, item string, ench map[string]int, count int) error {
	g.gmu.Lock()
	defer g.gmu.Unlock()
	g.grants = append(g.grants, grantCall{item, ench, count})
	return nil
}

func (g *gapAgent) CraftNeedsTable(item string) bool { return g.needsTable[item] }

func (g *gapAgent) MissingCraftIngredients(item string) []rlenv.IngredientShortfall {
	return g.missing[item]
}

func newGapEnv(t *testing.T, g *gapAgent, cfg rlenv.Config) *rlenv.Environment {
	t.Helper()
	env, err := rlenv.New(g, actions.NewRegistry(), cfg)
	if err != nil {
		t.Fatalf("rlenv.New: %v", err)
	}
	resetEnv(t, env)
	return env
}

func activate(t *testing.T, env *rlenv.Environment, o rlenv.TaskOverride) {
	t.Helper()
	o.SubgoalControlled = true
	if _, err := env.BeginSubgoalActivation(context.Background(), o); err != nil {
		t.Fatalf("BeginSubgoalActivation: %v", err)
	}
}

func producible(items ...string) func(string) bool {
	set := map[string]bool{}
	for _, i := range items {
		set[i] = true
	}
	return func(item string) bool { return set[item] }
}

func gapConfig(fill bool, prod func(string) bool) rlenv.Config {
	cfg := testConfig()
	cfg.SubgoalControlled = true
	cfg.SubgoalGapFill = fill
	cfg.SubgoalProducible = prod
	return cfg
}

func TestGapFillGrantsAMissingToolNoSubgoalCanProduce(t *testing.T) {
	g := &gapAgent{fakeAgent: newFakeAgent(0, 0, 0)}
	env := newGapEnv(t, g, gapConfig(true, producible("minecraft:wooden_pickaxe")))
	ench := map[string]int{"minecraft:efficiency": 5}
	activate(t, env, rlenv.TaskOverride{
		MineTargetBlock: "minecraft:coal_ore", MineTargetBuried: true,
		MineRequiredTool: "minecraft:netherite_pickaxe", MineRequiredToolEnchantments: ench,
	})
	if len(g.grants) != 1 || g.grants[0].item != "minecraft:netherite_pickaxe" || !reflect.DeepEqual(g.grants[0].enchantments, ench) {
		t.Fatalf("grants = %+v, want one enchanted netherite pickaxe", g.grants)
	}
	if len(g.reachable) != 0 || len(g.seedNearbyBlockCalls) != 0 {
		t.Fatalf("a buried mine target must not be seeded near the bot: %+v %+v", g.reachable, g.seedNearbyBlockCalls)
	}
}

func TestGapFillLeavesAProducibleToolToThePolicy(t *testing.T) {
	g := &gapAgent{fakeAgent: newFakeAgent(0, 0, 0)}
	env := newGapEnv(t, g, gapConfig(true, producible("minecraft:wooden_pickaxe")))
	activate(t, env, rlenv.TaskOverride{
		MineTargetBlock: "minecraft:coal_ore", MineTargetBuried: true,
		MineRequiredTool: "minecraft:wooden_pickaxe",
	})
	if len(g.grants) != 0 {
		t.Fatalf("grants = %+v, want none (a subgoal can craft it)", g.grants)
	}
}

func TestGapFillAlwaysPlacesACraftingTable(t *testing.T) {
	g := &gapAgent{
		fakeAgent:  newFakeAgent(0, 0, 0),
		needsTable: map[string]bool{"minecraft:bowl": true},
		missing: map[string][]rlenv.IngredientShortfall{
			"minecraft:bowl": {{Candidates: []string{"minecraft:oak_planks", "minecraft:birch_planks"}, Missing: 3}},
		},
	}
	// Planks are producible, the table is too - but a placed table is
	// always filled, and producible ingredients never are.
	env := newGapEnv(t, g, gapConfig(true, producible("minecraft:oak_planks", "minecraft:crafting_table", "minecraft:bowl")))
	activate(t, env, rlenv.TaskOverride{CraftTargetItem: "minecraft:bowl"})
	if len(g.reachable) != 1 || g.reachable[0].blockName != "minecraft:crafting_table" || g.reachable[0].radius != 32 {
		t.Fatalf("seedNearbyBlockCalls = %+v, want one crafting table within 32", g.reachable)
	}
	if len(g.grants) != 0 {
		t.Fatalf("grants = %+v, want none (planks are producible)", g.grants)
	}
}

func TestGapFillSkipsTheTableWhenOneIsVisible(t *testing.T) {
	g := &gapAgent{fakeAgent: newFakeAgent(0, 0, 0), needsTable: map[string]bool{"minecraft:bowl": true}}
	g.tableVisible = true
	env := newGapEnv(t, g, gapConfig(true, nil))
	activate(t, env, rlenv.TaskOverride{CraftTargetItem: "minecraft:bowl"})
	if len(g.reachable) != 0 {
		t.Fatalf("seedNearbyBlockCalls = %+v, want none (a table is in range)", g.reachable)
	}
}

func TestGapFillGrantsIngredientsNoSubgoalCanProduce(t *testing.T) {
	g := &gapAgent{
		fakeAgent: newFakeAgent(0, 0, 0),
		missing: map[string][]rlenv.IngredientShortfall{
			"minecraft:torch": {
				{Candidates: []string{"minecraft:coal", "minecraft:charcoal"}, Missing: 1},
				{Candidates: []string{"minecraft:stick"}, Missing: 1},
			},
		},
	}
	env := newGapEnv(t, g, gapConfig(true, producible("minecraft:stick")))
	activate(t, env, rlenv.TaskOverride{CraftTargetItem: "minecraft:torch"})
	want := []grantCall{{item: "minecraft:coal", count: 1}}
	if !reflect.DeepEqual(g.grants, want) {
		t.Fatalf("grants = %+v, want %+v (coal only; sticks are producible)", g.grants, want)
	}
}

func TestGapFillSeedsAMissingNonBuriedMineTarget(t *testing.T) {
	g := &gapAgent{fakeAgent: newFakeAgent(0, 0, 0)}
	env := newGapEnv(t, g, gapConfig(true, producible("minecraft:sand")))
	activate(t, env, rlenv.TaskOverride{MineTargetBlock: "minecraft:sand", MineSearchRadius: 16})
	if len(g.reachable) != 1 || g.reachable[0].blockName != "minecraft:sand" || g.reachable[0].radius != 16 {
		t.Fatalf("seedNearbyBlockCalls = %+v, want one sand block within 16", g.reachable)
	}
}

func TestGapFillOffChangesNothing(t *testing.T) {
	g := &gapAgent{fakeAgent: newFakeAgent(0, 0, 0), needsTable: map[string]bool{"minecraft:bowl": true}}
	env := newGapEnv(t, g, gapConfig(false, nil))
	activate(t, env, rlenv.TaskOverride{CraftTargetItem: "minecraft:bowl", MineRequiredTool: "minecraft:netherite_pickaxe"})
	if len(g.grants) != 0 || len(g.reachable) != 0 {
		t.Fatalf("with SubgoalGapFill off: grants %+v, seeds %+v, want none", g.grants, g.reachable)
	}
}
