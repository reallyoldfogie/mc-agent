package agent

import (
	"github.com/reallyoldfogie/mc-agent/models"
)

// onChunkLoad runs after the world manager has applied the chunk payload.
func (a *agent) onChunkLoad(pos models.ChunkPos) error {
	if a.hpaUpdateHandler != nil {
		a.hpaUpdateHandler.OnChunkChange(pos)
	}
	a.notifyNavigationWorldChange(pos)
	a.logf("[onChunkLoad %s] Loaded chunk: %#v", a.cfg.Name, pos)
	return nil
}

// onChunkUnload revokes cached topology and wakes relevant continuations.
func (a *agent) onChunkUnload(pos models.ChunkPos) error {
	if a.hpaUpdateHandler != nil {
		a.hpaUpdateHandler.OnChunkChange(pos)
	}
	a.notifyNavigationWorldChange(pos)
	a.logf("[onChunkUnload %s] Unload chunk: %#v", a.cfg.Name, pos)
	return nil
}

// Exported wrappers for external wiring
func (a *agent) HandleChunkLoad(pos models.ChunkPos) error   { return a.onChunkLoad(pos) }
func (a *agent) HandleChunkUnload(pos models.ChunkPos) error { return a.onChunkUnload(pos) }
