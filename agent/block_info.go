package agent

import "github.com/reallyoldfogie/mc-agent/models"

// GetBlockAt returns the block state ID at the given coordinates.
// Implements TrajectoryValidator interface.
func (a *agent) GetBlockAt(x, y, z float64) (blockStateID uint32, loaded bool) {
	if a.worldMgr == nil {
		return 0, false
	}
	return a.worldMgr.GetBlockAt(x, y, z)
}

// GetCollisionBoxes returns the collision shapes for a block at the given position.
// Implements TrajectoryValidator interface.
func (a *agent) GetCollisionBoxes(blockStateID uint32, x, y, z int) []models.AABB {
	if a.shapeMgr == nil {
		return nil
	}
	return a.shapeMgr.GetCollisionBoxes(blockStateID, x, y, z)
}

// IsSolid returns true if the given block state is solid (has collision).
// Implements TrajectoryValidator interface.
func (a *agent) IsSolid(stateID uint32) bool {
	if a.shapeMgr == nil {
		return false
	}
	return a.shapeMgr.IsSolid(stateID)
}

func (a *agent) BlockName(stateID uint32) string {
	if a.shapeMgr == nil {
		return ""
	}
	return a.shapeMgr.BlockName(stateID)
}

func (a *agent) FullBlockName(stateID uint32) string {
	if a.shapeMgr == nil {
		return ""
	}
	return a.shapeMgr.FullBlockName(stateID)
}

// GetBlockPropertiesAt returns the named blockstate properties of the
// block at integer coordinates (ix, iy, iz) - BlockNameAt's sibling for
// a caller that needs a specific property value (e.g. vault_state,
// trial_spawner_state), not just the block's bare name. Mirrors
// BlockNameAt's own world.GetBlockAt lookup exactly (+0.5 centering,
// loaded check), just resolving properties instead of a name.
func (a *agent) GetBlockPropertiesAt(ix, iy, iz int) (map[string]string, bool) {
	world := a.GetWorld()
	if world == nil || a.shapeMgr == nil {
		return nil, false
	}
	stateID, loaded := world.GetBlockAt(float64(ix)+0.5, float64(iy)+0.5, float64(iz)+0.5)
	if !loaded {
		return nil, false
	}
	return a.shapeMgr.GetBlockProperties(stateID), true
}
