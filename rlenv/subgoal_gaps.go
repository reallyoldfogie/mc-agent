package rlenv

import (
	"context"
	"log"
)

// Activation gap detection and filling - docs/plans/
// 37-hierarchical-rl-task-autonomy.md (mc-rsi-trainer, untracked), option
// (iv), decided 2026-12-25. On a new subgoal activation the bot only has
// what the base task's Seeder and earlier activations left it. The
// detector checks the current world and inventory for what the new task
// needs. The fill rule then fills only what no task in the active subgoal
// set can produce (Config.SubgoalProducible). The exception is a placed
// crafting table, which is always filled: the craft action never places
// one itself.

// Gap kinds.
const (
	GapMineTool        = "mine_tool"
	GapMineBlock       = "mine_block"
	GapCraftingTable   = "crafting_table"
	GapCraftIngredient = "craft_ingredient"
)

// ActivationGap is one thing the active task needs but doesn't have.
type ActivationGap struct {
	Kind string
	// Item is the tool, block or crafted item the gap is for.
	Item string
	// Candidates are the interchangeable items that would satisfy a
	// GapCraftIngredient gap (e.g. any plank type); Count is how many more
	// are needed.
	Candidates []string
	Count      int
}

// IngredientShortfall is one recipe ingredient the bot is short of: any of
// Candidates satisfies it, and Missing more are needed.
type IngredientShortfall struct {
	Candidates []string
	Missing    int
}

// GapFillAgent is the optional capability Config.SubgoalGapFill needs on
// top of SeedAgent.
type GapFillAgent interface {
	// GrantItem gives count of itemName (enchanted with enchantments, if
	// any) without clearing anything first, and waits for it to sync.
	GrantItem(ctx context.Context, itemName string, enchantments map[string]int, count int) error
	// CraftNeedsTable reports whether itemName's recipe needs a crafting
	// table's 3x3 grid.
	CraftNeedsTable(itemName string) bool
	// MissingCraftIngredients lists what itemName's recipe still lacks.
	MissingCraftIngredients(itemName string) []IngredientShortfall
	// SeedReachableBlock ensures blockName is placed where the bot can see
	// and reach it from where it stands now - in a tunnel as well as on
	// the surface - unless one is already visible within radius.
	SeedReachableBlock(ctx context.Context, blockName string, radius int) error
}

// craftTableGapRadius matches agent.CraftItem's own table search radius:
// a table farther than this can't be used by the craft action.
const craftTableGapRadius = 32

// activationGaps is the detector: what the task e.cfg currently holds needs
// and doesn't have. It reads e.mineVisible, so refreshMineTarget must have
// run for this task first. Tasks that seed at their goal (M4) and chain
// stages are skipped - Reset-time seeding and the chain itself cover them.
func (e *Environment) activationGaps(ctx context.Context) []ActivationGap {
	gfa, _ := e.agent.(GapFillAgent)
	var gaps []ActivationGap
	if e.cfg.MineRequiredTool != "" && e.agent.InventoryCount(e.cfg.MineRequiredTool) == 0 {
		gaps = append(gaps, ActivationGap{Kind: GapMineTool, Item: e.cfg.MineRequiredTool, Count: defaultMineRequiredToolCount})
	}
	if e.cfg.ChainStage > 0 || e.seedAtGoal() {
		return gaps
	}
	if e.cfg.MineTargetBlock != "" && !e.cfg.MineTargetBuried && !e.mineVisible {
		gaps = append(gaps, ActivationGap{Kind: GapMineBlock, Item: e.cfg.MineTargetBlock})
	}
	if e.cfg.CraftTargetItem != "" && gfa != nil {
		if gfa.CraftNeedsTable(e.cfg.CraftTargetItem) {
			_, _, _, found, err := e.agent.FindVisibleBlock(ctx, craftingTableBlock, craftTableGapRadius)
			if err != nil || !found {
				gaps = append(gaps, ActivationGap{Kind: GapCraftingTable, Item: e.cfg.CraftTargetItem})
			}
		}
		for _, s := range gfa.MissingCraftIngredients(e.cfg.CraftTargetItem) {
			gaps = append(gaps, ActivationGap{Kind: GapCraftIngredient, Item: e.cfg.CraftTargetItem, Candidates: s.Candidates, Count: s.Missing})
		}
	}
	return gaps
}

// gapProducible is the fill rule's test: true when some subgoal can produce
// what the gap needs, so the policy has to get it itself.
func (e *Environment) gapProducible(g ActivationGap) bool {
	if e.cfg.SubgoalProducible == nil {
		return false
	}
	switch g.Kind {
	case GapCraftingTable:
		return false // always placed (user decision 2026-12-25)
	case GapMineBlock:
		return false // a world block isn't produced by any task
	case GapCraftIngredient:
		for _, c := range g.Candidates {
			if e.cfg.SubgoalProducible(c) {
				return true
			}
		}
		return false
	default:
		return e.cfg.SubgoalProducible(g.Item)
	}
}

// fillActivationGaps detects the active task's gaps and fills every one the
// fill rule allows. A failed fill is logged and skipped: a missing
// requirement only makes this activation harder, while failing it would
// cost the whole episode. Reports whether a mine block was placed, so the
// caller can refresh the mine target.
func (e *Environment) fillActivationGaps(ctx context.Context) (placedMineBlock bool) {
	gfa, _ := e.agent.(GapFillAgent)
	for _, g := range e.activationGaps(ctx) {
		if e.gapProducible(g) {
			continue
		}
		var err error
		switch g.Kind {
		case GapMineTool:
			if gfa == nil {
				continue
			}
			err = gfa.GrantItem(ctx, g.Item, e.cfg.MineRequiredToolEnchantments, g.Count)
		case GapMineBlock:
			if gfa == nil {
				continue
			}
			radius := e.cfg.MineSearchRadius
			if radius <= 0 {
				radius = DefaultConfig().MineSearchRadius
			}
			if err = gfa.SeedReachableBlock(ctx, g.Item, radius); err == nil {
				placedMineBlock = true
			}
		case GapCraftingTable:
			if gfa == nil {
				continue
			}
			err = gfa.SeedReachableBlock(ctx, craftingTableBlock, craftTableGapRadius)
		case GapCraftIngredient:
			if gfa == nil || len(g.Candidates) == 0 {
				continue
			}
			err = gfa.GrantItem(ctx, g.Candidates[0], nil, g.Count)
		}
		if err != nil {
			if ctx.Err() != nil {
				return placedMineBlock
			}
			log.Printf("rlenv: subgoal activation %q: filling %s gap for %s: %v", e.currentSubgoalSeedKey(), g.Kind, g.Item, err)
		}
	}
	return placedMineBlock
}
