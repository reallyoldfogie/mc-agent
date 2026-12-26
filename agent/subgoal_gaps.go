package agent

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

var _ rlenv.GapFillAgent = (*agent)(nil)

// GrantItem gives count of itemName, enchanted with enchantments (full ID ->
// level) if any, and waits until this bot's own inventory shows the
// increase - see rlenv.GapFillAgent. Unlike SeedGiveItem/
// SeedGiveEnchantedItem it clears nothing first: it fills a gap mid-episode,
// where the bot's inventory holds what it gathered. If every slot is full,
// the server drops the item instead and the sync wait fails with an error.
func (a *agent) GrantItem(ctx context.Context, itemName string, enchantments map[string]int, count int) error {
	if a.cfg.RCON == nil {
		return fmt.Errorf("grant item: RCON not configured for this agent")
	}
	if count <= 0 {
		count = 1
	}
	before := a.InventoryCount(itemName)
	if _, err := a.cfg.RCON.Exec(ctx, giveCommand(a.cfg.Name, itemName, enchantments, count)); err != nil {
		return fmt.Errorf("grant %s via RCON: %w", normalizeItemName(itemName), err)
	}
	deadline := time.Now().Add(seedSyncTimeout)
	for a.InventoryCount(itemName) <= before {
		if !time.Now().Before(deadline) {
			return fmt.Errorf("grant item: gave %s but it never synced to this bot's inventory within %s (inventory full?)", normalizeItemName(itemName), seedSyncTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(seedSyncPollInterval):
		}
	}
	return nil
}

// giveCommand builds an RCON /give, using the 1.20.5+ item-component syntax
// for enchantments (see SeedGiveEnchantedItem for the confirmed format).
func giveCommand(player, itemName string, enchantments map[string]int, count int) string {
	normalized := normalizeItemName(itemName)
	if len(enchantments) == 0 {
		return fmt.Sprintf("give %s %s %d", player, normalized, count)
	}
	ids := make([]string, 0, len(enchantments))
	for id := range enchantments {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	levels := make([]string, 0, len(ids))
	for _, id := range ids {
		levels = append(levels, fmt.Sprintf("%q:%d", normalizeItemName(id), enchantments[id]))
	}
	return fmt.Sprintf("give %s %s[minecraft:enchantments={%s}] %d", player, normalized, strings.Join(levels, ","), count)
}

// CraftNeedsTable reports whether itemName's recipe needs a crafting table's
// 3x3 grid - see rlenv.GapFillAgent. An unknown recipe reports false.
func (a *agent) CraftNeedsTable(itemName string) bool {
	recipe, err := a.craftRecipeFor(itemName)
	if err != nil {
		return false
	}
	return !recipe.fitsInventoryGrid()
}

// MissingCraftIngredients lists what itemName's recipe still lacks - see
// rlenv.GapFillAgent. Grid cells that accept the same candidates (e.g. the
// three plank cells of a bowl) are grouped, and a group is short by however
// many cells the held candidates can't cover. An unknown recipe reports
// nothing.
func (a *agent) MissingCraftIngredients(itemName string) []rlenv.IngredientShortfall {
	recipe, err := a.craftRecipeFor(itemName)
	if err != nil {
		return nil
	}
	return missingIngredients(recipe.grid[:], a.InventoryCount)
}

// missingIngredients is MissingCraftIngredients' pure half, against an
// inventory-count function.
func missingIngredients(grid [][]string, have func(string) int) []rlenv.IngredientShortfall {
	type group struct {
		candidates []string
		needed     int
	}
	var order []string
	groups := map[string]*group{}
	for _, candidates := range grid {
		if len(candidates) == 0 {
			continue
		}
		key := strings.Join(candidates, "|")
		g, ok := groups[key]
		if !ok {
			g = &group{candidates: candidates}
			groups[key] = g
			order = append(order, key)
		}
		g.needed++
	}
	var out []rlenv.IngredientShortfall
	for _, key := range order {
		g := groups[key]
		held := 0
		for _, c := range g.candidates {
			held += have(c)
		}
		if held < g.needed {
			out = append(out, rlenv.IngredientShortfall{Candidates: append([]string(nil), g.candidates...), Missing: g.needed - held})
		}
	}
	return out
}

// reachableSeedOffsets are the floor cells SeedReachableBlock tries, nearest
// first: the four neighbours, the diagonals, then two blocks out.
var reachableSeedOffsets = [][2]int{
	{1, 0}, {-1, 0}, {0, 1}, {0, -1},
	{1, 1}, {1, -1}, {-1, 1}, {-1, -1},
	{2, 0}, {-2, 0}, {0, 2}, {0, -2},
}

// SeedReachableBlock is SeedNearbyBlock for a bot that may be anywhere,
// including a 1x2 mining tunnel - see rlenv.GapFillAgent. SeedNearbyBlock
// always replaces the block two +X of the bot and one down: the surface
// floor at Reset, but solid stone underground, where the placed block was
// neither visible nor reachable (found live 2026-12-25: every mid-episode
// crafting-table fill in a tunnel timed out). This replaces a block beside
// the bot that has a face open toward it (see reachableFloorCell), so the
// new block is visible and in reach. With no such cell it falls back to
// SeedNearbyBlock. A no-op if one is already visible within radius.
func (a *agent) SeedReachableBlock(ctx context.Context, blockName string, radius int) error {
	if a.cfg.RCON == nil {
		return fmt.Errorf("seed reachable block: RCON not configured for this agent")
	}
	if _, _, _, found, err := a.FindVisibleBlock(ctx, blockName, radius); err == nil && found {
		return nil
	}
	pos, ok := a.GetPositionSimple()
	if !ok {
		return fmt.Errorf("seed reachable block: position not yet known")
	}
	fx, fy, fz := int(math.Floor(pos.X)), int(math.Floor(pos.Y)), int(math.Floor(pos.Z))
	cx, cy, cz, found := reachableFloorCell(fx, fy, fz, a.solidAt)
	if !found {
		return a.SeedNearbyBlock(ctx, blockName, radius)
	}
	if _, err := a.cfg.RCON.SetBlock(ctx, int64(cx), int64(cy), int64(cz), normalizeItemName(blockName), "replace").Exec(ctx); err != nil {
		return fmt.Errorf("setblock via RCON: %w", err)
	}
	deadline := time.Now().Add(seedSyncTimeout)
	for {
		if _, _, _, found, err := a.FindVisibleBlock(ctx, blockName, radius); err == nil && found {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("seed reachable block: placed %s at (%d, %d, %d) but it never became visible to this bot within %s", blockName, cx, cy, cz, seedSyncTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(seedSyncPollInterval):
		}
	}
}

// solidAt reports (solid, loaded) for the block at integer coordinates.
func (a *agent) solidAt(x, y, z int) (solid, loaded bool) {
	state, ok := a.GetBlockAt(float64(x)+0.5, float64(y)+0.5, float64(z)+0.5)
	if !ok {
		return false, false
	}
	return a.IsSolid(state), true
}

// reachableFloorCell picks where SeedReachableBlock places its block,
// around the bot's feet block (fx, fy, fz):
//
//  1. the first reachableSeedOffsets floor cell that is solid with an
//     open, loaded cell above it (the surface, or a tunnel's floor);
//  2. otherwise a solid wall cell beside the bot's feet or head (a 1x1
//     shaft dug straight down, found live 2026-12-25 - mine_buried bots
//     have no open floor beside them). Its face toward the bot is exposed
//     because the bot's own cell is open.
func reachableFloorCell(fx, fy, fz int, solidAt func(x, y, z int) (solid, loaded bool)) (x, y, z int, found bool) {
	for _, o := range reachableSeedOffsets {
		cx, cz := fx+o[0], fz+o[1]
		floor, floorLoaded := solidAt(cx, fy-1, cz)
		above, aboveLoaded := solidAt(cx, fy, cz)
		if floorLoaded && aboveLoaded && floor && !above {
			return cx, fy - 1, cz, true
		}
	}
	for _, dy := range []int{0, 1} {
		if own, ok := solidAt(fx, fy+dy, fz); !ok || own {
			continue
		}
		for _, o := range reachableSeedOffsets[:4] {
			if wall, ok := solidAt(fx+o[0], fy+dy, fz+o[1]); ok && wall {
				return fx + o[0], fy + dy, fz + o[1], true
			}
		}
	}
	return 0, 0, 0, false
}
