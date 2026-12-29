package rlenv

import "testing"

func TestChainLogsNeededMatchesTheRecipes(t *testing.T) {
	cases := []struct {
		stage int
		goal  string
		logs  int
	}{
		{ChainGather, "", 1},
		{ChainTable, "", 1}, // 4 planks = 1 log
		{ChainPlace, "", 1},
		{ChainUse, "minecraft:bowl", 2},           // 4 + 3 = 7 planks
		{ChainUse, "minecraft:chest", 3},          // 4 + 8 = 12 planks
		{ChainUse, "minecraft:wooden_pickaxe", 3}, // 4 + 3 + 2 = 9 planks
	}
	for _, c := range cases {
		if got := ChainLogsNeeded(c.stage, c.goal); got != c.logs {
			t.Errorf("ChainLogsNeeded(%d, %q) = %d, want %d", c.stage, c.goal, got, c.logs)
		}
		if got := ChainTreeHeight(c.stage, c.goal); got != c.logs+1 {
			t.Errorf("ChainTreeHeight(%d, %q) = %d, want %d (one spare)", c.stage, c.goal, got, c.logs+1)
		}
	}
}

func TestNextChainCraft(t *testing.T) {
	inv := func(logs, planks, sticks, tables int) chainInventory {
		return chainInventory{logs: logs, planks: planks, sticks: sticks, tables: tables}
	}
	const bowl, chest, pick = "minecraft:bowl", "minecraft:chest", "minecraft:wooden_pickaxe"
	cases := []struct {
		name      string
		stage     int
		goal      string
		inv       chainInventory
		placed    bool
		reachable bool
		want      string
	}{
		{"gather crafts nothing", ChainGather, "", inv(2, 0, 0, 0), false, true, ""},
		{"nothing held", ChainTable, "", inv(0, 0, 0, 0), false, true, ""},
		{"a log becomes planks", ChainTable, "", inv(1, 0, 0, 0), false, true, chainPlanks},
		{"planks below four still need a log", ChainTable, "", inv(1, 2, 0, 0), false, true, chainPlanks},
		{"four planks become the table", ChainTable, "", inv(0, 4, 0, 0), false, true, chainTable},
		{"the table wins over more planks", ChainTable, "", inv(1, 4, 0, 0), false, true, chainTable},
		{"stage 2 is done once the table is held", ChainTable, "", inv(0, 0, 0, 1), false, true, ""},
		{"stage 3 stops at the table too", ChainPlace, "", inv(1, 0, 0, 1), false, true, ""},
		{"bowl: table held but unplaced waits for Place", ChainUse, bowl, inv(1, 0, 0, 1), false, true, ""},
		{"bowl: placed, planks short, log held", ChainUse, bowl, inv(1, 0, 0, 0), true, true, chainPlanks},
		{"bowl: placed, enough planks", ChainUse, bowl, inv(0, 3, 0, 0), true, true, bowl},
		{"bowl: placed, nothing left to craft from", ChainUse, bowl, inv(0, 2, 0, 0), true, true, ""},
		{"chest needs eight planks", ChainUse, chest, inv(1, 4, 0, 0), true, true, chainPlanks},
		{"chest with eight planks", ChainUse, chest, inv(0, 8, 0, 0), true, true, chest},
		{"pickaxe: sticks first", ChainUse, pick, inv(0, 5, 0, 0), true, true, chainStick},
		{"pickaxe: then the pickaxe", ChainUse, pick, inv(0, 3, 4, 0), true, true, pick},
		{"pickaxe: sticks need planks, so a log first", ChainUse, pick, inv(1, 1, 0, 0), true, true, chainPlanks},
		// Table placed but out of reach: the goal item itself is withheld
		// (it needs the real 3x3 table), but sticks/planks - which fit the
		// 2x2 inventory grid and need no table at all - are unaffected.
		{"bowl: placed but unreachable withholds the goal", ChainUse, bowl, inv(0, 3, 0, 0), true, false, ""},
		{"pickaxe: unreachable still allows sticks", ChainUse, pick, inv(0, 5, 0, 0), true, false, chainStick},
		{"pickaxe: unreachable still allows planks", ChainUse, pick, inv(1, 1, 0, 0), true, false, chainPlanks},
		{"pickaxe: unreachable withholds the pickaxe itself", ChainUse, pick, inv(0, 3, 4, 0), true, false, ""},
	}
	for _, c := range cases {
		if got := nextChainCraft(c.stage, c.goal, 1, c.inv, c.placed, c.reachable); got != c.want {
			t.Errorf("%s: nextChainCraft = %q, want %q", c.name, got, c.want)
		}
	}
}

