package inventoryobs

// Enchantment is one enchantment on a stack, by registry name.
type Enchantment struct {
	ID    string // e.g. "minecraft:efficiency"
	Level int
}

// Stack is one inventory slot's contents: the item's string id plus the
// per-stack component patch the server sent (only what differs from the
// item's defaults).
type Stack struct {
	ItemID string // "" or "minecraft:air" for an empty slot
	Count  int
	// Damage is the damage component (0 when absent = undamaged).
	Damage int
	// MaxDamage overrides the item's default durability when > 0 (a
	// max_damage patch).
	MaxDamage int
	// Enchantments / StoredEnchantments are the enchantments and
	// stored_enchantments (enchanted books) components.
	Enchantments       []Enchantment
	StoredEnchantments []Enchantment
}

// Empty reports whether the slot holds nothing.
func (s Stack) Empty() bool {
	return s.Count <= 0 || s.ItemID == "" || s.ItemID == "minecraft:air"
}

// Inventory is the player inventory in record order inputs.
type Inventory struct {
	Hotbar [9]Stack
	// Main is the 27 main-inventory slots (window slots 9-35), row-major.
	Main [27]Stack
	// Armor is head, chest, legs, feet.
	Armor   [4]Stack
	Offhand Stack
	// Selected is the selected hotbar index (0-8).
	Selected int
}

// EncodeStack writes one record (len(dst) must be SlotWidth). dst is
// fully overwritten.
func EncodeStack(dst []float32, stack Stack, selected bool, table *Table) {
	for i := range dst[:SlotWidth] {
		dst[i] = 0
	}
	if stack.Empty() {
		return
	}
	desc, known := table.Describe(stack.ItemID)
	if !known {
		desc.MaxStackSize = 64
		desc.Categories[CategoryUnknownItem] = true
	}

	dst[ColPresent] = 1
	dst[ColCountDiv64] = clamp01(float32(stack.Count) / 64)
	dst[ColCountFracStack] = clamp01(float32(stack.Count) / float32(desc.MaxStackSize))
	if selected {
		dst[ColSelected] = 1
	}
	code := IdentityCode(stack.ItemID)
	copy(dst[ColIdentity:ColIdentity+IdentityDims], code[:])
	for c, on := range desc.Categories {
		if on {
			dst[ColCategory+c] = 1
		}
	}
	copy(dst[ColScalar:ColScalar+numScalars], desc.Scalars[:])

	maxDamage := desc.MaxDamage
	if stack.MaxDamage > 0 {
		maxDamage = stack.MaxDamage
	}
	if maxDamage > 0 {
		dst[ColHasDurability] = 1
		dst[ColDurabilityLeft] = clamp01(1 - float32(stack.Damage)/float32(maxDamage))
	}

	enchants := stack.Enchantments
	if len(stack.StoredEnchantments) > 0 {
		dst[ColStoredEnchants] = 1
		enchants = append(append([]Enchantment(nil), enchants...), stack.StoredEnchantments...)
	}
	for _, e := range enchants {
		if e.Level <= 0 {
			continue
		}
		dst[ColEnchanted] = 1
		info, ok := table.Enchantment(e.ID)
		maxLevel := info.MaxLevel
		if !ok || maxLevel <= 0 {
			maxLevel = e.Level
		}
		if info.IsCurse {
			dst[ColCursed] = 1
		}
		frac := clamp01(float32(e.Level) / float32(maxLevel))
		ecode := EnchantmentCode(e.ID)
		for i, v := range ecode {
			dst[ColEnchantCode+i] = clampUnit(dst[ColEnchantCode+i] + frac*v)
		}
		for i, name := range NamedEnchantments {
			if CanonicalEnchantmentID(e.ID) == name && frac > dst[ColNamedEnchants+i] {
				dst[ColNamedEnchants+i] = frac
			}
		}
	}
}

// Encode writes the inventory block (ObservationSize values: the
// inventoryKnown flag, then NumSlots records) into dst. known=false
// (no inventory sync yet) writes all zeros.
func Encode(dst []float32, inv Inventory, known bool, table *Table) {
	block := dst[:ObservationSize]
	for i := range block {
		block[i] = 0
	}
	if !known {
		return
	}
	block[0] = 1
	records := block[1:]
	record := func(i int) []float32 { return records[i*SlotWidth : (i+1)*SlotWidth] }

	selected := inv.Selected
	if selected < 0 || selected > 8 {
		selected = 0
	}
	for i, s := range inv.Hotbar {
		EncodeStack(record(BagStart+i), s, i == selected, table)
	}
	for i, s := range inv.Main {
		EncodeStack(record(BagStart+9+i), s, false, table)
	}
	EncodeStack(record(MainHandRecord), inv.Hotbar[selected], true, table)
	EncodeStack(record(OffhandRecord), inv.Offhand, false, table)
	for i, s := range inv.Armor {
		EncodeStack(record(ArmorStart+i), s, false, table)
	}
}

// CanonicalEnchantmentID adds the minecraft namespace when missing.
func CanonicalEnchantmentID(id string) string {
	for i := 0; i < len(id); i++ {
		if id[i] == ':' {
			return id
		}
	}
	return "minecraft:" + id
}

func clampUnit(v float32) float32 {
	if v < -1 {
		return -1
	}
	if v > 1 {
		return 1
	}
	return v
}
