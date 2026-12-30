package models

// ReplacedBlock is one world block a training seed overwrote via RCON, with
// what was there before (Previous, a block name such as "minecraft:stone").
// rlenv puts Previous back at the next Reset, so seeding doesn't slowly
// change the terrain of a working area that isn't re-cloned every Reset.
type ReplacedBlock struct {
	X, Y, Z  int
	Previous string
}
