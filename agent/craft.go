package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	agentutils "github.com/reallyoldfogie/mc-agent/utils"
	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"
)

// inventoryGridSize is the player-inventory crafting grid's width/height (a
// 2x2 grid, window 0 slots 1-4 - see agent/adapters.go's window-0 layout
// comment: "0=craft output, 1-4=craft grid"). tableGridSize is a real
// crafting table's 3x3 grid (window type 12, slots 1-9 - see
// craftingTableLayout). Every craftingRecipe is stored as a 3x3
// (tableGridSize) row-major grid regardless of which layout it ends up
// executing against; fitsInventoryGrid decides whether the smaller layout
// suffices (see docs/plans/CRAFTING_TABLE_3X3_PLAN.md).
const (
	inventoryGridSize = 2
	tableGridSize     = 3
)

const (
	craftingShapedType    = "minecraft:crafting_shaped"
	craftingShapelessType = "minecraft:crafting_shapeless"
)

// craftOutputTimeout bounds how long CraftItem waits for the server to
// populate the result slot after ingredients are placed.
const craftOutputTimeout = 2 * time.Second

// craftIngredientSlotStart is the first main-inventory slot index in
// window 0 (see agent/adapters.go's window-0 layout comment: 0=craft
// output, 1-4=craft grid, 5-8=armor, 9-35=main, 36-44=hotbar). Ingredient
// search (findIngredientSlot) is restricted to this index and beyond -
// never the output/grid/armor slots before it - so placing one unit of a
// multi-unit ingredient (e.g. "stick" needs 2 planks, in two different grid
// slots) can't "re-find" the unit just placed into the grid itself and
// shuffle it to the other grid slot instead of pulling a fresh one from the
// inventory.
//
// Found live, not anticipated: models.CommandAgent's existing
// FindSlotWith (agent/item_search.go) scans the *entire* window-0 slot
// array including the grid, and grid slots sort earlier in that array than
// main-inventory slots - so a naive second FindSlotWith call after the
// first ingredient placement reliably rediscovers the just-placed item
// instead of the next one, silently crafting the wrong thing (e.g. a
// single stray plank in the grid matches "oak_button", not "stick") rather
// than erroring. Confirmed via testing/craft_test.go before this fix: an
// oak_button appeared in inventory instead of the requested stick.
//
// A crafting table window has its own, larger inventory-start offset - see
// craftTableContainerSlots - so this constant is only ever used via
// inventoryGridLayout, never hardcoded elsewhere.
const craftIngredientSlotStart = 9

// findIngredientSlot searches a window's main inventory + hotbar (slots
// layout.inventoryStart and up) for itemName - mirroring FindSlotWith's
// matching logic, but scoped to that range; see craftIngredientSlotStart's
// doc comment for why FindSlotWith itself isn't safe to reuse here. Reads
// via craftWindowSlots (not a.GetInventory() directly) so the search looks
// at the right window whether it's the player's own or a crafting table's.
func (a *agent) findIngredientSlot(itemName string, layout craftWindowLayout) (int, bool, error) {
	slots, err := a.craftWindowSlots(layout)
	if err != nil {
		return -1, false, err
	}
	a.itemMgrMu.RLock()
	itemMgr := a.itemMgr
	a.itemMgrMu.RUnlock()
	if itemMgr == nil {
		return -1, false, fmt.Errorf("item manager not initialized")
	}

	normalized := normalizeItemName(itemName)
	for idx := layout.inventoryStart; idx < len(slots); idx++ {
		if slots[idx].Count <= 0 {
			continue
		}
		if normalizeItemName(itemMgr.GetItemNameByID(int32(slots[idx].ID))) == normalized {
			return idx, true, nil
		}
	}
	return -1, false, nil
}

// craftingRecipe is a recipe resolved from cached datapack JSON (see
// loadCraftingRecipes) into exactly what CraftItem needs: a 3x3
// (tableGridSize), row-major grid of ingredient candidates - grid[row*3+col]
// - for each of tableGridSize*tableGridSize possible slots, the list of item
// names that would satisfy that position (a single name for a
// concrete-item ingredient, several for a tag reference, e.g.
// "#minecraft:planks" resolves to every plank variant - see
// resolveIngredient). A nil/empty entry means that grid cell must stay
// empty for this recipe.
//
// Shaped recipes populate cells at their real pattern position. Shapeless
// recipes have no real position - resolveIngredient's caller (recipeGrid)
// packs them via shapelessGridSlotOrder so that a shapeless recipe with 4 or
// fewer ingredients still lands entirely in the top-left 2x2 sub-region
// (see fitsInventoryGrid) rather than spilling into column/row 2 by
// coincidence of iteration order.
//
// fitsInventory is computed once, when the recipe is built (see
// loadCraftingRecipes / fitsInventoryGrid), rather than recomputed on every
// fitsInventoryGrid() call.
type craftingRecipe struct {
	grid          [tableGridSize * tableGridSize][]string
	fitsInventory bool
}

// fitsInventoryGrid reports whether this recipe can be crafted using the
// player's own 2x2 inventory grid (window 0) rather than needing a real
// crafting table's 3x3 grid.
func (r craftingRecipe) fitsInventoryGrid() bool {
	return r.fitsInventory
}

// fitsInventoryGrid reports whether every populated cell of a raw 3x3
// recipe grid falls within the top-left 2x2 sub-region (row < 2 && col < 2
// in the row-major tableGridSize indexing) - a pure function of the grid's
// shape, not the recipe it came from, so unit tests can call it directly
// against recipeGrid's output.
func fitsInventoryGrid(grid [tableGridSize * tableGridSize][]string) bool {
	for i, candidates := range grid {
		if len(candidates) == 0 {
			continue
		}
		row, col := i/tableGridSize, i%tableGridSize
		if row >= inventoryGridSize || col >= inventoryGridSize {
			return false
		}
	}
	return true
}

