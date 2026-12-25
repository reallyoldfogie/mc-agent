package inventoryobs

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/reallyoldfogie/mc-data-gen/loader"
)

// Descriptor is an item's static, version-specific facts (its default
// components and tags), already turned into record features.
type Descriptor struct {
	Categories   [numCategories]bool
	Scalars      [numScalars]float32
	MaxStackSize int
	// MaxDamage is the default durability (0 = not damageable); a stack
	// can override it with a max_damage patch.
	MaxDamage int
}

// toolTierLevels maps the <tier> of #minecraft:incorrect_for_<tier>_tool
// to a level, 0 meaning "not a tier-limited tool".
var toolTierLevels = map[string]float32{
	"wooden":    1,
	"gold":      1,
	"stone":     2,
	"copper":    2,
	"iron":      3,
	"diamond":   4,
	"netherite": 5,
}

// DescribeItem derives an item's Descriptor from mc-data-gen's data.
func DescribeItem(info loader.ItemInfo) Descriptor {
	var desc Descriptor
	tags := make(map[string]bool, len(info.Tags))
	for _, t := range info.Tags {
		tags[t] = true
	}
	comps := info.DefaultComponents
	cat := &desc.Categories

	cat[CategoryPickaxe] = tags["minecraft:pickaxes"]
	cat[CategoryAxe] = tags["minecraft:axes"]
	cat[CategoryShovel] = tags["minecraft:shovels"]
	cat[CategoryHoe] = tags["minecraft:hoes"]
	cat[CategorySword] = tags["minecraft:swords"]
	cat[CategoryOtherMelee] = !cat[CategorySword] && !cat[CategoryAxe] &&
		(tags["c:tools/melee_weapon"] || tags["c:tools/melee_weapons"] || tags["minecraft:spears"] || tags["c:tools/mace"])
	cat[CategoryRanged] = tags["c:tools/ranged_weapon"] || tags["c:tools/ranged_weapons"]
	cat[CategoryAmmo] = tags["minecraft:arrows"]
	cat[CategoryShield] = tags["c:tools/shield"] || tags["c:tools/shields"]
	slot, worn := comps.EquipSlot()
	cat[CategoryArmor] = tags["minecraft:head_armor"] || tags["minecraft:chest_armor"] ||
		tags["minecraft:leg_armor"] || tags["minecraft:foot_armor"] ||
		(worn && (slot == "head" || slot == "chest" || slot == "legs" || slot == "feet") && comps.AttributeTotal("minecraft:armor") > 0)
	cat[CategoryGlider] = comps.Has("minecraft:glider") || CanonicalItemID(info.ID) == "minecraft:elytra"
	cat[CategoryFood] = comps.Has("minecraft:food") || info.Components.Food != nil || info.IsFood
	cat[CategoryBlock] = strings.HasPrefix(info.TranslationKey, "block.")
	cat[CategoryIngredient] = tags["c:ingots"] || tags["c:gems"] || tags["c:raw_materials"] ||
		tags["c:nuggets"] || tags["c:dusts"] || tags["minecraft:coals"]

	sc := &desc.Scalars
	if tool, ok := comps.Tool(); ok {
		if tier, ok := tool.MiningTier(); ok {
			sc[ScalarToolTier] = toolTierLevels[tier] / 5
		}
		sc[ScalarMiningSpeed] = clamp01(float32(tool.MiningSpeed()) / 16)
	}
	sc[ScalarAttackDamage] = clamp01(float32(comps.AttributeTotal("minecraft:attack_damage")) / 16)
	for _, m := range comps.AttributeModifiers() {
		if m.Type == "minecraft:attack_speed" && m.Operation == "add_value" {
			// The player's base attack speed is 4; the modifier is the delta.
			sc[ScalarAttackSpeed] = clamp01(float32(4+m.Amount) / 4)
		}
	}
	sc[ScalarArmor] = clamp01(float32(comps.AttributeTotal("minecraft:armor")) / 10)
	sc[ScalarToughness] = clamp01(float32(comps.AttributeTotal("minecraft:armor_toughness")) / 4)
	sc[ScalarKnockbackResistance] = clamp01(float32(comps.AttributeTotal("minecraft:knockback_resistance")))

	var food struct {
		Nutrition  float64 `json:"nutrition"`
		Saturation float64 `json:"saturation"`
	}
	if ok, err := comps.Decode("minecraft:food", &food); ok && err == nil {
		sc[ScalarNutrition] = clamp01(float32(food.Nutrition) / 20)
		sc[ScalarSaturation] = clamp01(float32(food.Saturation) / 20)
	} else if f := info.Components.Food; f != nil {
		sc[ScalarNutrition] = clamp01(float32(f.Nutrition) / 20)
		sc[ScalarSaturation] = clamp01(float32(f.Saturation) / 20)
	}

	desc.MaxStackSize = info.MaxStackSize
	if v, ok := comps.Int("minecraft:max_stack_size"); ok {
		desc.MaxStackSize = v
	}
	if desc.MaxStackSize <= 0 {
		desc.MaxStackSize = 64
	}
	sc[ScalarMaxStack] = clamp01(float32(desc.MaxStackSize) / 64)
	if comps.Fireproof() || info.Fireproof {
		sc[ScalarFireproof] = 1
	}

	if v, ok := comps.Int("minecraft:max_damage"); ok {
		desc.MaxDamage = v
	} else if info.Components.MaxDamage != nil {
		desc.MaxDamage = *info.Components.MaxDamage
	}
	return desc
}

// EnchantmentInfo is the static data the encoder needs per enchantment.
type EnchantmentInfo struct {
	MaxLevel int
	IsCurse  bool
}

