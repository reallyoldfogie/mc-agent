package movement

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
)

type segmentSession struct {
	status      models.SegmentExecution
	queued      *models.Path
	ctx         context.Context
	cancel      context.CancelFunc
	stopContext func() bool
}

// BeginSegmentNavigation takes ownership of an immutable copy of path. Segment
// exhaustion is not final arrival; the caller must verify arrival and Stop.
func (pe *PhysicsMovementExecutor) BeginSegmentNavigation(ctx context.Context, path *models.Path) (models.SegmentExecution, error) {
	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	if err := ctx.Err(); err != nil {
		return models.SegmentExecution{}, err
	}
	if pe.isDead.Load() {
		return models.SegmentExecution{}, context.Canceled
	}
	if path == nil || !path.Found {
		return models.SegmentExecution{}, fmt.Errorf("segment path must be found")
	}
	owned := cloneSegmentPath(path)
	if err := pe.segmentPathAvailable(owned); err != nil {
		return models.SegmentExecution{}, err
	}
	if err := pe.setPathLocked(owned); err != nil {
		return models.SegmentExecution{}, err
	}
	pe.pathMu.Lock()
	pe.nextSessionID++
	sessionCtx, cancel := context.WithCancel(ctx)
	session := &segmentSession{
		status: models.SegmentExecution{ID: pe.nextSessionID, Revision: 1, Endpoint: owned.GoalPos, Complete: len(owned.Steps) == 0},
		ctx:    sessionCtx,
		cancel: cancel,
	}
	pe.segmentSession = session
	session.stopContext = context.AfterFunc(sessionCtx, func() {
		pe.stopSegmentNavigation(session.status.ID, sessionCtx.Err())
	})
	status := session.status
	pe.pathMu.Unlock()
	if status.Complete {
		pe.SetMode(PhysicsModeIdle)
	}
	return status, nil
}

// QueuePathExtension accepts one extension for exactly the committed revision.
// A late extension must use the coordinator's stopped fallback/new session.
func (pe *PhysicsMovementExecutor) QueuePathExtension(id, revision uint64, path *models.Path) error {
	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	pe.pathMu.Lock()
	defer pe.pathMu.Unlock()
	session := pe.segmentSession
	if session == nil || session.status.ID != id || session.status.Revision != revision ||
		session.status.Err != nil || session.status.Complete || session.queued != nil || session.ctx.Err() != nil || pe.isRecovering {
		return models.ErrNavigationStale
	}
	if path == nil || !path.Found || !sameSegmentCell(path.StartPos, session.status.Endpoint) {
		return fmt.Errorf("extension must join committed segment endpoint")
	}
	owned := cloneSegmentPath(path)
	if err := pe.segmentPathAvailable(owned); err != nil {
		return err
	}
	if !pathfinding.PathMovementsValid(pe.world, pe.shapeProvider, owned) {
		return models.ErrNavigationChanged
	}
	session.queued = owned
	session.status.Queued = true
	return nil
}

// SegmentNavigationStatus returns a value snapshot, never the mutable path.
func (pe *PhysicsMovementExecutor) SegmentNavigationStatus(id uint64) models.SegmentExecution {
	pe.pathMu.RLock()
	defer pe.pathMu.RUnlock()
	if pe.segmentSession == nil || pe.segmentSession.status.ID != id {
		return models.SegmentExecution{ID: id, Err: models.ErrNavigationStale}
	}
	return pe.segmentSession.status
}

// SegmentNavigationProgress reports the running segment's current step
// index and step count (models.SegmentProgressReporter).
func (pe *PhysicsMovementExecutor) SegmentNavigationProgress(id uint64) (step, steps int, ok bool) {
	pe.pathMu.RLock()
	defer pe.pathMu.RUnlock()
	if pe.segmentSession == nil || pe.segmentSession.status.ID != id || pe.currentPath == nil {
		return 0, 0, false
	}
	return pe.currentStep, len(pe.currentPath.Steps), true
}