// shapelessGridSlotOrder maps a shapeless recipe's Nth ingredient (0-based -
// order is otherwise irrelevant for shapeless matching) to a grid index.
// The first 4 ingredients land on the top-left 2x2 sub-region (row-major:
// (0,0),(0,1),(1,0),(1,1)) so a shapeless recipe with 4 or fewer ingredients
// satisfies fitsInventoryGrid; the remaining 5 fill out the rest of the 3x3
// grid row-major (row 0 col 2, then row 2), reachable only via a crafting
// table.
var shapelessGridSlotOrder = [tableGridSize * tableGridSize]int{0, 1, 3, 4, 2, 5, 6, 7, 8}

// rawRecipeJSON mirrors the standard datapack recipe schema (verified
// directly against this codebase's own cached data_generator output - see
// docs/plans/RL_ACTION_SPACE_EXPANSION.md Phase 3's "Current State" table).
// Only the fields crafting_shaped/crafting_shapeless recipes use are
// captured; other recipe types (smelting, stonecutting, smithing, ...)
// don't populate Pattern/Ingredients and are filtered out by Type before
// these fields are read.
type rawRecipeJSON struct {
	Type        string                   `json:"type"`
	Key         map[string]ingredientRef `json:"key"`
	Pattern     []string                 `json:"pattern"`
	Ingredients []ingredientRef          `json:"ingredients"`
	Result      struct {
		ID    string `json:"id"`
		Count int    `json:"count"`
	} `json:"result"`
}

// ingredientListPrefix/ingredientListSeparator encode a recipe
// ingredient's third on-disk schema variant - a raw JSON array of
// concrete item alternatives (e.g. torch.json's own
// "X": ["minecraft:coal", "minecraft:charcoal"], vanilla's "any of these
// items" ingredient form, distinct from both a single item id and a
// "#namespace:tag" tag reference) - into one ingredientRef string, so the
// rest of this file's single-descriptor-per-grid-cell pipeline
// (rawRecipeJSON.Key/Ingredients -> resolveIngredient) doesn't need a
// parallel []string case threaded through it. resolveIngredient splits
// a descriptor with this prefix back apart on the separator rather than
// treating the joined string as one (unresolvable) item id or (malformed)
// tag reference. Neither character can appear in a real item id or tag
// reference (both are restricted to [a-z0-9_.-] plus ':' and a leading
// '#'), so there's no collision risk with a genuine descriptor.
//
// Found live: ingredientRef.UnmarshalJSON only handled the flat-string and
// {item,tag}-object variants, so torch.json's array-form "X" key failed
// json.Unmarshal(raw, &rj) outright - loadCraftingRecipes' per-file
// best-effort `continue` on that error then silently dropped the entire
// recipe, not just that one ingredient, surfacing as "no known crafting
// recipe for minecraft:torch" despite the file being valid and present.
const (
	ingredientListPrefix    = "$"
	ingredientListSeparator = "\x1f"
)

// ingredientRef is one recipe ingredient descriptor, decoded from any of
// three on-disk schema variants observed across this codebase's own cached
// recipe JSON for otherwise-identical or sibling recipes: a flat string
// ("minecraft:iron_ingot", or the tag-reference form "#minecraft:planks") -
// used from version 1.21.2 onward - an older object form
// ({"item": "minecraft:iron_ingot"} or {"tag": "minecraft:planks"}) - the
// only form seen in 1.21.1's cache - or a raw array of alternative item ids
// (see ingredientListPrefix). Confirmed by direct comparison of the same
// recipe (e.g. stick.json) across versions, not assumed. Normalizes to the
// same flat-string shape resolveIngredient already expects either way, so
// the rest of this file doesn't need to know which variant it came from.
type ingredientRef string

