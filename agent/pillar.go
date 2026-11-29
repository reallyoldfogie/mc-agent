package agent

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
)

// pillarRiseThreshold is how far (in blocks) the bot's feet must have
// risen above its pre-jump Y before PillarUp places the filler block
// into the now-vacated cell below it. Vanilla's jump peak is ~1.25
// blocks (physics.JumpVelocity=0.42, decelerated by gravity) - 0.4 is
// comfortably past "still overlapping the original cell" (found live
// placing into your own standing cell either silently fails or displaces
// you oddly) while still well before the ~500-600ms round trip back to
// the ground, leaving real margin on both sides.
const pillarRiseThreshold = 0.4

// pillarRisePollInterval/pillarRiseTimeout bound how long PillarUp waits
// for pillarRiseThreshold after jumping before giving up - a jump that
// never registers (blocked overhead despite the mine above, or the bot
// wasn't actually on solid ground to jump from) must fail cleanly, not
// hang forever polling a position that never changes.
const (
	pillarRisePollInterval = 20 * time.Millisecond
	pillarRiseTimeout      = 800 * time.Millisecond
)

// pillarSettleTolerance/pillarSettleTimeout bound how long PillarUp waits,
// after placement is confirmed, for the bot's own Y to actually come back
// down and rest on the new floor - found live, 2026-11-28: returning the
// instant the block appears can catch the bot still mid-fall from the
// jump's ~1.25-block peak, well above the expected settled Y of startY+1.
const (
	pillarSettleTolerance = 0.1
	pillarSettleTimeout   = 800 * time.Millisecond
)

