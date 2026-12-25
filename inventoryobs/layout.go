// Package inventoryobs encodes the player's inventory into the RL
// observation as fixed-width, version-independent slot records
// (mc-rsi-trainer docs/plans/37 "M7"). Nothing in a record is a numeric
// registry id: an item is identified by a deterministic code derived
// from its canonical string id, plus semantic descriptors (categories,
// tool tier, attack/armor stats, durability, enchantments) taken from
// mc-data-gen's per-version item data. A model trained on one Minecraft
// version therefore sees the same record for the same item on another.
//
// The records are consumed by cRL-go's learned slot encoder
// (actorcritic.InputLayout, see Layout), which encodes every record with
// one shared MLP and pools the bag.
package inventoryobs

import "github.com/reallyoldfogie/cRL-go/pkg/actorcritic"

// Slot record order (NumSlots records).
const (
	// BagStart..BagStart+BagSlots-1: hotbar 0-8, then main inventory
	// rows (player-inventory window slots 9-35), row-major.
	BagStart = 0
	BagSlots = 36
	// MainHandRecord is a copy of the selected hotbar slot's record, so
	// "what am I holding" never has to be inferred from isSelected.
	MainHandRecord = 36
	OffhandRecord  = 37
	// ArmorStart..ArmorStart+3: head, chest, legs, feet.
	ArmorStart = 38
	ArmorSlots = 4

	NumSlots = 42
)

// Record feature columns. Ranges marked reserved are always zero today;
// later additions fill them without moving any existing index (the
// encoder's weights for reserved columns start at zero - see Layout).
const (
	ColPresent         = 0 // 1 when the slot holds an item
	ColCountDiv64      = 1
	ColCountFracStack  = 2 // count / max stack size
	ColSelected        = 3 // selected hotbar slot (and the main-hand record)
	ColIdentity        = 4 // 4..19: 16-d identity code of the canonical id
	IdentityDims       = 16
	ColCategory        = 20 // 20..35: category multi-hot (Category* below)
	ColScalar          = 36 // 36..47: static scalars (Scalar* below)
	ColHasDurability   = 48
	ColDurabilityLeft  = 49 // remaining fraction, 1 = undamaged
	ColEnchanted       = 50
	ColCursed          = 51
	ColStoredEnchants  = 52 // enchanted book (stored_enchantments)
	ColEnchantCode     = 53 // 53..60: sum over enchantments of (level/max) * code(name)
	EnchantCodeDims    = 8
	ColNamedEnchants   = 61 // 61..76: level/max for NamedEnchantments, then reserved
	NamedEnchantSlots  = 16
	ColContainer       = 77 // 77..79: reserved for bundles / shulker boxes
	ContainerSlots     = 3
	SlotWidth          = 80
	ColCategoryReserve = ColCategory + 15
	ColScalarReserve   = ColScalar + 11
)

// Categories (offsets from ColCategory).
const (
	CategoryPickaxe = iota
	CategoryAxe
	CategoryShovel
	CategoryHoe
	CategorySword
	CategoryOtherMelee // mace, trident, spears
	CategoryRanged     // bow, crossbow, trident
	CategoryAmmo       // arrows
	CategoryShield
	CategoryArmor // player-worn head/chest/legs/feet
	CategoryGlider
	CategoryFood
	CategoryBlock       // places a block
	CategoryIngredient  // ingots, gems, raw materials, nuggets, coal, dusts
	CategoryUnknownItem // no descriptor for this id in the version's data
	numCategories
)

// Static scalars (offsets from ColScalar).
const (
	ScalarToolTier = iota // mining tier / 5 (wood/gold 1 ... netherite 5)
	ScalarMiningSpeed
	ScalarAttackDamage
	ScalarAttackSpeed
	ScalarArmor
	ScalarToughness
	ScalarKnockbackResistance
	ScalarNutrition
	ScalarSaturation
	ScalarMaxStack
	ScalarFireproof
	numScalars
)

// NamedEnchantments get their own level/maxLevel column, in this order,
// starting at ColNamedEnchants. Append only: new names go into the
// reserved remainder (NamedEnchantSlots - len) without moving these.
var NamedEnchantments = []string{
	"minecraft:efficiency",
	"minecraft:fortune",
	"minecraft:silk_touch",
	"minecraft:unbreaking",
	"minecraft:mending",
	"minecraft:protection",
	"minecraft:feather_falling",
	"minecraft:sharpness",
	"minecraft:looting",
}

// ObservationSize is the number of features the inventory adds to an
// observation: one inventoryKnown flag, then NumSlots records.
const ObservationSize = 1 + NumSlots*SlotWidth

// ReservedColumns lists every record column that is reserved (always
// zero) today.
func ReservedColumns() []int {
	var cols []int
	cols = append(cols, ColCategoryReserve)
	cols = append(cols, ColScalarReserve)
	for c := ColNamedEnchants + len(NamedEnchantments); c < ColNamedEnchants+NamedEnchantSlots; c++ {
		cols = append(cols, c)
	}
	for c := ColContainer; c < ColContainer+ContainerSlots; c++ {
		cols = append(cols, c)
	}
	return cols
}

// Layout describes the inventory block for cRL-go's slot encoder, given
// the observation index of the inventoryKnown flag (the records start
// right after it).
func Layout(flagIndex int) actorcritic.InputLayout {
	return actorcritic.InputLayout{SlotBlocks: []actorcritic.SlotBlock{{
		Name:         "inventory",
		Offset:       flagIndex + 1,
		NumSlots:     NumSlots,
		SlotWidth:    SlotWidth,
		HiddenSize:   64,
		OutSize:      32,
		ReservedCols: ReservedColumns(),
		Groups: []actorcritic.SlotGroup{
			{Name: "bag", Start: BagStart, Count: BagSlots, Pool: actorcritic.SlotPoolSumMax},
			{Name: "main_hand", Start: MainHandRecord, Count: 1, Pool: actorcritic.SlotPoolConcat},
			{Name: "offhand", Start: OffhandRecord, Count: 1, Pool: actorcritic.SlotPoolConcat},
			{Name: "armor", Start: ArmorStart, Count: ArmorSlots, Pool: actorcritic.SlotPoolConcat},
		},
	}}}
}
