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

func TestReachableFloorCellInATunnel(t *testing.T) {
	// A 1x2 tunnel along +X at feet y=-10: air at y=-10 and -9 for every
	// x, z=0; solid stone everywhere else.
	solid := func(x, y, z int) (bool, bool) {
		if z == 0 && (y == -10 || y == -9) {
			return false, true
		}
		return true, true
	}
	x, y, z, ok := reachableFloorCell(5, -10, 0, solid)
	if !ok || y != -11 || z != 0 || (x != 6 && x != 4) {
		t.Fatalf("got (%d,%d,%d,%v), want the tunnel floor next to the bot (x 4 or 6, y -11, z 0)", x, y, z, ok)
	}
	// SeedNearbyBlock's fixed spot (x+2, y-1) would be (7, -11, 0): floor
	// too here, but on the surface the same rule picks the ground beside
	// the bot. A cell with no open air above is never chosen.
	allSolid := func(int, int, int) (bool, bool) { return true, true }
	if _, _, _, ok := reachableFloorCell(5, -10, 0, allSolid); ok {
		t.Fatal("a bot embedded in solid blocks has no reachable cell")
	}
	unloaded := func(int, int, int) (bool, bool) { return false, false }
	if _, _, _, ok := reachableFloorCell(5, -10, 0, unloaded); ok {
		t.Fatal("unloaded cells must not be chosen")
	}
}

func TestReachableFloorCellInAShaft(t *testing.T) {
	// A 1x1 shaft dug straight down at (5, z=0): open from y=-10 upward in
	// that column only. No floor cell beside the bot has open air above,
	// so a wall cell beside its feet is used - its face toward the bot is
	// exposed.
	solid := func(x, y, z int) (bool, bool) {
		if x == 5 && z == 0 && y >= -10 {
			return false, true
		}
		return true, true
	}
	x, y, z, ok := reachableFloorCell(5, -10, 0, solid)
	if !ok || y != -10 || !((x == 6 && z == 0) || (x == 4 && z == 0) || (x == 5 && (z == 1 || z == -1))) {
		t.Fatalf("got (%d,%d,%d,%v), want a wall cell beside the bot's feet at y -10", x, y, z, ok)
	}
}
