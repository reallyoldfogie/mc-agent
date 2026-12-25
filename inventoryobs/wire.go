package inventoryobs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
)

// Wire-format parsing of the few slot components the records use, from
// the bytes a component's decoded Data re-serializes to (its generated
// WriteTo). These formats are the same in every supported version except
// for the trailing show_in_tooltip boolean 1.21.1-1.21.4 append to
// enchantment lists, which is never read.

// ParseVarIntComponent parses damage / max_damage / max_stack_size.
func ParseVarIntComponent(data []byte) (int, error) {
	v, err := readVarInt(bytes.NewReader(data))
	return int(v), err
}

// RawEnchantment is an enchantment as the wire carries it: an index into
// the minecraft:enchantment registry plus a level.
type RawEnchantment struct {
	RegistryIndex int
	Level         int
}

// ParseEnchantmentsComponent parses enchantments / stored_enchantments:
// varint count, then (varint registry index, varint level) per entry.
func ParseEnchantmentsComponent(data []byte) ([]RawEnchantment, error) {
	r := bytes.NewReader(data)
	n, err := readVarInt(r)
	if err != nil {
		return nil, err
	}
	if n < 0 || int(n) > len(data) {
		return nil, fmt.Errorf("enchantments: bad count %d", n)
	}
	out := make([]RawEnchantment, 0, n)
	for i := int32(0); i < n; i++ {
		id, err := readVarInt(r)
		if err != nil {
			return nil, fmt.Errorf("enchantments: entry %d id: %w", i, err)
		}
		level, err := readVarInt(r)
		if err != nil {
			return nil, fmt.Errorf("enchantments: entry %d level: %w", i, err)
		}
		out = append(out, RawEnchantment{RegistryIndex: int(id), Level: int(level)})
	}
	return out, nil
}

func readVarInt(r io.ByteReader) (int32, error) {
	var value uint32
	for i := 0; i < 5; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		value |= uint32(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return int32(value), nil
		}
	}
	return 0, errors.New("varint too long")
}
