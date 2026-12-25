package inventoryobs

import (
	"crypto/sha256"
	"encoding/binary"
	"strings"
)

// itemAliases maps an item id that was renamed between supported
// versions to one canonical (newest) id, so the renamed item keeps its
// identity code. Add an entry whenever the cross-version id diff test
// (TestCrossVersionItemIDDiff) reports a rename.
var itemAliases = map[string]string{
	// 1.21.9 added copper chains and renamed the plain chain.
	"minecraft:chain": "minecraft:iron_chain",
}

// CanonicalItemID normalizes an item id: adds the minecraft namespace
// when missing and resolves renames (itemAliases).
func CanonicalItemID(id string) string {
	if id == "" {
		return ""
	}
	if !strings.Contains(id, ":") {
		id = "minecraft:" + id
	}
	if canonical, ok := itemAliases[id]; ok {
		return canonical
	}
	return id
}

// IdentityCode is the item's 16-d identity code: a pure function of the
// canonical id, so the same item has the same code in every version and
// a new item gets its own code without any vocabulary file. Each
// component is uniform in [-1, 1), derived from SHA-256 of
// "item:" + canonical id.
func IdentityCode(id string) [IdentityDims]float32 {
	var out [IdentityDims]float32
	hashToUnit(out[:], "item:"+CanonicalItemID(id))
	return out
}

// EnchantmentCode is an enchantment's 8-d code, from SHA-256 of
// "enchantment:" + id (a different domain from item codes).
func EnchantmentCode(id string) [EnchantCodeDims]float32 {
	var out [EnchantCodeDims]float32
	if !strings.Contains(id, ":") {
		id = "minecraft:" + id
	}
	hashToUnit(out[:], "enchantment:"+id)
	return out
}

// hashToUnit fills dst with values in [-1, 1) from 16-bit chunks of
// SHA-256(key) (32 bytes = 16 values; longer dst re-hashes with a
// counter suffix).
func hashToUnit(dst []float32, key string) {
	for block := 0; len(dst) > 0; block++ {
		input := key
		if block > 0 {
			input = key + "#" + string(rune('0'+block))
		}
		sum := sha256.Sum256([]byte(input))
		for i := 0; i+1 < len(sum) && len(dst) > 0; i += 2 {
			v := binary.BigEndian.Uint16(sum[i : i+2])
			dst[0] = float32(v)/32768 - 1
			dst = dst[1:]
		}
	}
}
