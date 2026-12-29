package agent

import "testing"

func TestCraftIngredientAmountsScaleWithTheCount(t *testing.T) {
	var chest craftingRecipe
	for i := range chest.grid {
		if i != 4 { // a ring of 8 planks
			chest.grid[i] = []string{"minecraft:oak_planks"}
		}
	}
	if got := craftIngredientAmounts(chest, 1)["minecraft:oak_planks"]; got != seedGiveCount {
		t.Fatalf("one chest: %d planks, want seedGiveCount (%d)", got, seedGiveCount)
	}
	if got := craftIngredientAmounts(chest, 5)["minecraft:oak_planks"]; got != 40 {
		t.Fatalf("five chests: %d planks, want 40", got)
	}
	var torch craftingRecipe
	torch.grid[0] = []string{"minecraft:coal", "minecraft:charcoal"}
	torch.grid[3] = []string{"minecraft:stick"}
	got := craftIngredientAmounts(torch, 3)
	if got["minecraft:coal"] != seedGiveCount || got["minecraft:stick"] != seedGiveCount {
		t.Fatalf("three torches: %v, want seedGiveCount of each (already enough)", got)
	}
	if _, ok := got["minecraft:charcoal"]; ok {
		t.Fatal("an alternative candidate was given too; only the first is")
	}
	if got := craftIngredientAmounts(chest, 0)["minecraft:oak_planks"]; got != seedGiveCount {
		t.Fatalf("count 0: %d, want the count-1 amount", got)
	}
}