// PillarUp implements models.CommandAgent: the real Minecraft survival
// technique for climbing straight up through solid rock with no existing
// open path - mine the block directly overhead, jump, and place a block
// into the cell just vacated before falling back into it, net +1 Y with
// a brand-new floor where there wasn't one. Unlike every MineUp-family
// PathFinder move (pathfinding/movement.go), this is NOT integrated into
// the A* search - see docs/plans/PILLAR_JUMP_PLAN.md's "Option A vs
// Option B" for why: the search has no concept of inventory, and
// pillaring consumes a real, finite resource (one itemName per level)
// the search would otherwise plan past unknowingly. Callers invoke this
// directly instead (a chat command, or explicit stuck-recovery logic),
// one level per call - the same single-step-at-a-time shape MineDown
// and friends already use, just outside the pathfinder.
//
// First version, not yet live-tested against a real server (see the plan
// doc's own status) - the rise-detection window (pillarRiseThreshold/
// pillarRiseTimeout) is a best-effort physics approximation, not
// confirmed against live jump telemetry the way e.g.
// docs/plans/WATER_TRAVERSAL_PATHFINDING_PLAN.md's speed constants were
// checked against decompiled source.
func (a *agent) PillarUp(ctx context.Context, itemName string) error {
	if a.InventoryCount(itemName) == 0 {
		return fmt.Errorf("pillar up with %s: none in the inventory", itemName)
	}

	pos, _, _, ok := a.GetPosition()
	if !ok {
		return fmt.Errorf("pillar up with %s: position not initialized", itemName)
	}
	startY := pos.Y
	bx := math.Floor(pos.X)
	by := math.Floor(pos.Y)
	bz := math.Floor(pos.Z)

	// The block directly overhead (two above current feet - the cell the
	// bot's own head is about to rise into) must be clear to jump at all.
	// A no-op if already air, same as every other MineBlockAt caller.
	overhead := models.V3{X: bx, Y: by + 2, Z: bz}
	if err := a.MineBlockAt(ctx, overhead, models.FaceDown); err != nil {
		return fmt.Errorf("pillar up with %s: clearing overhead: %w", itemName, err)
	}

	want := normalizeItemName(itemName)
	if err := a.equipAndConfirm(ctx, itemName, want); err != nil {
		return fmt.Errorf("pillar up with %s: %w", itemName, err)
	}

	// SetManualJump only takes effect in PhysicsModeManual - the idle-
	// mode tick loop never reads manualInputs at all, so without this the
	// jump request is silently stored and never actually applied (found
	// live, 2026-11-28: position didn't move by even a millimeter).
	// Mirrors flight.go's own EnterManualMode/ExitManualMode bracketing
	// around its own manual jump sequence exactly.
	if err := a.EnterManualMode(); err != nil {
		return fmt.Errorf("pillar up with %s: entering manual control: %w", itemName, err)
	}
	defer func() { _ = a.ExitManualMode() }()

	if err := a.SetManualJump(true); err != nil {
		return fmt.Errorf("pillar up with %s: starting jump: %w", itemName, err)
	}
	// Release, not hold: a held jump re-triggers on every landing tick,
	// which would start a second, unwanted jump the instant this one
	// completes. Mirrors flight.go's own double-jump timing (150ms is a
	// release window comfortably inside a single jump's ~600ms round
	// trip, found working there for a different jump sequence).
	time.Sleep(150 * time.Millisecond)
	if err := a.SetManualJump(false); err != nil {
		return fmt.Errorf("pillar up with %s: releasing jump: %w", itemName, err)
	}

	risen := false
	deadline := time.Now().Add(pillarRiseTimeout)
	for time.Now().Before(deadline) {
		if p, _, _, ok := a.GetPosition(); ok && p.Y-startY >= pillarRiseThreshold {
			risen = true
			break
		}
		time.Sleep(pillarRisePollInterval)
	}
	if !risen {
		return fmt.Errorf("pillar up with %s: never rose clear of the original cell - jump may not have registered", itemName)
	}

	// Place into the cell just vacated (the original feet position),
	// clicking the top face of the original ground beneath it - same
	// support-face convention findSupportFace/supportFaceOrder already
	// use for "support below target".
	//
	// Calls UseItemOnBlock directly here instead of going through
	// placeAgainst (which re-confirms the equipped slot and retries on
	// its own schedule) - found live, 2026-11-28: by the time
	// placeAgainst's own equip-confirm round trip finished, the bot had
	// already fallen back down and was standing in the target cell
	// again, so the server correctly refused the placement every time.
	// itemName is already equipped from before the jump; the window
	// between "risen clear" and "fallen back" is real but short, so the
	// placement packet needs to go out immediately, not after another
	// round trip.
	support := models.V3{X: bx, Y: by - 1, Z: bz}
	target := models.V3{X: bx, Y: by, Z: bz}
	before := a.InventoryCount(itemName)
	if err := a.UseItemOnBlock(ctx, support.X, support.Y, support.Z, models.FaceUp, models.MainHand); err != nil {
		return fmt.Errorf("pillar up with %s: placing: %w", itemName, err)
	}
	if !a.waitForPlacement(ctx, target, want, itemName, before) {
		return fmt.Errorf("pillar up with %s: placed at (%v) but the block never appeared - the bot may have already fallen back onto the original ground before the placement registered", itemName, target)
	}

	// The block exists now, but the bot itself is typically still
	// airborne - found live, 2026-11-28: PillarUp returned the instant
	// placement was confirmed, which can be well before gravity finishes
	// pulling the bot back down onto the new floor (caught mid-fall at
	// Y+1.25, not yet settled at the expected Y+1). Wait for the bot's
	// own Y to actually settle near one block above where it started
	// before handing control back to the caller.
	settled := false
	settleDeadline := time.Now().Add(pillarSettleTimeout)
	for time.Now().Before(settleDeadline) {
		if p, _, _, ok := a.GetPosition(); ok && math.Abs(p.Y-(startY+1)) <= pillarSettleTolerance {
			settled = true
			break
		}
		time.Sleep(pillarRisePollInterval)
	}
	if !settled {
		return fmt.Errorf("pillar up with %s: placed the new floor but never settled onto it", itemName)
	}
	return nil
}