func (pe *PhysicsMovementExecutor) StopSegmentNavigation(id uint64) {
	pe.stopSegmentNavigation(id, context.Canceled)
}

func (pe *PhysicsMovementExecutor) stopSegmentNavigation(id uint64, failure error) {
	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	pe.pathMu.RLock()
	owned := pe.segmentSession != nil && pe.segmentSession.status.ID == id && pe.segmentSession.status.Err == nil
	pe.pathMu.RUnlock()
	if owned {
		pe.clearPathLocked(failure)
	}
}

// invalidateSegmentLocked requires pathMu and navigationMu. Keep the last
// snapshot until another Begin so cancellation is observable, not success.
func (pe *PhysicsMovementExecutor) invalidateSegmentLocked(failure error) {
	if session := pe.segmentSession; session != nil && session.status.Err == nil {
		session.status.Err = failure
		session.status.Complete = false
		session.status.Queued = false
		session.status.Revision++
		session.queued = nil
		if session.stopContext != nil {
			session.stopContext()
		}
		session.cancel()
	}
}

func (pe *PhysicsMovementExecutor) streamingStoppedLocked() bool {
	pe.pathMu.RLock()
	session := pe.segmentSession
	// A SetPath command can leave an invalidated snapshot behind; it is no
	// longer a streaming path and must not be stopped by stale cleanup.
	active := session != nil && session.status.Err == nil
	recovering := pe.isRecovering
	var failure error
	if active {
		failure = session.ctx.Err()
	}
	pe.pathMu.RUnlock()
	if failure != nil {
		pe.clearPathLocked(failure)
		return true
	}
	// Recovery (startRepathRecovery/recoverOwnedPath) runs in its own
	// goroutine and owns currentPath/currentStep until it finishes, for a
	// legacy path exactly as much as for a streaming one - without this,
	// generateNavigationInputsLocked kept generating forward/jump inputs
	// toward the stale step on a legacy path for the whole recovery window.
	return recovering
}

// finishSegmentLocked switches before the caller can enter idle or signal any
// legacy waiter. navigationMu keeps queue publication and handoff atomic.
func (pe *PhysicsMovementExecutor) finishSegmentLocked() bool {
	pe.pathMu.Lock()
	defer pe.pathMu.Unlock()
	session := pe.segmentSession
	if session == nil || session.status.Err != nil {
		return false
	}
	if session.ctx.Err() != nil {
		pe.invalidateSegmentLocked(session.ctx.Err())
		return false
	}
	if session.queued == nil {
		session.status.Complete = true
		return false
	}
	extension := session.queued
	pos, _, _, _ := pe.physicsState.GetPosition()
	joinCompatible := sameSegmentCell(pos, session.status.Endpoint)
	if pe.currentPath != nil && len(pe.currentPath.Steps) > 0 {
		joinCompatible = joinCompatible || pathfinding.IsComplete(pos, pe.currentPath.Steps[len(pe.currentPath.Steps)-1])
	}
	if !joinCompatible || !pe.segmentJoinClear(pos) {
		pe.invalidateSegmentLocked(models.ErrNavigationStale)
		return false
	}
	if len(extension.Steps) > 0 {
		if err := pe.segmentStepAvailable(pos, extension.Steps[0]); err != nil {
			pe.invalidateSegmentLocked(err)
			return false
		}
	}
	if err := pe.segmentPathAvailable(extension); err != nil {
		pe.invalidateSegmentLocked(err)
		return false
	}
	if !pathfinding.PathMovementsValid(pe.world, pe.shapeProvider, extension) {
		pe.invalidateSegmentLocked(models.ErrNavigationChanged)
		return false
	}
	pe.currentPath = extension
	pe.currentStep = 0
	pe.pathEpoch++
	session.queued = nil
	session.status.Queued = false
	session.status.Complete = false
	session.status.Revision++
	session.status.Endpoint = extension.GoalPos
	pe.resetSegmentProgressLocked(pos)
	return true
}

