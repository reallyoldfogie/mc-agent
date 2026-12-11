package structure

import (
	"strconv"
	"strings"
)

// EncodeSNBT renders t as Minecraft's text NBT format (SNBT) - the form a
// command like /setblock or /data accepts after a block/entity NBT
// argument, as opposed to the binary NBT this package's own decoder
// (nbt.go) reads from a .nbt file. Added for docs/plans/
// 28-trial-chamber-readiness.md (local to mc-rsi-trainer, untracked) gap
// 6: a captured structure's BlockEntry.BlockEntityData is already a
// decoded Tag (e.g. a real trial_spawner's normal_config/ominous_config
// or a vault's key_item/loot_table), and RCON-seeding that block for real
// needs it back in SNBT text to append to a /setblock command - this is
// the missing direction opposite everything else in this package, which
// only ever goes file bytes -> Tag.
//
// Every key is double-quoted unconditionally (rather than only when it
// needs it) - simpler, and accepted by every target this package cares
// about; vanilla's own command parser does not require unquoted keys.
func EncodeSNBT(t Tag) string {
	var b strings.Builder
	writeSNBT(&b, t)
	return b.String()
}

func writeSNBT(b *strings.Builder, t Tag) {
	switch t.Type {
	case TagByte:
		b.WriteString(strconv.FormatInt(t.I64, 10))
		b.WriteByte('b')
	case TagShort:
		b.WriteString(strconv.FormatInt(t.I64, 10))
		b.WriteByte('s')
	case TagInt:
		b.WriteString(strconv.FormatInt(t.I64, 10))
	case TagLong:
		b.WriteString(strconv.FormatInt(t.I64, 10))
		b.WriteByte('l')
	case TagFloat:
		b.WriteString(strconv.FormatFloat(t.F64, 'g', -1, 32))
		b.WriteByte('f')
	case TagDouble:
		b.WriteString(strconv.FormatFloat(t.F64, 'g', -1, 64))
		b.WriteByte('d')
	case TagString:
		writeSNBTString(b, t.Str)
	case TagByteArray:
		b.WriteString("[B;")
		for i, v := range t.Bytes {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.FormatInt(int64(int8(v)), 10))
		}
		b.WriteByte(']')
	case TagIntArray:
		b.WriteString("[I;")
		for i, v := range t.Ints {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.FormatInt(int64(v), 10))
		}
		b.WriteByte(']')
	case TagLongArray:
		b.WriteString("[L;")
		for i, v := range t.Longs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.FormatInt(v, 10))
		}
		b.WriteByte(']')
	case TagList:
		b.WriteByte('[')
		for i, elem := range t.List {
			if i > 0 {
				b.WriteByte(',')
			}
			writeSNBT(b, elem)
		}
		b.WriteByte(']')
	case TagCompound:
		b.WriteByte('{')
		first := true
		for k, v := range t.Compound {
			if !first {
				b.WriteByte(',')
			}
			first = false
			writeSNBTString(b, k)
			b.WriteByte(':')
			writeSNBT(b, v)
		}
		b.WriteByte('}')
	default:
		// TagEnd or an unrecognized type - no valid SNBT token for this;
		// emit nothing rather than a malformed command fragment. Callers
		// iterating a real file's own Tag tree never hit this case - every
		// tag decodeCompound/decodeList ever produce is one of the above.
	}
}

// writeSNBTString writes s as a double-quoted SNBT string, escaping
// backslash and double-quote (the only two characters SNBT strings
// require escaped).
func writeSNBTString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		if r == '"' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
}

// BlockStateCommand renders pe as the block-and-state argument a command
// like /setblock expects: "minecraft:name" alone, or
// "minecraft:name[prop1=val1,prop2=val2]" when pe.Properties is non-empty.
// Property order is not vanilla's own insertion order (PaletteEntry.
// Properties is a map) but /setblock accepts any order for the same
// block - unlike SNBT compound key order, which never matters either.
func BlockStateCommand(pe PaletteEntry) string {
	if len(pe.Properties) == 0 {
		return pe.Name
	}
	var b strings.Builder
	b.WriteString(pe.Name)
	b.WriteByte('[')
	first := true
	for k, v := range pe.Properties {
		if !first {
			b.WriteByte(',')
		}
		first = false
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(v)
	}
	b.WriteByte(']')
	return b.String()
}

// SetblockCommand renders the full "setblock x y z <block>[<props>]
// <nbt>" argument tail (everything after the position) a BlockEntry at
// world position (x,y,z) needs to recreate it faithfully via RCON: its
// block state, plus its block-entity NBT when it has one. destroy/replace
// mode is left to the caller (template seeding always uses "replace",
// see seedTemplateOres's own RCON calls) - this only builds the block+nbt
// portion common to either.
func SetblockCommand(pe PaletteEntry, blockEntityData *Tag) string {
	cmd := BlockStateCommand(pe)
	if blockEntityData != nil {
		cmd += EncodeSNBT(*blockEntityData)
	}
	return cmd
}