// Table is one Minecraft version's item descriptors and enchantment data.
type Table struct {
	Version      string
	Items        map[string]Descriptor // keyed by canonical id
	Enchantments map[string]EnchantmentInfo
}

// Describe returns the descriptor for an item id; ok is false for an id
// the version's data doesn't know (encoded as CategoryUnknownItem).
func (t *Table) Describe(id string) (Descriptor, bool) {
	if t == nil {
		return Descriptor{}, false
	}
	desc, ok := t.Items[CanonicalItemID(id)]
	return desc, ok
}

// Enchantment returns an enchantment's data, falling back to the vanilla
// table when the version's data has no enchantments.json (or doesn't
// list it - a datapack enchantment).
func (t *Table) Enchantment(id string) (EnchantmentInfo, bool) {
	if !strings.Contains(id, ":") {
		id = "minecraft:" + id
	}
	if t != nil {
		if info, ok := t.Enchantments[id]; ok {
			return info, true
		}
	}
	info, ok := vanillaEnchantments[id]
	return info, ok
}

// LoadTable reads dataBasePath/<version>/items and
// dataBasePath/<version>/enchantments.json (mc-data-gen's layout).
// enchantments.json is optional (older data); the vanilla fallback
// covers it.
func LoadTable(dataBasePath, version string) (*Table, error) {
	items, err := loader.LoadItemsDir(filepath.Join(dataBasePath, version, "items"))
	if err != nil {
		return nil, fmt.Errorf("inventoryobs: loading %s items: %w", version, err)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("inventoryobs: no item data for %s under %s", version, dataBasePath)
	}
	table := &Table{
		Version:      version,
		Items:        make(map[string]Descriptor, len(items)),
		Enchantments: map[string]EnchantmentInfo{},
	}
	for id, info := range items {
		table.Items[CanonicalItemID(id)] = DescribeItem(info)
	}
	if enchants, err := loader.LoadEnchantmentsFile(filepath.Join(dataBasePath, version, "enchantments.json")); err == nil {
		for id, rec := range enchants {
			table.Enchantments[id] = EnchantmentInfo{MaxLevel: rec.MaxLevel, IsCurse: rec.IsCurse}
		}
	}
	return table, nil
}

var (
	tableCacheMu sync.Mutex
	tableCache   = map[string]*Table{}
)

// SharedTable is LoadTable cached per (dataBasePath, version), so the
// many bots of one process share one table.
func SharedTable(dataBasePath, version string) (*Table, error) {
	key := dataBasePath + "\x00" + version
	tableCacheMu.Lock()
	defer tableCacheMu.Unlock()
	if t, ok := tableCache[key]; ok {
		return t, nil
	}
	t, err := LoadTable(dataBasePath, version)
	if err != nil {
		return nil, err
	}
	tableCache[key] = t
	return t, nil
}

// vanillaEnchantments is the fallback for data without
// enchantments.json (max levels and curses are unchanged 1.21.1-26.1).
var vanillaEnchantments = map[string]EnchantmentInfo{
	"minecraft:aqua_affinity":         {MaxLevel: 1},
	"minecraft:bane_of_arthropods":    {MaxLevel: 5},
	"minecraft:binding_curse":         {MaxLevel: 1, IsCurse: true},
	"minecraft:blast_protection":      {MaxLevel: 4},
	"minecraft:breach":                {MaxLevel: 4},
	"minecraft:channeling":            {MaxLevel: 1},
	"minecraft:density":               {MaxLevel: 5},
	"minecraft:depth_strider":         {MaxLevel: 3},
	"minecraft:efficiency":            {MaxLevel: 5},
	"minecraft:feather_falling":       {MaxLevel: 4},
	"minecraft:fire_aspect":           {MaxLevel: 2},
	"minecraft:fire_protection":       {MaxLevel: 4},
	"minecraft:flame":                 {MaxLevel: 1},
	"minecraft:fortune":               {MaxLevel: 3},
	"minecraft:frost_walker":          {MaxLevel: 2},
	"minecraft:impaling":              {MaxLevel: 5},
	"minecraft:infinity":              {MaxLevel: 1},
	"minecraft:knockback":             {MaxLevel: 2},
	"minecraft:looting":               {MaxLevel: 3},
	"minecraft:loyalty":               {MaxLevel: 3},
	"minecraft:luck_of_the_sea":       {MaxLevel: 3},
	"minecraft:lunge":                 {MaxLevel: 3},
	"minecraft:lure":                  {MaxLevel: 3},
	"minecraft:mending":               {MaxLevel: 1},
	"minecraft:multishot":             {MaxLevel: 1},
	"minecraft:piercing":              {MaxLevel: 4},
	"minecraft:power":                 {MaxLevel: 5},
	"minecraft:projectile_protection": {MaxLevel: 4},
	"minecraft:protection":            {MaxLevel: 4},
	"minecraft:punch":                 {MaxLevel: 2},
	"minecraft:quick_charge":          {MaxLevel: 3},
	"minecraft:respiration":           {MaxLevel: 3},
	"minecraft:riptide":               {MaxLevel: 3},
	"minecraft:sharpness":             {MaxLevel: 5},
	"minecraft:silk_touch":            {MaxLevel: 1},
	"minecraft:smite":                 {MaxLevel: 5},
	"minecraft:soul_speed":            {MaxLevel: 3},
	"minecraft:sweeping_edge":         {MaxLevel: 3},
	"minecraft:swift_sneak":           {MaxLevel: 3},
	"minecraft:thorns":                {MaxLevel: 3},
	"minecraft:unbreaking":            {MaxLevel: 3},
	"minecraft:vanishing_curse":       {MaxLevel: 1, IsCurse: true},
	"minecraft:wind_burst":            {MaxLevel: 3},
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
