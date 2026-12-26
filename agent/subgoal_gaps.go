package agent

import (
	"context"
	"fmt"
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
