package agent

import (
	"bytes"
	"testing"

	v1_21_1 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_1"
	v1_21_5 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_5"
	v26_1 "github.com/reallyoldfogie/mc-agent/handler_versions/v26_1"
	"github.com/reallyoldfogie/mc-agent/inventoryobs"
	"github.com/reallyoldfogie/mc-agent/models"
)

type fixedItemNames map[int32]string

func (f fixedItemNames) GetItemNameByID(id int32) string { return f[id] }

func varint(v int) []byte {
	var out []byte
	u := uint32(v)
	for {
		b := byte(u & 0x7f)
		u >>= 7
		if u != 0 {
			out = append(out, b|0x80)
			continue
		}
		return append(out, b)
	}
}

func componentID(t *testing.T, namer models.SlotComponentNamer, name string) int {
	t.Helper()
	for id := int32(0); id < 256; id++ {
		if n, ok := namer.SlotComponentName(id); ok && n == name {
			return int(id)
		}
	}
	t.Fatalf("no component %q", name)
	return 0
}

// TestSlotDecoderAcrossVersions: a wire slot with damage + enchantments,
// decoded by each version's own DecodeSlot, comes out as the same
// version-independent Stack. 1.21.1-1.21.4 append a show_in_tooltip
// byte to the enchantment list; 1.21.5+ don't.
func TestSlotDecoderAcrossVersions(t *testing.T) {
	for _, tt := range []struct {
		version        string
		handler        models.VersionHandler
		tooltipTrailer bool
	}{
		{"1.21.1", v1_21_1.NewHandler(nil, nil), true},
		{"1.21.5", v1_21_5.NewHandler(nil, nil), false},
		{"26.1", v26_1.NewHandler(nil, nil), false},
	} {
		t.Run(tt.version, func(t *testing.T) {
			containers := tt.handler.Play().Containers()
			namer := containers.(models.SlotComponentNamer)

			enchants := append(varint(2), varint(1)...) // 2 entries; index 1 = efficiency
			enchants = append(enchants, varint(5)...)
			enchants = append(enchants, varint(0)...) // index 0 = looting
			enchants = append(enchants, varint(3)...)
			if tt.tooltipTrailer {
				enchants = append(enchants, 1)
			}
			var wire []byte
			wire = append(wire, varint(1)...)   // count
			wire = append(wire, varint(830)...) // item id
			wire = append(wire, varint(2)...)   // components to add
			wire = append(wire, varint(0)...)   // components to remove
			wire = append(wire, varint(componentID(t, namer, "damage"))...)
			wire = append(wire, varint(40)...)
			wire = append(wire, varint(componentID(t, namer, "enchantments"))...)
			wire = append(wire, enchants...)

			slot, n, err := containers.DecodeSlot(bytes.NewReader(wire))
			if err != nil {
				t.Fatalf("DecodeSlot: %v", err)
			}
			if int(n) != len(wire) {
				t.Fatalf("DecodeSlot consumed %d of %d bytes", n, len(wire))
			}

			decoder := slotDecoder{
				itemMgr:      fixedItemNames{830: "minecraft:diamond_pickaxe"},
				namer:        namer,
				enchantments: []string{"minecraft:looting", "minecraft:efficiency"},
			}
			got := decoder.stack(slot)
			want := inventoryobs.Stack{
				ItemID: "minecraft:diamond_pickaxe", Count: 1, Damage: 40,
				Enchantments: []inventoryobs.Enchantment{{ID: "minecraft:efficiency", Level: 5}, {ID: "minecraft:looting", Level: 3}},
			}
			if got.ItemID != want.ItemID || got.Count != want.Count || got.Damage != want.Damage ||
				len(got.Enchantments) != 2 || got.Enchantments[0] != want.Enchantments[0] || got.Enchantments[1] != want.Enchantments[1] {
				t.Fatalf("got %+v\nwant %+v", got, want)
			}
		})
	}
}