// Simulates a whole stage-4 episode with the resolver making every craft
// decision, to show the recipes and the resolver agree end to end.
func TestChainResolverCompletesEveryGoalFromItsLogs(t *testing.T) {
	for goal, g := range chainGoals {
		inv := chainInventory{logs: ChainLogsNeeded(ChainUse, goal)}
		placed := false
		for step := 0; step < 30; step++ {
			if chainPlaceLegal(ChainUse, inv, placed) {
				inv.tables--
				placed = true
				continue
			}
			next := nextChainCraft(ChainUse, goal, 1, inv, placed, true) // reachable throughout: this test is about recipe sequencing, not reachability
			switch next {
			case "":
				t.Fatalf("%s: resolver stuck at %+v placed=%v after %d steps", goal, inv, placed, step)
			case chainPlanks:
				inv.logs--
				inv.planks += chainPlanksPerLog
			case chainTable:
				inv.planks -= chainTablePlanks
				inv.tables++
			case chainStick:
				inv.planks -= chainPlanksPerSticks
				inv.sticks += chainSticksPerCraft
			case goal:
				if inv.planks < g.planks || inv.sticks < g.sticks {
					t.Fatalf("%s: resolver crafted the goal without its ingredients: %+v", goal, inv)
				}
				goto crafted
			}
		}
		t.Fatalf("%s: never crafted the goal", goal)
	crafted:
	}
}

func TestChainPlaceLegal(t *testing.T) {
	if chainPlaceLegal(ChainTable, chainInventory{tables: 1}, false) {
		t.Error("placing must be illegal at stage 2, which ends at the table")
	}
	if !chainPlaceLegal(ChainPlace, chainInventory{tables: 1}, false) {
		t.Error("placing must be legal holding a table at stage 3")
	}
	if chainPlaceLegal(ChainUse, chainInventory{tables: 1}, true) {
		t.Error("placing must be illegal once a table is placed")
	}
	if chainPlaceLegal(ChainUse, chainInventory{}, false) {
		t.Error("placing must be illegal with no table held")
	}
}

func TestChainMilestonesPayOnceAndTheStageEndsOnItsOwnGoal(t *testing.T) {
	var s chainState
	if r, done := s.advance(ChainUse, chainInventory{}, false, false, false); r != 0 || done {
		t.Fatalf("empty: reward=%v done=%v", r, done)
	}
	if r, done := s.advance(ChainUse, chainInventory{logs: 1}, false, false, false); r != chainMilestoneBonus || done {
		t.Fatalf("first log: reward=%v done=%v, want one milestone", r, done)
	}
	if r, _ := s.advance(ChainUse, chainInventory{logs: 2}, false, false, false); r != 0 {
		t.Fatalf("more logs paid again: %v", r)
	}
	if r, _ := s.advance(ChainUse, chainInventory{planks: 4}, false, false, false); r != chainMilestoneBonus {
		t.Fatalf("planks: %v", r)
	}
	// crafting and un-crafting the same thing must not farm it
	if r, _ := s.advance(ChainUse, chainInventory{logs: 1}, false, false, false); r != 0 {
		t.Fatalf("logs reappearing paid again: %v", r)
	}
	if r, _ := s.advance(ChainUse, chainInventory{tables: 1}, false, false, false); r != chainMilestoneBonus {
		t.Fatalf("table item: %v", r)
	}
	if r, done := s.advance(ChainUse, chainInventory{}, true, false, false); r != chainMilestoneBonus || done {
		t.Fatalf("placed: reward=%v done=%v", r, done)
	}
	if r, done := s.advance(ChainUse, chainInventory{}, true, true, false); r != chainCompletionBonus || !done {
		t.Fatalf("goal: reward=%v done=%v, want the completion bonus and done", r, done)
	}
}

func TestChainStagesEndOnTheirOwnMilestone(t *testing.T) {
	cases := []struct {
		stage int
		inv   chainInventory
		placd bool
	}{
		{ChainGather, chainInventory{logs: 1}, false},
		{ChainTable, chainInventory{tables: 1}, false},
		{ChainPlace, chainInventory{}, true},
	}
	for _, c := range cases {
		var s chainState
		_, done := s.advance(c.stage, c.inv, c.placd, false, false)
		if !done {
			t.Errorf("stage %d did not end on its own milestone", c.stage)
		}
	}
	// stage 3 must not end merely because the table was crafted
	var s chainState
	if _, done := s.advance(ChainPlace, chainInventory{tables: 1}, false, false, false); done {
		t.Error("stage 3 ended when the table was crafted, before it was placed")
	}
	// the sum of intermediate milestones stays below the completion bonus
	if 3*chainMilestoneBonus >= chainCompletionBonus {
		t.Error("intermediate milestones must sum to less than the completion bonus")
	}
}