func (pe *PhysicsMovementExecutor) resetSegmentProgressLocked(pos models.V3) {
	pe.stepStartTime = time.Now()
	pe.stepStartPos = pos
	pe.pathStartPos = pos
	pe.lastProgressPos = pos
	pe.lastProgressTime = pe.stepStartTime
	pe.recoveryAttempt = 0
	pe.repeatedRepathCount = 0
	pe.waitingForMine = false
	pe.mineStallTraceTick = 0
}

func (pe *PhysicsMovementExecutor) streamingStepAvailableLocked(from models.V3, step models.PathStep) bool {
	pe.pathMu.RLock()
	active := pe.segmentSession != nil && pe.segmentSession.status.Err == nil
	pe.pathMu.RUnlock()
	if !active {
		return true
	}
	if err := pe.segmentStepAvailable(from, step); err != nil {
		pe.clearPathLocked(err)
		return false
	}
	for _, height := range []float64{-1, 0, 1} {
		state, loaded := pe.world.GetBlockAt(step.Position.X, step.Position.Y+height, step.Position.Z)
		if !loaded || (pe.shapeProvider != nil && pe.shapeProvider.IsDangerous(state)) {
			pe.clearPathLocked(models.ErrNavigationChanged)
			return false
		}
	}
	return true
}

func (pe *PhysicsMovementExecutor) streamingRecoveryAvailableLocked(pos models.V3) bool {
	pe.pathMu.RLock()
	active := pe.segmentSession != nil && pe.segmentSession.status.Err == nil
	pe.pathMu.RUnlock()
	if !active {
		return true
	}
	// Sideways recovery can select either side; validate both footprints.
	for _, offset := range []models.V3{{X: -1, Z: -1}, {X: -1, Z: 1}, {X: 1, Z: -1}, {X: 1, Z: 1}} {
		if err := pe.segmentStepAvailable(pos, models.PathStep{Position: models.V3{X: pos.X + offset.X, Y: pos.Y, Z: pos.Z + offset.Z}}); err != nil {
			pe.clearPathLocked(err)
			return false
		}
	}
	return true
}

func cloneSegmentPath(path *models.Path) *models.Path {
	owned := *path
	// Streaming handoffs need a physically occupied endpoint, not merely a
	// corner approached from the preceding cell. Keep goal metadata on the
	// planner's grid, but aim ordinary ground/water steps at block centers.
	owned.StartPos.X = math.Floor(owned.StartPos.X) + 0.5
	owned.StartPos.Z = math.Floor(owned.StartPos.Z) + 0.5
	owned.Steps = append([]models.PathStep(nil), path.Steps...)
	for index := range owned.Steps {
		owned.Steps[index].MineTargets = append([]models.V3(nil), path.Steps[index].MineTargets...)
		switch owned.Steps[index].Movement {
		case models.Traverse, models.DiagonalTraverse, models.MineThrough,
			models.Sprint, models.Sneak, models.SneakThrough, models.SneakTraverse,
			models.AscendStairs, models.DescendStairs, models.Jump2,
			models.WadeWater, models.Swim, models.SwimUp, models.SwimDown,
			models.ExitWater, models.ExitClimb:
			owned.Steps[index].Position.X = math.Floor(owned.Steps[index].Position.X) + 0.5
			owned.Steps[index].Position.Z = math.Floor(owned.Steps[index].Position.Z) + 0.5
		}
	}
	return &owned
}

func sameSegmentCell(first, second models.V3) bool {
	return math.Floor(first.X) == math.Floor(second.X) && math.Floor(first.Y) == math.Floor(second.Y) && math.Floor(first.Z) == math.Floor(second.Z)
}

func (pe *PhysicsMovementExecutor) segmentPathAvailable(path *models.Path) error {
	from := path.StartPos
	if len(path.Steps) == 0 {
		return pe.segmentStepAvailable(from, models.PathStep{Position: path.GoalPos})
	}
	for _, step := range path.Steps {
		if isVehicleActionStep(step.Movement) || step.VehicleEntityID != 0 {
			return fmt.Errorf("streaming navigation requires on-foot movements")
		}
		// Paths use centered executor targets; StartPos can still be a grid cell.
		if err := pe.segmentStepAvailable(from, step); err != nil {
			return err
		}
		from = step.Position
	}
	return nil
}

