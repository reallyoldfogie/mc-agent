package rlenv

import "math"

// The multi-step crafting chain (docs/plans/12 in mc-rsi-trainer): a tree
// out of sight -> mine logs -> craft planks -> craft a crafting table ->
// place it -> craft a goal item at it. Config.ChainStage picks how far along
// the chain an episode is asked to go.
//
// Everything here is plain logic over inventory counts, so the environment's
// use of it is thin and this can be tested exhaustively without a bot.

// Chain stages (Config.ChainStage). 0 means no chain.
const (
	// ChainGather: mine a log and have it in the inventory.
	ChainGather = 1
	// ChainTable: ... craft planks and a crafting table.
	ChainTable = 2
	// ChainPlace: ... place the table.
	ChainPlace = 3
	// ChainUse: ... craft the goal item (Config.CraftTargetItem) at the
	// placed table.
	ChainUse = 4
	// ChainMine: ... then find and mine Config.ChainMineTargetBlock, a
	// block buried in the shared working-area template's underground
	// stone band (docs/plans/14-buried-block-mining-and-memory-map.md,
	// mc-rsi-trainer) — "chain_buried_mining": the agent starts from
	// scratch and has to craft its own pickaxe before it can dig, as
	// opposed to the simpler mine_buried task, which starts with one
	// already in inventory. Reuses every earlier stage's gather/craft/
	// place machinery unchanged; see Environment.mineTargetBlockInUse for
	// how the mine-target tracking itself switches from the gathered log
	// to the buried block once the goal item is crafted.
	ChainMine = 5
)

const (
	chainLog    = "minecraft:oak_log"
	chainPlanks = "minecraft:oak_planks"
	chainStick  = "minecraft:stick"
	chainTable  = "minecraft:crafting_table"

	// chainMilestoneBonus is paid once, the first time each intermediate
	// milestone of the episode's chain is reached; chainCompletionBonus when
	// the stage's own goal is. Three or four milestones sum to well under
	// the completion bonus, so finishing always beats collecting milestones,
	// and each is paid once so crafting and un-crafting cannot farm them.
	chainMilestoneBonus  float32 = 2.0
	chainCompletionBonus float32 = 10.0
	// chainGoalProgressBonus is paid for each goal item crafted before the
	// last one of a Config.CraftGoalCount above one; well under the
	// milestone bonus, so stopping short never pays better.
	chainGoalProgressBonus float32 = 1.0
	chainPlanksPerLog              = 4
	chainTablePlanks               = 4
	chainSticksPerCraft            = 4
	chainPlanksPerSticks           = 2
	chainTreeSpareLogs             = 1
	// chainTreeMaxColumn is the most logs one seeded column holds: a bot
	// on the ground can reach about this high, so a taller tree is seeded
	// as several columns instead (ChainTreeColumns).
	chainTreeMaxColumn      = 4
	chainInventoryCountNorm = 8.0
)

// chainGoalRecipe is what a stage-4 goal item costs in planks and sticks.
type chainGoalRecipe struct{ planks, sticks int }

// chainGoals are the goal items a stage-4 episode can ask for.
var chainGoals = map[string]chainGoalRecipe{
	"minecraft:bowl":           {planks: 3},
	"minecraft:chest":          {planks: 8},
	"minecraft:wooden_pickaxe": {planks: 3, sticks: 2},
}

// ChainGoalKnown reports whether item can be a stage-4 goal.
func ChainGoalKnown(item string) bool {
	_, ok := chainGoals[item]
	return ok
}

// chainInventory is the slice of the inventory the chain cares about.
// goals is the held count of the episode's goal item.
type chainInventory struct {
	logs, planks, sticks, tables, goals int
}

// chainGoalCount is Config.CraftGoalCount as the chain uses it: at least one.
func chainGoalCount(count int) int {
	if count < 1 {
		return 1
	}
	return count
}

// chainPlanksNeeded is how many planks a stage's whole chain consumes when
// it asks for count goal items.
func chainPlanksNeeded(stage int, goal string, count int) int {
	need := 0
	if stage >= ChainTable {
		need += chainTablePlanks
	}
	if stage >= ChainUse {
		count = chainGoalCount(count)
		g := chainGoals[goal]
		need += g.planks * count
		if g.sticks > 0 {
			need += chainPlanksPerSticks * ((g.sticks*count + chainSticksPerCraft - 1) / chainSticksPerCraft)
		}
	}
	return need
}