// TestChainMineStageMakesCraftingIntermediateAndMiningTerminal covers
// ChainMine (docs/plans/14-buried-block-mining-and-memory-map.md,
// mc-rsi-trainer, "Part 4"): unlike ChainUse, crafting the goal item no
// longer ends the episode — it pays the ordinary intermediate milestone
// bonus, and the episode instead ends once minedBuried fires. A second
// craft later in the same episode (plausible: the seeded tree leaves a
// spare log/materials margin) must not re-pay the milestone, which is
// exactly why craftedGoal needs a persistent flag unlike the old
// always-terminal goalCrafted shape.
func TestChainMineStageMakesCraftingIntermediateAndMiningTerminal(t *testing.T) {
	var s chainState
	// Reach every milestone up through "placed" first, as any ChainMine
	// episode would along the way.
	s.advance(ChainMine, chainInventory{logs: 1}, false, false, false)
	s.advance(ChainMine, chainInventory{planks: 4}, false, false, false)
	s.advance(ChainMine, chainInventory{tables: 1}, false, false, false)
	s.advance(ChainMine, chainInventory{}, true, false, false)

	r, done := s.advance(ChainMine, chainInventory{}, true, true, false)
	if done || r != chainMilestoneBonus {
		t.Fatalf("crafting the goal: reward=%v done=%v, want only the intermediate milestone", r, done)
	}
	// A second craft (e.g. leftover spare materials) must not re-pay it.
	if r, _ := s.advance(ChainMine, chainInventory{}, true, true, false); r != 0 {
		t.Fatalf("re-crafting paid the milestone again: %v", r)
	}
	// Mining anything else first (minedBuried still false) changes nothing.
	if r, done := s.advance(ChainMine, chainInventory{}, true, false, false); r != 0 || done {
		t.Fatalf("no-op step: reward=%v done=%v, want neither", r, done)
	}
	r, done = s.advance(ChainMine, chainInventory{}, true, false, true)
	if !done || r != chainCompletionBonus {
		t.Fatalf("mining the buried block: reward=%v done=%v, want the completion bonus and done", r, done)
	}
}

// TestChainStateFinalLatchIsPerActivation covers the plan 37 addendum's
// M5: ChainMine's final milestone pays once until minedBuried is cleared
// (BeginSubgoalActivation does that), while the earlier milestones'
// flags persist for the whole episode and never re-pay.
func TestChainStateFinalLatchIsPerActivation(t *testing.T) {
	var s chainState
	inv := chainInventory{logs: 1, planks: 4, tables: 1}
	if r, _ := s.advance(ChainMine, inv, true, true, false); r <= 0 {
		t.Fatalf("first advance paid %v, want the milestone bonuses", r)
	}
	r, done := s.advance(ChainMine, inv, true, true, true)
	if !done || r != chainCompletionBonus {
		t.Fatalf("first buried mine: reward %v done %v, want %v true", r, done, chainCompletionBonus)
	}
	if r, done := s.advance(ChainMine, inv, true, true, true); done || r != 0 {
		t.Fatalf("second buried mine in the same activation: reward %v done %v, want 0 false (latched)", r, done)
	}
	s.minedBuried = false // a new activation
	r, done = s.advance(ChainMine, inv, true, true, true)
	if !done || r != chainCompletionBonus {
		t.Fatalf("buried mine after a new activation: reward %v done %v, want only %v true (earlier milestones must not re-pay)", r, done, chainCompletionBonus)
	}
}

func TestNextChainCraftStopsAtTheGoalCount(t *testing.T) {
	const pickaxe = "minecraft:wooden_pickaxe"
	inv := chainInventory{planks: 9, sticks: 4, goals: 1}
	if got := nextChainCraft(ChainMine, pickaxe, 5, inv, true, true); got != pickaxe {
		t.Fatalf("1 of 5 held: next craft %q, want %q", got, pickaxe)
	}
	inv.goals = 5
	if got := nextChainCraft(ChainMine, pickaxe, 5, inv, true, true); got != "" {
		t.Fatalf("5 of 5 held: next craft %q, want nothing", got)
	}
	inv.goals = 1
	if got := nextChainCraft(ChainMine, pickaxe, 1, inv, true, true); got != "" {
		t.Fatalf("count 1, one held: next craft %q, want nothing", got)
	}
	if got := nextChainCraft(ChainMine, pickaxe, 0, chainInventory{planks: 9, sticks: 4}, true, true); got != pickaxe {
		t.Fatalf("count 0 (one), none held: next craft %q, want %q", got, pickaxe)
	}
}

func TestChainGoalProgressPaysEachNewCountOnce(t *testing.T) {
	var s chainState
	if got := s.payGoalProgress(1, 5); got != chainGoalProgressBonus {
		t.Fatalf("first of five: %v, want %v", got, chainGoalProgressBonus)
	}
	if got := s.payGoalProgress(3, 5); got != 2*chainGoalProgressBonus {
		t.Fatalf("up to three: %v, want %v", got, 2*chainGoalProgressBonus)
	}
	// One broke and was crafted again: the count it returns to is already paid.
	if got := s.payGoalProgress(3, 5); got != 0 {
		t.Fatalf("re-crafting a broken one: %v, want 0", got)
	}
	// The last one is the milestone's, not a progress bonus.
	if got := s.payGoalProgress(5, 5); got != 1*chainGoalProgressBonus {
		t.Fatalf("reaching five: %v, want one progress bonus (for the fourth)", got)
	}
	if got := s.payGoalProgress(1, 1); got != 0 {
		t.Fatalf("count one: %v, want 0", got)
	}
}