// segmentStepAvailable checks a conservative swept prism including diagonal
// corners, support, body clearance, jump apex and explicit mining dependencies.
// It checks availability, not air: mining targets may still be solid.
func (pe *PhysicsMovementExecutor) segmentStepAvailable(from models.V3, step models.PathStep) error {
	if pe.world == nil {
		return models.ErrNavigationUnloaded
	}
	target := step.Position
	for _, coordinate := range []float64{from.X, from.Y, from.Z, target.X, target.Y, target.Z} {
		if math.IsNaN(coordinate) || math.IsInf(coordinate, 0) {
			return fmt.Errorf("non-finite segment coordinate")
		}
	}
	minX, maxX := math.Floor(math.Min(from.X, target.X)-models.PlayerWidth/2), math.Floor(math.Max(from.X, target.X)+models.PlayerWidth/2)
	minZ, maxZ := math.Floor(math.Min(from.Z, target.Z)-models.PlayerWidth/2), math.Floor(math.Max(from.Z, target.Z)+models.PlayerWidth/2)
	minY := math.Floor(math.Min(from.Y, target.Y) - 1)
	maxY := math.Floor(math.Max(from.Y, target.Y) + models.PlayerHeight)
	if isJumpStep(step.Movement) || step.Movement == pathfinding.ExitWater || step.Movement == pathfinding.ExitClimb {
		maxY += 2
	}
	// Reject malformed non-local steps rather than spend an unbounded tick
	// scanning a caller-provided path that cannot be an executable movement.
	if maxX-minX > 16 || maxZ-minZ > 16 || maxY-minY > 512 {
		return fmt.Errorf("segment movement exceeds local footprint")
	}
	for blockX := minX; blockX <= maxX; blockX++ {
		for blockZ := minZ; blockZ <= maxZ; blockZ++ {
			for blockY := minY; blockY <= maxY; blockY++ {
				if _, loaded := pe.world.GetBlockAt(blockX, blockY, blockZ); !loaded {
					return models.ErrNavigationUnloaded
				}
			}
		}
	}
	for _, target := range step.MineTargets {
		if _, loaded := pe.world.GetBlockAt(target.X, target.Y, target.Z); !loaded {
			return models.ErrNavigationUnloaded
		}
	}
	return nil
}

// segmentJoinClear checks actual collision geometry, retaining partial-height
// and fluid stances rather than requiring every block to be air.
func (pe *PhysicsMovementExecutor) segmentJoinClear(pos models.V3) bool {
	if pe.shapeProvider == nil {
		return false
	}
	halfWidth := models.PlayerWidth / 2
	for blockX := int(math.Floor(pos.X - halfWidth)); blockX <= int(math.Floor(pos.X+halfWidth)); blockX++ {
		for blockZ := int(math.Floor(pos.Z - halfWidth)); blockZ <= int(math.Floor(pos.Z+halfWidth)); blockZ++ {
			for blockY := int(math.Floor(pos.Y)); blockY <= int(math.Floor(pos.Y+models.PlayerHeight)); blockY++ {
				state, loaded := pe.world.GetBlockAt(float64(blockX), float64(blockY), float64(blockZ))
				if !loaded {
					return false
				}
				for _, box := range pe.shapeProvider.GetCollisionBoxes(state, blockX, blockY, blockZ) {
					if box.X.Max > pos.X-halfWidth && box.X.Min < pos.X+halfWidth &&
						box.Y.Max > pos.Y && box.Y.Min < pos.Y+models.PlayerHeight &&
						box.Z.Max > pos.Z-halfWidth && box.Z.Min < pos.Z+halfWidth {
						return false
					}
				}
			}
		}
	}
	return true
}
