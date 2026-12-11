package models

// WorldOperations provides access to world state for block queries.
type WorldOperations interface {
	GetWorld() World
	BlockNameAt(ix, iy, iz int) string

	// GetBlockPropertiesAt returns the named blockstate properties (e.g.
	// "vault_state": "unlocking") of the block at integer coordinates, and
	// whether the chunk is loaded there at all - BlockNameAt's sibling for
	// callers that need a specific property value, not just the block's
	// bare name. Added for docs/plans/28-trial-chamber-readiness.md (local
	// to mc-rsi-trainer, untracked): vault/trial_spawner lifecycle state is
	// exposed entirely as vanilla blockstate properties, already free,
	// local, per-chunk data this package decodes for every loaded block -
	// no RCON, no NBT parsing.
	GetBlockPropertiesAt(ix, iy, iz int) (props map[string]string, loaded bool)
}
