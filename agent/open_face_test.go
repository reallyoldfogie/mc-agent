package agent

import (
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/movement"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// TestSurfacePointsOnlyFaceTheEye guards the 2026-12-25 fix: a crafting
// table at x 535..536 seen from an eye at x 534.5 above it may only be
// clicked on faces turned toward the eye (west, up), never the far east face
// that the old LOS check accepted because its ray only stopped at the
// target block.
func TestSurfacePointsOnlyFaceTheEye(t *testing.T) {
	box := models.NewAABB(535, -6, -60, 536, -5, -59)
	ox, oy, oz := 534.5, -3.38, -59.7
	seen := map[models.BlockFace]bool{}
	for _, fp := range surfacePointsForBox(box, 3) {
		if fp.facesEye(ox, oy, oz) {
			seen[fp.Face] = true
		}
	}
	for _, f := range []models.BlockFace{models.FaceEast, models.FaceDown} {
		if seen[f] {
			t.Errorf("face %d is turned away from the eye but was accepted", f)
		}
	}
	for _, f := range []models.BlockFace{models.FaceWest, models.FaceUp} {
		if !seen[f] {
			t.Errorf("face %d is turned toward the eye but was rejected", f)
		}
	}
}

func TestChooseOpenFacePicksTheNearFace(t *testing.T) {
	cases := []struct {
		dx, dy, dz float64
		want       models.BlockFace
	}{
		{+3, 0, 0, models.FaceWest},
		{-3, 0, 0, models.FaceEast},
		{0, 0, +3, models.FaceNorth},
		{0, 0, -3, models.FaceSouth},
		{0, +3, 0, models.FaceDown},
		{0, -3, 0, models.FaceUp},
	}
	for _, c := range cases {
		if got := nearFace(c.dx, c.dy, c.dz); got != c.want {
			t.Errorf("block at offset (%v,%v,%v): got face %d, want %d", c.dx, c.dy, c.dz, got, c.want)
		}
	}
}

// openContainerAimed finds the standing-sneak stance through this method by
// type assertion; a rename would silently bring back sneak-suppressed opens.
var _ interface{ StandingSneakRequested() bool } = (*movement.PhysicsMovementExecutor)(nil)

// rlenv's craftReady reaches findCraftingTable through this optional interface.
var _ rlenv.CraftingTableRangeAgent = (*agent)(nil)
