package agent

import (
	"reflect"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

func TestMissingIngredientsGroupsInterchangeableCells(t *testing.T) {
	planks := []string{"minecraft:oak_planks", "minecraft:birch_planks"}
	// A bowl: three plank cells.
	grid := [][]string{planks, nil, planks, nil, planks, nil, nil, nil, nil}
	held := map[string]int{"minecraft:oak_planks": 1, "minecraft:birch_planks": 1}
	got := missingIngredients(grid, func(i string) int { return held[i] })
	want := []rlenv.IngredientShortfall{{Candidates: planks, Missing: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("missing = %+v, want %+v (mixed plank types count together)", got, want)
	}
	held["minecraft:oak_planks"] = 2
	if got := missingIngredients(grid, func(i string) int { return held[i] }); len(got) != 0 {
		t.Fatalf("missing = %+v, want none", got)
	}
}

func TestGiveCommandFormats(t *testing.T) {
	if got := giveCommand("Bot", "netherite_pickaxe", nil, 1); got != "give Bot minecraft:netherite_pickaxe 1" {
		t.Fatalf("plain give = %q", got)
	}
	got := giveCommand("Bot", "minecraft:netherite_pickaxe", map[string]int{"minecraft:efficiency": 5, "unbreaking": 3}, 1)
	want := `give Bot minecraft:netherite_pickaxe[minecraft:enchantments={"minecraft:efficiency":5,"minecraft:unbreaking":3}] 1`
	if got != want {
		t.Fatalf("enchanted give = %q, want %q", got, want)
	}
}
