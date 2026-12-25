package inventoryobs

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/reallyoldfogie/mc-data-gen/loader"
)

func comps(t *testing.T, js string) loader.Components {
	t.Helper()
	var c loader.Components
	if err := json.Unmarshal([]byte(js), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// testTable has hand-written 1.21.5-shaped data for a few items.
func testTable(t *testing.T) *Table {
	t.Helper()
	items := map[string]loader.ItemInfo{
		"minecraft:iron_pickaxe": {
			ID: "minecraft:iron_pickaxe", MaxStackSize: 1, TranslationKey: "item.minecraft.iron_pickaxe",
			Tags: []string{"minecraft:pickaxes", "c:tools", "minecraft:enchantable/mining"},
			DefaultComponents: comps(t, `{
			  "minecraft:attribute_modifiers": [
			    {"type": "minecraft:attack_damage", "id": "minecraft:base_attack_damage", "amount": 3.0, "operation": "add_value", "slot": "mainhand"},
			    {"type": "minecraft:attack_speed", "id": "minecraft:base_attack_speed", "amount": -2.8, "operation": "add_value", "slot": "mainhand"}],
			  "minecraft:max_damage": 250, "minecraft:max_stack_size": 1,
			  "minecraft:tool": {"rules": [
			    {"blocks": "#minecraft:incorrect_for_iron_tool", "correct_for_drops": false},
			    {"blocks": "#minecraft:mineable/pickaxe", "speed": 6.0, "correct_for_drops": true}]}}`),
		},
		"minecraft:netherite_helmet": {
			ID: "minecraft:netherite_helmet", MaxStackSize: 1, TranslationKey: "item.minecraft.netherite_helmet",
			Tags: []string{"minecraft:head_armor", "c:armors"},
			DefaultComponents: comps(t, `{
			  "minecraft:attribute_modifiers": [{"type": "minecraft:armor", "id": "minecraft:armor.helmet", "amount": 3.0, "operation": "add_value", "slot": "head"}],
			  "minecraft:damage_resistant": {"types": "#minecraft:is_fire"},
			  "minecraft:equippable": {"slot": "head"}, "minecraft:max_damage": 407}`),
		},
		"minecraft:cobblestone": {
			ID: "minecraft:cobblestone", MaxStackSize: 64, TranslationKey: "block.minecraft.cobblestone",
			DefaultComponents: comps(t, `{"minecraft:max_stack_size": 64}`),
		},
		"minecraft:enchanted_book": {
			ID: "minecraft:enchanted_book", MaxStackSize: 1, TranslationKey: "item.minecraft.enchanted_book",
			DefaultComponents: comps(t, `{"minecraft:max_stack_size": 1}`),
		},
	}
	table := &Table{Version: "test", Items: map[string]Descriptor{}, Enchantments: map[string]EnchantmentInfo{}}
	for id, info := range items {
		table.Items[id] = DescribeItem(info)
	}
	return table
}

// TestIdentityCodeGolden pins the identity code. Changing the hashing
// silently invalidates every trained model's item knowledge, so it must
// never change (add a new code instead).
func TestIdentityCodeGolden(t *testing.T) {
	got := IdentityCode("minecraft:diamond_pickaxe")
	if IdentityCode("diamond_pickaxe") != got {
		t.Fatal("namespace not canonicalized")
	}
	if IdentityCode("minecraft:chain") != IdentityCode("minecraft:iron_chain") {
		t.Fatal("alias not applied")
	}
	if IdentityCode("minecraft:iron_pickaxe") == got {
		t.Fatal("different items share a code")
	}
	golden := [IdentityDims]float32{}
	if data, err := os.ReadFile(filepath.Join("testdata", "identity_golden.json")); err == nil {
		if err := json.Unmarshal(data, &golden); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Fatalf("missing golden file: %v", err)
	}
	if got != golden {
		t.Fatalf("IdentityCode(minecraft:diamond_pickaxe) changed:\n got %v\nwant %v", got, golden)
	}
	for _, v := range got {
		if v < -1 || v >= 1 {
			t.Fatalf("component %v outside [-1,1)", v)
		}
	}
}

func TestEncodeStackSemantics(t *testing.T) {
	table := testTable(t)
	rec := make([]float32, SlotWidth)

	EncodeStack(rec, Stack{ItemID: "minecraft:iron_pickaxe", Count: 1, Damage: 125,
		Enchantments: []Enchantment{{ID: "minecraft:efficiency", Level: 5}, {ID: "minecraft:looting", Level: 3}}}, true, table)
	check := func(name string, col int, want float32) {
		t.Helper()
		if math.Abs(float64(rec[col]-want)) > 1e-6 {
			t.Errorf("%s (col %d) = %v, want %v", name, col, rec[col], want)
		}
	}
	check("present", ColPresent, 1)
	check("selected", ColSelected, 1)
	check("count/stack", ColCountFracStack, 1)
	check("pickaxe", ColCategory+CategoryPickaxe, 1)
	check("block", ColCategory+CategoryBlock, 0)
	check("tier", ColScalar+ScalarToolTier, 3.0/5)
	check("speed", ColScalar+ScalarMiningSpeed, 6.0/16)
	check("attack", ColScalar+ScalarAttackDamage, 3.0/16)
	check("attack speed", ColScalar+ScalarAttackSpeed, 1.2/4)
	check("durability", ColDurabilityLeft, 0.5)
	check("enchanted", ColEnchanted, 1)
	check("efficiency", ColNamedEnchants+0, 1)
	check("looting", ColNamedEnchants+8, 1)
	check("cursed", ColCursed, 0)
	code := IdentityCode("minecraft:iron_pickaxe")
	for i, v := range code {
		check("identity", ColIdentity+i, v)
	}
	for _, c := range ReservedColumns() {
		check("reserved", c, 0)
	}

	EncodeStack(rec, Stack{ItemID: "minecraft:netherite_helmet", Count: 1}, false, table)
	check("armor cat", ColCategory+CategoryArmor, 1)
	check("armor", ColScalar+ScalarArmor, 0.3)
	check("fireproof", ColScalar+ScalarFireproof, 1)
	check("undamaged", ColDurabilityLeft, 1)

	EncodeStack(rec, Stack{ItemID: "minecraft:enchanted_book", Count: 1,
		StoredEnchantments: []Enchantment{{ID: "minecraft:binding_curse", Level: 1}}}, false, table)
	check("stored", ColStoredEnchants, 1)
	check("curse", ColCursed, 1)

	EncodeStack(rec, Stack{ItemID: "minecraft:cobblestone", Count: 32}, false, table)
	check("count/64", ColCountDiv64, 0.5)
	check("block cat", ColCategory+CategoryBlock, 1)
	check("no durability", ColHasDurability, 0)

	EncodeStack(rec, Stack{ItemID: "minecraft:brand_new_thing", Count: 1}, false, table)
	check("unknown", ColCategory+CategoryUnknownItem, 1)
	check("unknown present", ColPresent, 1)

	EncodeStack(rec, Stack{ItemID: "minecraft:iron_pickaxe", Count: 0}, false, table)
	for i, v := range rec {
		if v != 0 {
			t.Fatalf("empty slot has nonzero column %d", i)
		}
	}
}

func TestEncodeInventoryLayout(t *testing.T) {
	table := testTable(t)
	obs := make([]float32, ObservationSize)
	var inv Inventory
	inv.Hotbar[2] = Stack{ItemID: "minecraft:iron_pickaxe", Count: 1}
	inv.Main[0] = Stack{ItemID: "minecraft:cobblestone", Count: 10}
	inv.Armor[0] = Stack{ItemID: "minecraft:netherite_helmet", Count: 1}
	inv.Selected = 2

	Encode(obs, inv, false, table)
	for _, v := range obs {
		if v != 0 {
			t.Fatal("unknown inventory must encode as all zeros")
		}
	}
	Encode(obs, inv, true, table)
	if obs[0] != 1 {
		t.Fatal("inventoryKnown flag")
	}
	rec := func(i int) []float32 { return obs[1+i*SlotWidth : 1+(i+1)*SlotWidth] }
	if rec(2)[ColPresent] != 1 || rec(2)[ColSelected] != 1 {
		t.Fatal("hotbar 2")
	}
	if rec(9)[ColCategory+CategoryBlock] != 1 {
		t.Fatal("main slot 0 -> record 9")
	}
	for i := range SlotWidth {
		if rec(MainHandRecord)[i] != rec(2)[i] {
			t.Fatal("main hand record must copy the selected hotbar record")
		}
	}
	if rec(ArmorStart)[ColCategory+CategoryArmor] != 1 {
		t.Fatal("armor head record")
	}

	layout := Layout(135)
	if err := layout.Validate(135 + ObservationSize); err != nil {
		t.Fatalf("layout invalid for the cRL-go encoder: %v", err)
	}
}

// TestCrossVersionItemIDDiff lists item ids that appear or disappear
// between adjacent versions of the real mc-data-gen data, for review of
// renames (itemAliases). It only reports; skipped without the data.
func TestCrossVersionItemIDDiff(t *testing.T) {
	root := filepath.Join("..", "..", "mc-data-gen", "data")
	versions := []string{"1.21.1", "1.21.2", "1.21.3", "1.21.4", "1.21.5", "1.21.6", "1.21.7", "1.21.8", "1.21.9", "1.21.10", "1.21.11", "26.1"}
	var prev map[string]bool
	var prevVersion string
	for _, v := range versions {
		items, err := loader.LoadItemsDir(filepath.Join(root, v, "items"))
		if err != nil || len(items) == 0 {
			t.Skipf("no mc-data-gen data for %s at %s", v, root)
		}
		ids := map[string]bool{}
		for id := range items {
			ids[CanonicalItemID(id)] = true
		}
		if prev != nil {
			var added, removed []string
			for id := range ids {
				if !prev[id] {
					added = append(added, id)
				}
			}
			for id := range prev {
				if !ids[id] {
					removed = append(removed, id)
				}
			}
			sort.Strings(added)
			sort.Strings(removed)
			if len(removed) > 0 {
				t.Errorf("%s -> %s: ids disappeared (rename? add to itemAliases): %v", prevVersion, v, removed)
			}
			t.Logf("%s -> %s: %d added %v", prevVersion, v, len(added), added)
		}
		prev, prevVersion = ids, v
	}
}

func TestParseWireComponents(t *testing.T) {
	if v, err := ParseVarIntComponent([]byte{0xac, 0x02}); err != nil || v != 300 {
		t.Fatalf("varint = %v %v", v, err)
	}
	// 2 entries: (index 20, level 5), (index 300, level 3); then the
	// pre-1.21.5 show_in_tooltip byte, which must be ignored.
	got, err := ParseEnchantmentsComponent([]byte{0x02, 0x14, 0x05, 0xac, 0x02, 0x03, 0x01})
	if err != nil || len(got) != 2 || got[0] != (RawEnchantment{20, 5}) || got[1] != (RawEnchantment{300, 3}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := ParseEnchantmentsComponent([]byte{0x02, 0x14}); err == nil {
		t.Fatal("truncated list accepted")
	}
}

// TestRealDataDescriptorsAgreeAcrossVersions loads every supported
// version's regenerated mc-data-gen data and checks that key items get
// the same descriptor features in all of them - the property that lets a
// model trained on one version run on another. Skipped for data that
// predates default_components.
func TestRealDataDescriptorsAgreeAcrossVersions(t *testing.T) {
	root := filepath.Join("..", "..", "mc-data-gen", "data")
	versions := []string{"1.21.1", "1.21.2", "1.21.3", "1.21.4", "1.21.5", "1.21.6", "1.21.7", "1.21.8", "1.21.9", "1.21.10", "1.21.11", "26.1"}
	type expect struct {
		item     string
		category int
		scalar   int
		want     float32
	}
	checks := []expect{
		{"minecraft:iron_pickaxe", CategoryPickaxe, ScalarToolTier, 3.0 / 5},
		{"minecraft:iron_pickaxe", CategoryPickaxe, ScalarMiningSpeed, 6.0 / 16},
		{"minecraft:diamond_pickaxe", CategoryPickaxe, ScalarToolTier, 4.0 / 5},
		{"minecraft:wooden_pickaxe", CategoryPickaxe, ScalarToolTier, 1.0 / 5},
		{"minecraft:netherite_helmet", CategoryArmor, ScalarArmor, 0.3},
		{"minecraft:netherite_helmet", CategoryArmor, ScalarFireproof, 1},
		{"minecraft:netherite_helmet", CategoryArmor, ScalarKnockbackResistance, 0.1},
		{"minecraft:iron_chestplate", CategoryArmor, ScalarArmor, 0.6},
		{"minecraft:diamond_sword", CategorySword, ScalarAttackDamage, 6.0 / 16},
		{"minecraft:diamond_sword", CategorySword, ScalarAttackSpeed, 1.6 / 4},
		{"minecraft:cooked_beef", CategoryFood, ScalarNutrition, 8.0 / 20},
		{"minecraft:cobblestone", CategoryBlock, ScalarMaxStack, 1},
		{"minecraft:arrow", CategoryAmmo, ScalarMaxStack, 1},
		{"minecraft:bow", CategoryRanged, ScalarMaxStack, 1.0 / 64},
		{"minecraft:shield", CategoryShield, ScalarMaxStack, 1.0 / 64},
		{"minecraft:elytra", CategoryGlider, ScalarMaxStack, 1.0 / 64},
		{"minecraft:mace", CategoryOtherMelee, ScalarAttackDamage, 5.0 / 16},
		{"minecraft:iron_ingot", CategoryIngredient, ScalarMaxStack, 1},
	}
	for _, v := range versions {
		table, err := LoadTable(root, v)
		if err != nil {
			t.Skipf("%s: %v", v, err)
		}
		if d, ok := table.Describe("minecraft:iron_pickaxe"); !ok || d.Scalars[ScalarToolTier] == 0 {
			t.Skipf("%s: data predates default_components (regenerate mc-data-gen)", v)
		}
		for _, c := range checks {
			d, ok := table.Describe(c.item)
			if !ok {
				t.Errorf("%s: %s missing", v, c.item)
				continue
			}
			if !d.Categories[c.category] {
				t.Errorf("%s: %s lacks category %d", v, c.item, c.category)
			}
			if got := d.Scalars[c.scalar]; math.Abs(float64(got-c.want)) > 1e-4 {
				t.Errorf("%s: %s scalar %d = %v, want %v", v, c.item, c.scalar, got, c.want)
			}
		}
		if slot, ok := func() (string, bool) {
			items, _ := loader.LoadItemsDir(filepath.Join(root, v, "items"))
			return items["minecraft:iron_helmet"].DefaultComponents.EquipSlot()
		}(); !ok || slot != "head" {
			t.Errorf("%s: iron_helmet equip slot = %q %v", v, slot, ok)
		}
		if info, ok := table.Enchantment("minecraft:looting"); !ok || info.MaxLevel != 3 || len(table.Enchantments) < 40 {
			t.Errorf("%s: enchantments.json missing or wrong (%d entries, looting %+v)", v, len(table.Enchantments), info)
		}
	}
}
