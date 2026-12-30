package agent

import (
	"context"
	"strings"
	"sync"

	"github.com/reallyoldfogie/mc-agent/models"
)

// seedJournal records the blocks the training seeds (SeedNearbyBlock,
// SeedReachableBlock, SeedBlockAt, SeedBed) overwrite, so rlenv can put
// the original terrain back at the next Reset - see TakeReplacedBlocks.
type seedJournal struct {
	mu      sync.Mutex
	entries []models.ReplacedBlock
}

// seedSetBlock places state at (x, y, z) via RCON, first noting the block
// this bot sees there. A cell the bot can't see (chunk not loaded) is
// placed without a note: there is nothing known to put back, and a Reset
// that re-clones the area heals it anyway.
func (a *agent) seedSetBlock(ctx context.Context, x, y, z int64, state string) error {
	prev := a.BlockNameAt(int(x), int(y), int(z))
	if _, err := a.cfg.RCON.SetBlock(ctx, x, y, z, state, "replace").Exec(ctx); err != nil {
		return err
	}
	if knownBlockName(prev) {
		a.seedJournal.mu.Lock()
		a.seedJournal.entries = append(a.seedJournal.entries, models.ReplacedBlock{X: int(x), Y: int(y), Z: int(z), Previous: prev})
		a.seedJournal.mu.Unlock()
	}
	return nil
}

// knownBlockName reports whether BlockNameAt returned a real block name,
// not one of its "can't tell" placeholders.
func knownBlockName(name string) bool {
	return name != "" && name != "unknown" && !strings.HasPrefix(name, "<")
}

// TakeReplacedBlocks returns every block a seed has overwritten since the
// last call, oldest first, and forgets them (rlenv.SeedJournal).
func (a *agent) TakeReplacedBlocks() []models.ReplacedBlock {
	a.seedJournal.mu.Lock()
	defer a.seedJournal.mu.Unlock()
	out := a.seedJournal.entries
	a.seedJournal.entries = nil
	return out
}