// ChainLogsNeeded is how many logs an episode at this stage (and goal item,
// for stage 4) consumes: what it takes to make its planks, at least one.
func ChainLogsNeeded(stage int, goal string) int {
	return ChainLogsNeededFor(stage, goal, 1)
}

// ChainLogsNeededFor is ChainLogsNeeded for an episode asking for count goal
// items (Config.CraftGoalCount).
func ChainLogsNeededFor(stage int, goal string, count int) int {
	logs := int(math.Ceil(float64(chainPlanksNeeded(stage, goal, count)) / chainPlanksPerLog))
	if logs < 1 {
		logs = 1
	}
	return logs
}

// ChainTreeHeight is how many logs the seeded tree has: the logs the chain
// needs plus a spare, so a dropped or missed log does not make an episode
// unwinnable.
func ChainTreeHeight(stage int, goal string) int {
	return ChainTreeLogs(stage, goal, 1)
}

// ChainTreeLogs is ChainTreeHeight for an episode asking for count goal
// items: the total logs seeded, across every column (ChainTreeColumns).
func ChainTreeLogs(stage int, goal string, count int) int {
	return ChainLogsNeededFor(stage, goal, count) + chainTreeSpareLogs
}

// ChainTreeColumns splits logs into the heights of the seeded tree's
// columns, none taller than a bot on the ground can reach.
func ChainTreeColumns(logs int) []int {
	var columns []int
	for logs > 0 {
		h := min(logs, chainTreeMaxColumn)
		columns = append(columns, h)
		logs -= h
	}
	return columns
}

// chainTreeColumnOffset is where column i of the seeded tree stands
// relative to the first, two blocks apart so the bot can reach each from
// between them.
func chainTreeColumnOffset(i int) (dx, dz int) {
	offsets := [][2]int{{0, 0}, {2, 0}, {0, 2}, {2, 2}, {-2, 0}, {0, -2}, {-2, -2}, {2, -2}, {-2, 2}}
	o := offsets[i%len(offsets)]
	return o[0], o[1]
}

// nextChainCraft is what "craft" should craft right now for a chain episode:
// the next missing link toward the stage's goal, given what is held and
// whether the table is placed. Empty means nothing useful can be crafted
// yet (mine more logs, or place the table).
//
// tableReachable is ignored for every recipe except the stage's own goal
// item: planks/sticks/the table itself all fit the 2x2 inventory grid (no
// table needed - agent.CraftItem's own fitsInventoryGrid), but the goal
// items here (bowl/chest/wooden_pickaxe) don't, so crafting one for real
// requires the agent to actually find and reach a crafting table
// (agent.openCraftingTable's FindVisibleBlock+ApproachBlock, within
// craftTableReachRadius). tablePlaced only means a table exists somewhere
// in the world at the remembered coordinates - nothing about whether the
// bot can currently get to it. Found live 2026-11-17 (mc-rsi-trainer
// rsi_chain_truncation_stage_total): without this, a chain episode that
// wandered away from (or lost line-of-sight to, e.g. by digging
// underground) its placed table kept suggesting/legalizing the goal craft
// forever, so the agent burned the rest of its step budget on repeated
// silent craft failures instead of doing anything else.
//
// The policy still has to learn when to gather, craft and place (and now,
// implicitly, to get back within reach before trying to craft the goal);
// this only spares it choosing between recipes.
//
// count is how many goal items the episode asks for (Config.CraftGoalCount):
// once that many are held, nothing more is suggested.
func nextChainCraft(stage int, goal string, count int, inv chainInventory, tablePlaced, tableReachable bool) string {
	if stage < ChainTable {
		return ""
	}
	haveTable := inv.tables > 0 || tablePlaced
	if !haveTable {
		switch {
		case inv.planks >= chainTablePlanks:
			return chainTable
		case inv.logs > 0:
			return chainPlanks
		}
		return ""
	}
	if stage < ChainUse || !tablePlaced {
		// Stages 2 and 3 end at the table; stage 4 needs it placed first.
		return ""
	}
	if inv.goals >= chainGoalCount(count) {
		return ""
	}
	g := chainGoals[goal]
	switch {
	case g.sticks > 0 && inv.sticks < g.sticks:
		if inv.planks >= chainPlanksPerSticks {
			return chainStick
		}
		if inv.logs > 0 {
			return chainPlanks
		}
		return ""
	case inv.planks >= g.planks:
		if !tableReachable {
			// Nothing else useful to craft right now - the only thing left
			// is the goal item itself, and that needs a table the bot can't
			// currently get to.
			return ""
		}
		return goal
	case inv.logs > 0:
		return chainPlanks
	}
	return ""
}

