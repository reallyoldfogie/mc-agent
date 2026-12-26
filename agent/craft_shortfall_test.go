package agent

import (
	"context"
	"strings"
	"testing"

	pk "github.com/Tnze/go-mc/net/packet"
	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"
)

type inventoryOnlyScreen struct{ inv mcscreen.Inventory }

func (s inventoryOnlyScreen) GetScreenByID(int) mcscreen.Container   { return nil }
func (s inventoryOnlyScreen) GetPlayerInventory() mcscreen.Inventory { return s.inv }
func (s inventoryOnlyScreen) GetCursorSlot() mcscreen.Slot           { return mcscreen.Slot{} }

// chestRecipeAgent is an agent holding planks oak planks, with a chest
// recipe (8 plank cells, the centre empty) as its only known recipe.
func chestRecipeAgent(t *testing.T, planks int) *agent {
	t.Helper()
	inv := mcscreen.NewInventory()
	if err := inv.OnSetSlot(36, mcscreen.Slot{ID: 5, Count: pk.VarInt(planks)}); err != nil {
		t.Fatal(err)
	}
	p := []string{"minecraft:oak_planks"}
	var chest craftingRecipe
	for i := range chest.grid {
		if i != 4 {
			chest.grid[i] = p
		}
	}
	a := &agent{screenMgr: inventoryOnlyScreen{inv}, itemMgr: fixedItemNames{5: "minecraft:oak_planks"}}
	a.craftingRecipesOnce.Do(func() {
		a.craftingRecipesCache = map[string]craftingRecipe{"minecraft:chest": chest}
	})
	return a
}

// TestCraftItemChecksWholeRecipeCountsFirst reproduces the 2026-12-26 live
// failure: a bot holding 3 planks asked for a chest "placed" all 8 cells,
// crafted slabs from the 3 that landed, and timed out waiting for a chest.
// It must now fail before opening a table or clicking anything (this agent
// has neither, so reaching them would fail differently).
func TestCraftItemChecksWholeRecipeCountsFirst(t *testing.T) {
	a := chestRecipeAgent(t, 3)
	if a.Craftable("minecraft:chest") {
		t.Fatal("Craftable reported a chest craftable with 3 of 8 planks")
	}
	err := a.CraftItem(context.Background(), "minecraft:chest")
	if err == nil || !strings.Contains(err.Error(), "missing ingredient (need 5 more of: minecraft:oak_planks)") {
		t.Fatalf("CraftItem err = %v, want a missing-ingredient error for 5 planks", err)
	}

	if !chestRecipeAgent(t, 8).Craftable("minecraft:chest") {
		t.Fatal("Craftable reported a chest not craftable with 8 planks")
	}
}