func (r *ingredientRef) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*r = ingredientRef(s)
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err == nil {
		*r = ingredientRef(ingredientListPrefix + strings.Join(list, ingredientListSeparator))
		return nil
	}
	var obj struct {
		Item string `json:"item"`
		Tag  string `json:"tag"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	if obj.Tag != "" {
		*r = ingredientRef("#" + obj.Tag)
		return nil
	}
	*r = ingredientRef(obj.Item)
	return nil
}

// rawTagJSON mirrors the standard datapack item-tag schema
// (data/<namespace>/tags/item/<name>.json - same cached data_generator
// tree recipes come from).
type rawTagJSON struct {
	Values []string `json:"values"`
}

// craftingRecipeDataDir returns the cached data_generator "data" directory
// for the connected version - the same tree
// agent.downloadJarsAndGenerateReports populates unconditionally at Init,
// containing both data/minecraft/recipe/*.json and
// data/<namespace>/tags/item/*.json. No field on *agent stores this path
// (downloadJarsAndGenerateReports doesn't either); recomputed here the same
// way that function computes it.
func (a *agent) craftingRecipeDataDir() (string, error) {
	baseCacheDir, err := agentutils.FindOrCreateCacheDir()
	if err != nil {
		return "", fmt.Errorf("find cache directory: %w", err)
	}
	return filepath.Join(baseCacheDir, "downloads", a.cfg.Version, "data_generator", "data"), nil
}

// loadCraftingRecipes returns an index of craftable recipes (2x2
// inventory grid or 3x3 crafting table - see fitsInventoryGrid) keyed by
// normalized result item name, loading and parsing every cached recipe
// JSON file for the connected version on the *first* call and reusing
// that result (via craftingRecipesOnce) for every call after - the
// underlying files never change during one connected session, so this is
// a pure, behavior-preserving cache, not a semantic change.
//
// Was previously reloaded from disk and re-parsed on every single
// CraftItem/SeedCraftIngredients call ("a few hundred small JSON files,
// acceptable for a command that isn't called in a tight loop" per this
// function's own earlier doc comment) - found live (2026-09-23,
// cmd/rsi-train's -parallel-envs x tick-rate scaling investigation) to
// actually be 1,373 files for 1.21.5's cached data_generator output, and
// very much in a tight loop once curriculum-driven training calls this
// repeatedly across several concurrently-running agents - real, avoidable
// I/O contention that plausibly contributed to a separate finding from
// the same investigation (bursty, multi-agent-synchronized pathfinding
// failures, consistent with system-wide I/O/scheduler pressure during a
// craft-heavy burst).
func (a *agent) loadCraftingRecipes() (map[string]craftingRecipe, error) {
	a.craftingRecipesOnce.Do(func() {
		a.craftingRecipesCache, a.craftingRecipesCacheErr = a.loadCraftingRecipesUncached()
	})
	return a.craftingRecipesCache, a.craftingRecipesCacheErr
}

// loadCraftingRecipesUncached does the actual disk read/parse work
// loadCraftingRecipes now only performs once per agent - see that
// function's own doc comment. Only minecraft:crafting_shaped/
// crafting_shapeless recipes that fit within a 3x3 grid are indexed -
// smelting/stonecutting/smithing/etc., and dynamic crafting_special_*
// recipes (armor dye, book cloning, ...), are out of scope entirely (see
// docs/plans/CRAFTING_TABLE_3X3_PLAN.md's cross-cutting notes). If
// multiple recipes produce the same result item, only the first one
// encountered (directory iteration order, not otherwise meaningful) is
// kept.
func (a *agent) loadCraftingRecipesUncached() (map[string]craftingRecipe, error) {
	dataDir, err := a.craftingRecipeDataDir()
	if err != nil {
		return nil, err
	}
	recipeDir := filepath.Join(dataDir, "minecraft", "recipe")
	entries, err := os.ReadDir(recipeDir)
	if err != nil {
		return nil, fmt.Errorf("read recipe directory %s: %w", recipeDir, err)
	}

	tagCache := map[string][]string{}
	recipes := make(map[string]craftingRecipe)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(recipeDir, entry.Name()))
		if err != nil {
			continue // best-effort: skip unreadable files rather than failing the whole load
		}
		var rj rawRecipeJSON
		if err := json.Unmarshal(raw, &rj); err != nil {
			continue
		}

		grid, ok := recipeGrid(dataDir, rj, tagCache)
		if !ok {
			continue
		}

		resultItem := normalizeItemName(rj.Result.ID)
		if resultItem == "" || resultItem == "minecraft:" {
			continue
		}
		if _, exists := recipes[resultItem]; exists {
			continue
		}
		recipes[resultItem] = craftingRecipe{grid: grid, fitsInventory: fitsInventoryGrid(grid)}
	}
	return recipes, nil
}

// recipeGrid resolves one parsed recipe into 3x3 (tableGridSize) grid-slot
// ingredient candidates, or ok=false if it isn't a
// crafting_shaped/crafting_shapeless recipe that fits in a 3x3 grid (or
// references an ingredient that can't be resolved at all - e.g. a tag file
// missing from the cache). See shapelessGridSlotOrder for how a shapeless
// recipe's position-independent ingredients are packed into the grid.
func recipeGrid(dataDir string, rj rawRecipeJSON, tagCache map[string][]string) (grid [tableGridSize * tableGridSize][]string, ok bool) {
	switch rj.Type {
	case craftingShapedType:
		if len(rj.Pattern) == 0 || len(rj.Pattern) > tableGridSize {
			return grid, false
		}
		for _, row := range rj.Pattern {
			if len(row) > tableGridSize {
				return grid, false
			}
		}
		for r, row := range rj.Pattern {
			for c, symbol := range row {
				if symbol == ' ' {
					continue
				}
				descriptor, found := rj.Key[string(symbol)]
				if !found {
					return grid, false
				}
				candidates, err := resolveIngredient(dataDir, string(descriptor), tagCache)
				if err != nil || len(candidates) == 0 {
					return grid, false
				}
				grid[r*tableGridSize+c] = candidates
			}
		}
		return grid, true

	case craftingShapelessType:
		if len(rj.Ingredients) == 0 || len(rj.Ingredients) > tableGridSize*tableGridSize {
			return grid, false
		}
		for i, descriptor := range rj.Ingredients {
			candidates, err := resolveIngredient(dataDir, string(descriptor), tagCache)
			if err != nil || len(candidates) == 0 {
				return grid, false
			}
			grid[shapelessGridSlotOrder[i]] = candidates
		}
		return grid, true

	default:
		return grid, false
	}
}

// resolveIngredient turns one recipe ingredient descriptor - a concrete
// item id ("minecraft:iron_ingot"), a tag reference ("#minecraft:planks"),
// or an inline list of item alternatives (see ingredientListPrefix) - into
// the list of concrete item names that would satisfy it.
func resolveIngredient(dataDir, descriptor string, tagCache map[string][]string) ([]string, error) {
	if strings.HasPrefix(descriptor, ingredientListPrefix) {
		items := strings.Split(strings.TrimPrefix(descriptor, ingredientListPrefix), ingredientListSeparator)
		var resolved []string
		for _, item := range items {
			if n := normalizeItemName(item); n != "" {
				resolved = append(resolved, n)
			}
		}
		if len(resolved) == 0 {
			return nil, fmt.Errorf("empty ingredient list")
		}
		return resolved, nil
	}
	if !strings.HasPrefix(descriptor, "#") {
		normalized := normalizeItemName(descriptor)
		if normalized == "" {
			return nil, fmt.Errorf("empty ingredient descriptor")
		}
		return []string{normalized}, nil
	}
	return resolveTag(dataDir, descriptor, tagCache, 0)
}

// resolveTag reads a datapack item-tag file (data/<namespace>/tags/item/<name>.json,
// the same cached data_generator tree recipes come from) and returns the
// concrete item names it contains. Tag members that are themselves tag
// references are resolved recursively, bounded by depth - every tag file
// actually observed in this codebase's cache is a flat item list, but
// deeper nesting is possible in the datapack format in general.
func resolveTag(dataDir, tagRef string, cache map[string][]string, depth int) ([]string, error) {
	if cached, ok := cache[tagRef]; ok {
		return cached, nil
	}
	if depth > 2 {
		return nil, fmt.Errorf("tag reference nested too deep: %s", tagRef)
	}
	ref := strings.TrimPrefix(tagRef, "#")
	namespace, name, found := strings.Cut(ref, ":")
	if !found {
		return nil, fmt.Errorf("malformed tag reference %q", tagRef)
	}
	tagPath := filepath.Join(dataDir, namespace, "tags", "item", name+".json")
	raw, err := os.ReadFile(tagPath)
	if err != nil {
		return nil, fmt.Errorf("read tag %s: %w", tagRef, err)
	}
	var tj rawTagJSON
	if err := json.Unmarshal(raw, &tj); err != nil {
		return nil, fmt.Errorf("parse tag %s: %w", tagRef, err)
	}
	var resolved []string
	for _, v := range tj.Values {
		if strings.HasPrefix(v, "#") {
			nested, err := resolveTag(dataDir, v, cache, depth+1)
			if err != nil {
				continue // best-effort: skip an unresolvable nested tag member
			}
			resolved = append(resolved, nested...)
			continue
		}
		if n := normalizeItemName(v); n != "" {
			resolved = append(resolved, n)
		}
	}
	cache[tagRef] = resolved
	return resolved, nil
}

// craftWindowLayout describes one crafting-capable window's slot numbering,
// so the placement/collection logic in executeCraft can be shared between
// the player's own 2x2 grid (always window 0) and an opened crafting
// table's 3x3 grid (a dynamically-assigned window). windowID is which
// window craftWindowSlots reads from - see its doc comment for why this
// matters beyond just which window MoveSingle's clicks target.
type craftWindowLayout struct {
	windowID       byte
	outputSlot     int16
	gridSlotStart  int16
	gridWidth      int
	gridHeight     int
	inventoryStart int
}

// craftWindowSlots returns the raw slot contents for layout's window.
// a.GetInventory() (agent/subsystems.go) always returns the player's own
// window-0 inventory regardless of what's actually open - correct for
// inventoryGridLayout, but wrong for an opened crafting table's window, a
// completely separate tracked object with its own slot numbering.
//
// Found live: CraftItem's table path was silently reading window 0's own
// tracked slots for ingredient search *and* output-slot polling (both
// previously called a.GetInventory() unconditionally) while sending its
// actual placement clicks to the table's real window. Ingredient search
// still "worked" (window 0 happens to carry the same 36 physical
// main+hotbar slots, just starting at index 9 instead of the table
// window's 10, so a scan starting from either offset still finds
// something), so placeCraftIngredient never errored - but every slot index
// it handed to MoveSingle was one off from where that item actually lives
// in the table's real window, so ingredients landed in the wrong grid
// cells: no recipe matched, and waitForCraftOutput (also reading window 0)
// could never have seen a real result even if one had appeared. Symptom:
// "grid did not produce a result" despite every ingredient being found.
//
// Uses GenericContainer.GetSlots(), not its Slots field directly: the
// field has the same no-defensive-copy exposure the player-inventory type
// had before mc-bot-go v0.2.1 (GenericContainer wasn't part of that fix) -
// caught live via `go test -race` the first time this function actually
// ran against a real server (WARNING: DATA RACE between this read and
// GenericContainer.OnSetSlot), fixed the same way as a mc-bot-go follow-up.
func (a *agent) craftWindowSlots(layout craftWindowLayout) ([]mcscreen.Slot, error) {
	if layout.windowID == 0 {
		inv := a.GetInventory()
		if inv == nil {
			return nil, fmt.Errorf("inventory not available")
		}
		return inv.GetSlots(), nil
	}
	scr := a.GetScreen(int(layout.windowID))
	if scr == nil {
		return nil, fmt.Errorf("window %d not open", layout.windowID)
	}
	container, ok := scr.(*mcscreen.GenericContainer)
	if !ok {
		return nil, fmt.Errorf("window %d is not a crafting-table-shaped container (got %T)", layout.windowID, scr)
	}
	return container.GetSlots(), nil
}

// inventoryGridLayout is window 0's always-present 2x2 crafting grid -
// today's CraftItem behavior, unchanged.
var inventoryGridLayout = craftWindowLayout{
	windowID:       0,
	outputSlot:     0,
	gridSlotStart:  1,
	gridWidth:      inventoryGridSize,
	gridHeight:     inventoryGridSize,
	inventoryStart: craftIngredientSlotStart,
}

// craftTableContainerSlots is a crafting table window's own slot count (1
// output + 9 grid slots) before the player's 36-slot inventory section
// begins - confirmed against mc-bot-go's window-type registry
// (bot/screen/generic_container.go, type 12: "crafting", 10
// container-specific slots) and asserted live in
// testing/container_suite_crafting_test.go.
const craftTableContainerSlots = 10

// craftingTableLayout describes an opened crafting table's 3x3 grid at
// windowID (the window ID the server assigned this particular table) -
// slot numbering itself is fixed, only windowID varies per call.
func craftingTableLayout(windowID byte) craftWindowLayout {
	return craftWindowLayout{
		windowID:       windowID,
		outputSlot:     0,
		gridSlotStart:  1,
		gridWidth:      tableGridSize,
		gridHeight:     tableGridSize,
		inventoryStart: craftTableContainerSlots,
	}
}

// craftTableSearchRadius bounds how far CraftItem looks for a nearby
// crafting table when a recipe doesn't fit the 2x2 inventory grid - mirrors
// "mine <blockName>"'s mineSearchRadius (actions/commands.go).
const craftTableSearchRadius = 32

// craftTableOpenTimeout bounds how long opening the crafting table window
// may take - mirrors the 5s timeout convention used by other
// OpenContainer/OpenContainerAt call sites (see
// testing/container_suite_test.go's openContainer helper).
const craftTableOpenTimeout = 5 * time.Second

// openCraftingTable finds the nearest visible crafting table, walks to it
// if needed, opens it, and returns the craftWindowLayout for its 3x3 grid.
// Callers are responsible for CloseContainer once done (success or
// failure) - that already resets the window to 0 (see
// agent.CloseContainer's doc comment).
//
// No automatic crafting-table placement: if none is found, this errors
// rather than placing one from inventory, even if the agent is carrying one
// (see docs/plans/CRAFTING_TABLE_3X3_PLAN.md's cross-cutting notes).
func (a *agent) openCraftingTable(ctx context.Context) (craftWindowLayout, error) {
	x, y, z, found, err := a.findCraftingTable(ctx, craftTableSearchRadius)
	if err != nil {
		return craftWindowLayout{}, fmt.Errorf("find crafting table: %w", err)
	}
	if !found {
		return craftWindowLayout{}, fmt.Errorf("no crafting table found within %d blocks", craftTableSearchRadius)
	}

	// Mirrors pickUpNearbyItem's find-then-walk two-step (and
	// agent/plan/steps.go's FindChest/FindBlock with MoveToTarget=true):
	// FindVisibleBlock's search radius is much larger than interaction
	// range, and OpenContainer itself has no distance-closing logic of its
	// own.
	//
	// Unlike a dropped item (an entity, not a block), the crafting table
	// itself is solid - MoveTo can never get within its ~0.5-block goal
	// radius of the table's own coordinates, since that would mean standing
	// inside it. Walking straight to (x, y, z) here made A* search
	// exhaustively outward (never converging - see the "distToGoal keeps
	// growing" progress-log evidence in docs/bugs/hpa-star-slowness) until
	// it exhausted its step budget, every single time, regardless of how
	// close the table actually was. FindInteractPosition finds a walkable,
	// line-of-sight-verified position near the table instead.
	target := models.V3{X: x, Y: y, Z: z}
	// Close enough is good enough, and a wedged approach must not block the
	// fallback to other spots - see models.ApproachBlock.
	if err := models.ApproachBlock(ctx, a, target, models.ApproachOptions{Announce: true, RequireSight: true}); err != nil {
		return craftWindowLayout{}, fmt.Errorf("move to crafting table: %w", err)
	}

	return a.openCraftingTableAt(ctx, x, y, z)
}

// findCraftingTable finds a crafting table within radius blocks: one in
// sight first, else the nearest one world memory remembers, if the loaded
// world still shows a crafting table there. Sight alone missed tables the
// bot had just used (found live 2026-12-26: a bot 7 blocks down its own
// dig shaft, 14 blocks from the table it crafted at a minute earlier, got
// "no crafting table found" on 30 craft attempts in 2 seconds). The caller
// walks to the table with ApproachBlock either way.
func (a *agent) findCraftingTable(ctx context.Context, radius int) (x, y, z float64, found bool, err error) {
	x, y, z, found, err = a.FindVisibleBlock(ctx, craftingTableBlockName, radius)
	if err != nil || found {
		return x, y, z, found, err
	}
	pos, ok, _ := a.NearestRememberedBlock(craftingTableBlockName)
	if !ok {
		return 0, 0, 0, false, nil
	}
	me, ok := a.GetPositionSimple()
	if !ok || me.DistanceTo(models.V3{X: pos.X + 0.5, Y: pos.Y + 0.5, Z: pos.Z + 0.5}) > float64(radius) {
		return 0, 0, 0, false, nil
	}
	if a.BlockNameAt(int(pos.X), int(pos.Y), int(pos.Z)) != craftingTableBlockName {
		return 0, 0, 0, false, nil
	}
	return pos.X, pos.Y, pos.Z, true, nil
}

// CraftingTableInRange reports whether findCraftingTable finds a table
// within radius - rlenv's craftReady observation bit, so it agrees with
// what the craft action can actually reach.
func (a *agent) CraftingTableInRange(ctx context.Context, radius int) bool {
	_, _, _, found, err := a.findCraftingTable(ctx, radius)
	return err == nil && found
}

const craftingTableBlockName = "minecraft:crafting_table"

// openCraftingTableAt opens the table at (x, y, z) and returns its layout.
func (a *agent) openCraftingTableAt(ctx context.Context, x, y, z float64) (craftWindowLayout, error) {
	windowID, err := a.OpenContainerAt(ctx, x, y, z, models.FaceUp, craftTableOpenTimeout)
	if err != nil {
		return craftWindowLayout{}, fmt.Errorf("open crafting table: %w", err)
	}
	a.SetWindow(windowID)
	return craftingTableLayout(windowID), nil
}

// CraftItem crafts itemName using whichever crafting surface its recipe
// needs: the player's own 2x2 inventory grid (window 0, slots 1-4, no
// crafting table needed) when the recipe fits it, or a nearby crafting
// table's 3x3 grid otherwise (see openCraftingTable). Looks up a matching
// recipe (see loadCraftingRecipes), moves one of each required ingredient
// from the main inventory into the grid, waits for the server to populate
// the result slot, then shift-clicks it to collect the crafted item.
//
// A recipe that fits the 2x2 grid always prefers it, even if a table
// happens to be open/available: opening a container involves several
// real-time waits (see agent.OpenContainer's doc comment), so the
// zero-container-open path is the sensible default (see
// docs/plans/CRAFTING_TABLE_3X3_PLAN.md's Phase 3 design note).
//
// On a missing-ingredient failure partway through, whatever was already
// placed into the grid is left there rather than moved back - matches what
// a player fumbling a recipe by hand would see, and keeps this from needing
// rollback machinery.
func (a *agent) CraftItem(ctx context.Context, itemName string) error {
	normalized := normalizeItemName(itemName)

	recipes, err := a.loadCraftingRecipes()
	if err != nil {
		return fmt.Errorf("load recipes: %w", err)
	}
	recipe, ok := recipes[normalized]
	if !ok {
		return fmt.Errorf("no known crafting recipe for %s", itemName)
	}

	// Check the whole recipe's counts before touching a grid. Placing cell
	// by cell can't be trusted to notice running out: the clicks go out
	// faster than the server's replies, so the inventory view is partly
	// predicted (found live 2026-12-26: bots holding 3 planks "placed" all 8
	// of a chest's, the 3 that really landed made a slab recipe, and the
	// bot collected oak_slab x6 and then timed out waiting for a chest).
	if short := missingIngredients(recipe.grid[:], a.InventoryCount); len(short) > 0 {
		return fmt.Errorf("craft %s: missing ingredient (need %d more of: %s)", itemName, short[0].Missing, strings.Join(short[0].Candidates, ", "))
	}

	beforeCount := a.InventoryCount(itemName)

	if recipe.fitsInventoryGrid() {
		if err := a.executeCraft(ctx, itemName, recipe, inventoryGridLayout); err != nil {
			// A part-done craft leaves its ingredients in the 2x2 grid, out of
			// InventoryCount and blocking every later grid recipe (found live:
			// a table craft that produced nothing consumed the planks, then
			// every craft after it failed). Ask the server to give them back.
			if r, ok := a.containerHelper.(interface{ ReleaseInventoryGrid() error }); ok {
				if relErr := r.ReleaseInventoryGrid(); relErr != nil {
					a.logf("[Agent %s] releasing the crafting grid after a failed craft: %v", a.cfg.Name, relErr)
				}
			}
			return err
		}
	} else {
		layout, err := a.openCraftingTable(ctx)
		if err != nil {
			return fmt.Errorf("craft %s: %w", itemName, err)
		}
		err = a.executeCraft(ctx, itemName, recipe, layout)
		if err == nil {
			// Confirm before closing the table, not after. While the table
			// is open, mc-bot-go mirrors its player rows into window 0, so
			// InventoryCount sees the result as soon as the server's reply
			// to the shift-click lands. Closing first loses that reply when
			// it arrives after the close: mc-bot-go drops content for a
			// closed window, and the server never resends window 0 on close
			// (vanilla shares one Inventory across menus). The crafted item
			// then stayed invisible until some later full resync - every
			// table craft (wooden_pickaxe, bowl, chest) reported "inventory
			// increase never confirmed" although the server had made it.
			err = a.awaitInventoryIncrease(ctx, itemName, beforeCount)
		}
		a.CloseContainer()
		return err
	}

	return a.awaitInventoryIncrease(ctx, itemName, beforeCount)
}

// craftConfirmTimeout/craftConfirmPollInterval bound how long
// awaitInventoryIncrease waits, after executeCraft's final ShiftClickSlot has
// been sent, for this bot's own client-tracked inventory (InventoryCount) to
// actually reflect the crafted item landing there — the same client-sync
// race SeedNearbyBlock's doc comment describes (agent/rl_seed.go) and
// MineBlockAt's awaitBlockChanged now guards against (agent/actions.go),
// here for the resulting ContainerSetSlot/SetContainerContent packet instead
// of a BlockChange one. Without this, CraftItem returned "success" the
// instant it sent the shift-click, before the server's confirmation had
// round-tripped back to this bot's own inventory state — found live via
// testing/rl_train_test.go's TestRLTrainingLoop_CraftTaskSeedingEarnsRewardAndEndsEpisode,
// which needed exactly one retry to register `craftedThisStep`, 5/5 runs
// (100%), before this fix (docs/plans/RL_TRAINING_LOOP_PLAN.md's Status
// section flagged this as the next place to check once the mine-task
// equivalent was found and fixed).
//
// 2026-10-02: raised 2s -> 10s. Under live shared-server load, the "never
// confirmed" error was firing often enough (and failure counts stayed near
// zero) that most of these were false negatives, not genuine stuck crafts —
// 2s was also the shortest deadline of any client-sync wait in this codebase
// for the same class of race (SeedNearbyBlock's equivalent wait gets 10s;
// TeleportTo's chunk-sync wait gets 5s). Matching SeedNearbyBlock's 10s here.
const (
	craftConfirmTimeout      = 10 * time.Second
	craftConfirmPollInterval = 50 * time.Millisecond
)

// awaitInventoryIncrease waits (bounded by craftConfirmTimeout) for
// a.InventoryCount(itemName) to read higher than beforeCount, mirroring
// MineBlockAt's awaitBlockChanged and SeedNearbyBlock's own confirmation
// wait. Returns an error if the increase never registers within the
// timeout, rather than silently returning success on the shift-click alone
// and leaving the caller to discover the gap itself.
func (a *agent) awaitInventoryIncrease(ctx context.Context, itemName string, beforeCount int) error {
	deadline := time.Now().Add(craftConfirmTimeout)
	for {
		if a.InventoryCount(itemName) > beforeCount {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("craft %s: inventory increase never confirmed within %s", itemName, craftConfirmTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(craftConfirmPollInterval):
		}
	}
}

// executeCraft runs recipe's placement/collection sequence against layout -
// shared between the player's 2x2 inventory grid and an opened crafting
// table's 3x3 grid, so both run the exact same code with different slot
// numbers rather than two parallel copies.
func (a *agent) executeCraft(ctx context.Context, itemName string, recipe craftingRecipe, layout craftWindowLayout) error {
	for i, candidates := range recipe.grid {
		if len(candidates) == 0 {
			continue
		}
		row, col := i/tableGridSize, i%tableGridSize
		if row >= layout.gridHeight || col >= layout.gridWidth {
			// CraftItem only ever selects a layout the recipe's
			// fitsInventoryGrid() result already confirmed fits - a
			// populated cell outside layout's bounds would mean that
			// invariant broke.
			return fmt.Errorf("craft %s: recipe cell (%d,%d) does not fit a %dx%d grid", itemName, row, col, layout.gridWidth, layout.gridHeight)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		gridSlot := layout.gridSlotStart + int16(row*layout.gridWidth+col)
		if err := a.placeCraftIngredient(ctx, gridSlot, layout, candidates); err != nil {
			return fmt.Errorf("craft %s: %w", itemName, err)
		}
	}

	result, ok := a.waitForCraftOutput(ctx, layout, itemName, craftOutputTimeout)
	if !ok {
		a.logCraftGrid(itemName, layout)
		// The grid can match a different recipe than the one asked for if a
		// placement went astray (2 planks of a chest make a pressure plate).
		// Collecting that would waste the ingredients and never confirm.
		if !result.IsEmpty() {
			got := a.itemNameByID(int32(result.ItemID))
			if got == "" {
				got = fmt.Sprintf("item id %d", result.ItemID)
			}
			return fmt.Errorf("craft %s: grid produced %s instead", itemName, got)
		}
		return fmt.Errorf("craft %s: grid did not produce a result (ingredients may not actually match the recipe)", itemName)
	}
	if err := a.ShiftClickSlot(layout.outputSlot, result); err != nil {
		return fmt.Errorf("collect crafted %s: %w", itemName, err)
	}
	return nil
}

// ingredientSearchTimeout/ingredientSearchPollInterval bound how long
// placeCraftIngredient retries its inventory scan before giving up -
// mirrors awaitInventoryIncrease/SeedNearbyBlock's own poll-until-synced
// idiom. Needed because opening a crafting table's window
// (agent.OpenContainer) only waits a blind, fixed 2s for the server's
// resulting slot data to arrive before returning - not an event-driven
// wait keyed on that data actually landing - so a single, immediate scan
// can lose the race against the container's ClientboundContainerSetContent
// under load (multiple concurrent bots sharing one server) and see an
// empty/stale container (or, per findIngredientSlot -> craftWindowSlots,
// a window not yet registered as open) even though the ingredient really
// is there. Found live: hundreds of "missing ingredient"/"window N not
// open" failures against real-crafting-table recipes (chest/bowl) that
// never happened against the 2x2 inventory-only path (window 0, no
// container-open race to lose).
const (
	ingredientSearchTimeout      = 2 * time.Second
	ingredientSearchPollInterval = 100 * time.Millisecond
)

// placeCraftIngredient finds the first inventory item matching one of
// candidates (searching layout's window from layout.inventoryStart onward -
// see findIngredientSlot) and moves a single unit of it into gridSlot
// (also in layout's window - see craftWindowSlots). Retries the whole scan
// (bounded by ingredientSearchTimeout) rather than searching once - see
// that constant's own doc comment for why a single immediate scan isn't
// reliable here, unlike a plain 2x2-grid craft against window 0.
func (a *agent) placeCraftIngredient(ctx context.Context, gridSlot int16, layout craftWindowLayout, candidates []string) error {
	deadline := time.Now().Add(ingredientSearchTimeout)
	var lastErr error
	for {
		for _, candidate := range candidates {
			if err := ctx.Err(); err != nil {
				return err
			}
			srcSlot, found, err := a.findIngredientSlot(candidate, layout)
			if err != nil {
				lastErr = fmt.Errorf("search inventory for %s: %w", candidate, err)
				continue
			}
			if !found {
				continue
			}

			slots, err := a.craftWindowSlots(layout)
			if err != nil {
				lastErr = err
				continue
			}
			if srcSlot < 0 || srcSlot >= len(slots) || int(gridSlot) >= len(slots) {
				return fmt.Errorf("invalid slot index")
			}
			srcItem := itemStackFromScreenSlot(slots[srcSlot])
			destItem := itemStackFromScreenSlot(slots[gridSlot])
			if err := a.placeOneAcknowledged(ctx, int16(srcSlot), gridSlot, srcItem, destItem); err != nil {
				return fmt.Errorf("place %s: %w", candidate, err)
			}
			return nil
		}
		if !time.Now().Before(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("missing ingredient (need one of: %s)", strings.Join(candidates, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(ingredientSearchPollInterval):
		}
	}
}

// waitForCraftOutput polls layout's output slot (in layout's window - see
// craftWindowSlots) until it holds itemName or timeout elapses. ok is false
// on timeout; result is then whatever the slot last held (empty if
// nothing), so the caller can tell "wrong recipe" from "no recipe".
//
// It must wait for the expected item, not just any item: only the server
// fills the result slot, once per grid change, so mid-craft it can still
// show the result of a partly filled grid. Found live 2026-12-27: four
// planks for a crafting table were placed, but the slot still held the
// oak_button the server sent for the first plank, and the craft was
// abandoned 3 ms before the rest of the server's replies arrived.
func (a *agent) waitForCraftOutput(ctx context.Context, layout craftWindowLayout, itemName string, timeout time.Duration) (models.ItemStack, bool) {
	want := normalizeItemName(itemName)
	deadline := time.Now().Add(timeout)
	var last models.ItemStack
	for {
		if slots, err := a.craftWindowSlots(layout); err == nil {
			outputSlot := layout.outputSlot
			if int(outputSlot) < len(slots) {
				last = models.ItemStack{}
				if slots[outputSlot].Count > 0 {
					last = itemStackFromScreenSlot(slots[outputSlot])
					// An item manager that can't name the id can't
					// tell right from wrong either; take what's there.
					if got := a.itemNameByID(last.ItemID); got == "" || got == want {
						return last, true
					}
				}
			}
		}
		if !time.Now().Before(deadline) {
			return last, false
		}
		select {
		case <-ctx.Done():
			return last, false
		case <-time.After(craftOutputPollInterval):
		}
	}
}

// craftOutputPollInterval is how often waitForCraftOutput re-reads the
// result slot.
const craftOutputPollInterval = 20 * time.Millisecond

// craftPlacementAckTimeout bounds placeOneAcknowledged's wait for the
// server's reply to a grid placement. Generous because the server has
// fallen several seconds behind under load (7.3 s on 2026-12-27).
const craftPlacementAckTimeout = 10 * time.Second

// placeOneAcknowledged moves one unit from srcSlot into gridSlot of the
// open crafting window, waiting for the server to answer the placement
// before returning anything left on the cursor to srcSlot.
//
// The click that changes the grid is the only one in the sequence with a
// guaranteed reply: vanilla re-sends the result slot, with a new stateId,
// on every grid change (CraftingMenu.slotChangedCraftingGrid), while a
// click the client predicted correctly gets no reply at all. Sending the
// next click before that reply lands declares a stale stateId, so the
// server answers it with a full resync that overwrites the bot's
// predictions mid-craft (MoveSingle's pickup/place/return burst did this
// on every placement). Waiting also means the result slot is current by
// the time the last placement returns.
//
// Any server inventory update counts as the reply, so an unrelated one
// (an item picked up off the ground) can end the wait early; the result
// check in executeCraft still guards the outcome.
func (a *agent) placeOneAcknowledged(ctx context.Context, srcSlot, gridSlot int16, srcItem, destItem models.ItemStack) error {
	if a.invMgr == nil {
		return fmt.Errorf("inventory manager not initialized")
	}
	if srcItem.IsEmpty() {
		return fmt.Errorf("source slot %d is empty", srcSlot)
	}
	if err := a.LeftClickSlot(srcSlot, srcItem); err != nil {
		return fmt.Errorf("pick up slot %d: %w", srcSlot, err)
	}
	before, versioned := a.serverUpdateVersion()
	if err := a.RightClickSlot(gridSlot, destItem); err != nil {
		return fmt.Errorf("place into slot %d: %w", gridSlot, err)
	}
	if versioned {
		if err := a.awaitServerUpdateAfter(ctx, before, craftPlacementAckTimeout); err != nil {
			return fmt.Errorf("placement into slot %d: %w", gridSlot, err)
		}
	}
	if !a.invMgr.GetCursorItem().IsEmpty() {
		if err := a.LeftClickSlot(srcSlot, models.ItemStack{}); err != nil {
			return fmt.Errorf("return remainder to slot %d: %w", srcSlot, err)
		}
	}
	return nil
}

// serverUpdateVersion reads mc-bot-go's count of inventory/window updates
// received from the server. ok is false for a screen manager that doesn't
// count them.
func (a *agent) serverUpdateVersion() (int64, bool) {
	a.containerSubsystemMu.RLock()
	sm := a.screenMgr
	a.containerSubsystemMu.RUnlock()
	v, ok := sm.(interface{ ServerUpdateVersion() int64 })
	if !ok {
		return 0, false
	}
	return v.ServerUpdateVersion(), true
}

// awaitServerUpdateAfter waits until the server has sent an inventory or
// window update since serverUpdateVersion returned before.
func (a *agent) awaitServerUpdateAfter(ctx context.Context, before int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if v, _ := a.serverUpdateVersion(); v > before {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("server did not answer within %s", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(craftPlacementAckPollInterval):
		}
	}
}

// craftPlacementAckPollInterval is how often awaitServerUpdateAfter checks
// for the server's reply.
const craftPlacementAckPollInterval = 5 * time.Millisecond

// InventoryCount returns how many units of itemName the player currently
// holds in the main inventory + hotbar (window 0, slots
// craftIngredientSlotStart and up) — never the 2x2 crafting grid, output, or
// armor slots (0-8), since an item sitting in the output slot or a partially
// placed ingredient isn't "held" any more than one still in a chest would
// be. 0 if the inventory or item manager isn't available, or nothing
// matches — mirrors BlockNameAt's "never errors, just reports the empty
// case" contract (models.WorldOperations, agent/actions.go), since rlenv
// only needs an approximate signal here (see Craftable), not fine-grained
// failure diagnosis.
//
// Used by rlenv's craft reward to judge "did crafting actually produce more
// of the target item" from an inventory-count delta — the craft analogue of
// how BlockNameAt's before/after diff judges mine (see
// docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 1d).
func (a *agent) InventoryCount(itemName string) int {
	inv := a.GetInventory()
	if inv == nil {
		return 0
	}
	a.itemMgrMu.RLock()
	itemMgr := a.itemMgr
	a.itemMgrMu.RUnlock()
	if itemMgr == nil {
		return 0
	}

	normalized := normalizeItemName(itemName)
	slots := inv.GetSlots()
	count := 0
	for idx := craftIngredientSlotStart; idx < len(slots); idx++ {
		if slots[idx].Count <= 0 {
			continue
		}
		if normalizeItemName(itemMgr.GetItemNameByID(int32(slots[idx].ID))) == normalized {
			count += int(slots[idx].Count)
		}
	}
	return count
}

// Craftable reports whether the player holds enough of every ingredient
// for itemName's recipe, counted across the whole grid (a chest needs 8
// planks, not 1) - used as rlenv's craftReady observation bit
// (docs/plans/RL_TRAINING_LOOP_PLAN.md Phase 1c) so a policy can learn when
// attempting the craft action is worth trying, the same role
// FindVisibleBlock's result plays for mine's mineVisible bit. It used to
// check each cell independently, which reported a chest craftable with 1
// plank. false if itemName has no known recipe or the recipe cache can't be
// read - mirrors InventoryCount's no-error contract.
func (a *agent) Craftable(itemName string) bool {
	recipes, err := a.loadCraftingRecipes()
	if err != nil {
		return false
	}
	recipe, ok := recipes[normalizeItemName(itemName)]
	if !ok {
		return false
	}
	return len(missingIngredients(recipe.grid[:], a.InventoryCount)) == 0
}

// itemNameByID is the normalized item name for id, or "" without an item
// manager.
func (a *agent) itemNameByID(id int32) string {
	a.itemMgrMu.RLock()
	itemMgr := a.itemMgr
	a.itemMgrMu.RUnlock()
	if itemMgr == nil {
		return ""
	}
	return normalizeItemName(itemMgr.GetItemNameByID(id))
}

// logCraftGrid logs the window's grid and output slots as this bot sees
// them, for diagnosing "grid did not produce a result" (2026-12-25: bowl
// crafts in a freshly placed table failed this way repeatedly).
func (a *agent) logCraftGrid(itemName string, layout craftWindowLayout) {
	slots, err := a.craftWindowSlots(layout)
	if err != nil {
		a.logf("[Agent %s] craft %s: no result; grid unreadable: %v", a.cfg.Name, itemName, err)
		return
	}
	var b strings.Builder
	n := layout.gridWidth * layout.gridHeight
	for i := 0; i < n; i++ {
		idx := int(layout.gridSlotStart) + i
		if idx >= len(slots) {
			break
		}
		st := itemStackFromScreenSlot(slots[idx])
		fmt.Fprintf(&b, " %d:%d", st.ItemID, st.Count)
	}
	out := models.ItemStack{}
	if int(layout.outputSlot) < len(slots) {
		out = itemStackFromScreenSlot(slots[layout.outputSlot])
	}
	a.logf("[Agent %s] craft %s: no result; window %d grid (id:count)%s output %d:%d", a.cfg.Name, itemName, layout.windowID, b.String(), out.ItemID, out.Count)
}