// chainPlaceLegal reports whether placing the table makes sense now: one is
// held and none is placed yet, in an episode that reaches that far.
func chainPlaceLegal(stage int, inv chainInventory, tablePlaced bool) bool {
	return stage >= ChainPlace && inv.tables > 0 && !tablePlaced
}

// chainState tracks which milestones an episode has reached; each pays once.
type chainState struct {
	gotLog, gotPlanks, gotTable, placed bool
	// craftedGoal is whether the goal item has already been crafted once
	// this episode. Unlike the old ChainUse-only shape (where crafting the
	// goal item was always the terminal milestone, ending the episode the
	// instant it happened, so a persistent flag was never needed - a fresh
	// per-call bool sufficed), ChainMine continues *past* this milestone:
	// a persistent flag stops a second, incidental craft later in the same
	// episode (plausible — the seeded tree deliberately leaves a spare
	// log/materials margin) from re-paying chainMilestoneBonus.
	craftedGoal bool
	// minedBuried latches ChainMine's final milestone. Outside
	// Config.SubgoalControlled it never matters (that milestone ends the
	// episode, and Reset zeroes chainState). Under subgoal control the
	// episode keeps going, so without a latch every further buried block
	// mined would re-pay chainCompletionBonus and re-signal completion.
	// Unlike the other flags, which persist for the whole outer episode
	// (each milestone pays once per episode, so a later chain activation
	// picks up where an earlier one left off), this one is cleared per
	// subgoal activation by Environment.BeginSubgoalActivation: a new
	// activation's goal is to mine another buried block, which is genuine
	// new work, not a farmable re-derivation from held inventory.
	minedBuried bool
	// goalsPaid is the highest goal-item count already paid a progress
	// bonus for (payGoalProgress), so a goal item that breaks and is
	// crafted again does not pay twice.
	goalsPaid int
}

// payGoalProgress returns the bonus for goal items crafted toward a
// Config.CraftGoalCount above one: chainGoalProgressBonus for each newly
// reached count below count itself (reaching count is the craftedGoal
// milestone's own bonus). held is the goal item count after the craft.
func (s *chainState) payGoalProgress(held, count int) float32 {
	top := min(held, count-1)
	if top <= s.goalsPaid {
		return 0
	}
	newly := top - s.goalsPaid
	s.goalsPaid = top
	return chainGoalProgressBonus * float32(newly)
}

// advance folds the inventory and table state after a step into the state
// and returns the reward it earns and whether the episode's stage is
// complete. goalCrafted is whether the goal item's count rose this step
// (meaningful at ChainUse and ChainMine); minedBuried is whether
// Config.ChainMineTargetBlock was mined this step (only meaningful at
// ChainMine, see Environment.mineTargetBlockInUse).
func (s *chainState) advance(stage int, inv chainInventory, tablePlaced, goalCrafted, minedBuried bool) (reward float32, done bool) {
	// Milestones in chain order; completion is whichever one the stage ends on.
	type milestone struct {
		reached bool
		flag    *bool
	}
	ms := []milestone{
		{inv.logs > 0, &s.gotLog},
		{inv.planks > 0, &s.gotPlanks},
		{inv.tables > 0 || tablePlaced, &s.gotTable},
		{tablePlaced, &s.placed},
		{goalCrafted, &s.craftedGoal},
		{minedBuried, &s.minedBuried},
	}
	end := map[int]int{ChainGather: 0, ChainTable: 2, ChainPlace: 3, ChainUse: 4, ChainMine: 5}[stage]
	for i, m := range ms {
		if i > end || !m.reached || *m.flag {
			continue
		}
		*m.flag = true
		if i == end {
			reward += chainCompletionBonus
			done = true
		} else {
			reward += chainMilestoneBonus
		}
	}
	return reward, done
}
