package structure

import (
	"strings"
	"testing"
)

func TestEncodeSNBT_Scalars(t *testing.T) {
	cases := []struct {
		name string
		tag  Tag
		want string
	}{
		{"byte", Tag{Type: TagByte, I64: 1}, "1b"},
		{"short", Tag{Type: TagShort, I64: 42}, "42s"},
		{"int", Tag{Type: TagInt, I64: 7}, "7"},
		{"long", Tag{Type: TagLong, I64: 123}, "123l"},
		{"float", Tag{Type: TagFloat, F64: 1.5}, "1.5f"},
		{"double", Tag{Type: TagDouble, F64: 2.5}, "2.5d"},
		{"string", Tag{Type: TagString, Str: "minecraft:zombie"}, `"minecraft:zombie"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EncodeSNBT(c.tag); got != c.want {
				t.Errorf("EncodeSNBT(%+v) = %q, want %q", c.tag, got, c.want)
			}
		})
	}
}

func TestEncodeSNBT_StringEscapesQuotesAndBackslashes(t *testing.T) {
	tag := Tag{Type: TagString, Str: `a"b\c`}
	want := `"a\"b\\c"`
	if got := EncodeSNBT(tag); got != want {
		t.Errorf("EncodeSNBT(%q) = %q, want %q", tag.Str, got, want)
	}
}

func TestEncodeSNBT_List(t *testing.T) {
	tag := Tag{Type: TagList, ListType: TagInt, List: []Tag{
		{Type: TagInt, I64: 1},
		{Type: TagInt, I64: 2},
		{Type: TagInt, I64: 3},
	}}
	want := "[1,2,3]"
	if got := EncodeSNBT(tag); got != want {
		t.Errorf("EncodeSNBT(list) = %q, want %q", got, want)
	}
}

func TestEncodeSNBT_IntArray(t *testing.T) {
	tag := Tag{Type: TagIntArray, Ints: []int32{1, -2, 3}}
	want := "[I;1,-2,3]"
	if got := EncodeSNBT(tag); got != want {
		t.Errorf("EncodeSNBT(int array) = %q, want %q", got, want)
	}
}

// TestEncodeSNBT_RealTrialSpawnerConfig mirrors a real vanilla trial
// spawner's own block-entity NBT (see docs/plans/
// 28-trial-chamber-readiness.md gap 6, local to mc-rsi-trainer and
// untracked - block entity live-dumped from spawner/melee/zombie.nbt, one
// of the vanilla client's own bundled trial-chamber structure pieces):
// {id:"minecraft:trial_spawner", normal_config:"...", ominous_config:"..."}.
// Confirms a nested, multi-key compound round-trips to something a real
// /setblock command accepts - exact key order isn't checked (Tag.Compound
// is a map), just that every key:value pair is present and well-formed.
func TestEncodeSNBT_RealTrialSpawnerConfig(t *testing.T) {
	tag := Tag{Type: TagCompound, Compound: map[string]Tag{
		"id":             {Type: TagString, Str: "minecraft:trial_spawner"},
		"normal_config":  {Type: TagString, Str: "minecraft:trial_chamber/melee/zombie/normal"},
		"ominous_config": {Type: TagString, Str: "minecraft:trial_chamber/melee/zombie/ominous"},
	}}
	got := EncodeSNBT(tag)
	if got[0] != '{' || got[len(got)-1] != '}' {
		t.Fatalf("EncodeSNBT(compound) = %q, want a {...}-wrapped compound", got)
	}
	for _, want := range []string{
		`"id":"minecraft:trial_spawner"`,
		`"normal_config":"minecraft:trial_chamber/melee/zombie/normal"`,
		`"ominous_config":"minecraft:trial_chamber/melee/zombie/ominous"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("EncodeSNBT(compound) = %q, missing %q", got, want)
		}
	}
}

// TestEncodeSNBT_RealVaultConfig mirrors a real vanilla vault's own
// nested config compound (live-dumped from reward/vault.nbt): {id:...,
// config:{key_item:{id:...,count:1},loot_table:...}} - the nested-
// compound case the trial spawner's own data above doesn't exercise.
func TestEncodeSNBT_RealVaultConfig(t *testing.T) {
	tag := Tag{Type: TagCompound, Compound: map[string]Tag{
		"id": {Type: TagString, Str: "minecraft:vault"},
		"config": {Type: TagCompound, Compound: map[string]Tag{
			"key_item": {Type: TagCompound, Compound: map[string]Tag{
				"id":    {Type: TagString, Str: "minecraft:trial_key"},
				"count": {Type: TagInt, I64: 1},
			}},
			"loot_table": {Type: TagString, Str: "minecraft:chests/trial_chambers/reward"},
		}},
	}}
	got := EncodeSNBT(tag)
	for _, want := range []string{
		`"id":"minecraft:vault"`,
		`"key_item":{`,
		`"id":"minecraft:trial_key"`,
		`"count":1`,
		`"loot_table":"minecraft:chests/trial_chambers/reward"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("EncodeSNBT(vault config) = %q, missing %q", got, want)
		}
	}
}

func TestBlockStateCommand_NoProperties(t *testing.T) {
	pe := PaletteEntry{Name: "minecraft:trial_spawner"}
	if got := BlockStateCommand(pe); got != "minecraft:trial_spawner" {
		t.Errorf("BlockStateCommand(no props) = %q, want %q", got, "minecraft:trial_spawner")
	}
}

func TestBlockStateCommand_WithProperties(t *testing.T) {
	pe := PaletteEntry{Name: "minecraft:vault", Properties: map[string]string{"facing": "north"}}
	want := "minecraft:vault[facing=north]"
	if got := BlockStateCommand(pe); got != want {
		t.Errorf("BlockStateCommand(with props) = %q, want %q", got, want)
	}
}

func TestSetblockCommand_AppendsNBTWhenPresent(t *testing.T) {
	pe := PaletteEntry{Name: "minecraft:chest", Properties: map[string]string{"facing": "south"}}
	nbt := &Tag{Type: TagCompound, Compound: map[string]Tag{
		"LootTable": {Type: TagString, Str: "minecraft:chests/trial_chambers/supply"},
	}}
	got := SetblockCommand(pe, nbt)
	wantPrefix := "minecraft:chest[facing=south]{"
	if len(got) < len(wantPrefix) || got[:len(wantPrefix)] != wantPrefix {
		t.Fatalf("SetblockCommand = %q, want prefix %q", got, wantPrefix)
	}
	if !strings.Contains(got, `"LootTable":"minecraft:chests/trial_chambers/supply"`) {
		t.Errorf("SetblockCommand = %q, missing LootTable", got)
	}
}

func TestSetblockCommand_NoNBTWhenAbsent(t *testing.T) {
	pe := PaletteEntry{Name: "minecraft:tuff_bricks"}
	want := "minecraft:tuff_bricks"
	if got := SetblockCommand(pe, nil); got != want {
		t.Errorf("SetblockCommand(no block entity) = %q, want %q", got, want)
	}
}

