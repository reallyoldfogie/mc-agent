package movement

import (
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
)

// startRepathRecovery captures ownership before scheduling: a goroutine that
// starts after SetPath must not accidentally recover that newer command.
func (pe *PhysicsMovementExecutor) startRepathRecovery(currentPos, goalPos models.V3) {
	pe.pathMu.RLock()
	epoch := pe.pathEpoch
	pe.pathMu.RUnlock()
	go pe.recoverOwnedPath(currentPos, goalPos, epoch)
}

func (pe *PhysicsMovementExecutor) recoverOwnedPath(currentPos, goalPos models.V3, epoch uint64) {
	pe.navigationMu.Lock()
	pe.pathMu.Lock()
	if pe.pathEpoch != epoch || pe.isRecovering {
		pe.pathMu.Unlock()
		pe.navigationMu.Unlock()
		return
	}
	callback := pe.stuckRecovery
	if callback == nil {
		pe.lastProgressTime = time.Now()
		pe.recoveryAttempt = 0
		pe.pathMu.Unlock()
		pe.navigationMu.Unlock()
		return
	}
	pe.isRecovering = true
	stepDescription := "<none>"
	if pe.currentPath != nil && pe.currentStep < len(pe.currentPath.Steps) {
		stepDescription = pe.currentPath.Steps[pe.currentStep].Movement.String()
	}
	streaming := pe.segmentSession != nil && pe.segmentSession.status.Err == nil
	if streaming {
		session := pe.segmentSession
		goalPos = session.status.Endpoint
		session.status.Revision++
		session.status.Queued = false
		session.queued = nil
	}
	pe.pathMu.Unlock()
	pe.navigationMu.Unlock()

	// The callback has no context parameter in the legacy API. Ownership is
	// checked again afterwards, so cancellation never installs a late result.
	recovered := callback(currentPos, goalPos, stepDescription)

	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	pe.pathMu.Lock()
	defer pe.pathMu.Unlock()
	if pe.pathEpoch != epoch {
		return
	}
	pe.isRecovering = false
	if streaming && pe.segmentSession.ctx.Err() != nil {
		pe.invalidateSegmentLocked(pe.segmentSession.ctx.Err())
		pe.currentPath = nil
		pe.SetMode(PhysicsModeIdle)
		return
	}
	if recovered == nil || !recovered.Found {
		pe.lastProgressTime = time.Now()
		pe.recoveryAttempt = 0
		return
	}
	if streaming {
		recovered = cloneSegmentPath(recovered)
		// Recovery remains segment-local even if a callback forgets GoalPos.
		recovered.GoalPos = goalPos
		if err := pe.segmentPathAvailable(recovered); err != nil {
			pe.invalidateSegmentLocked(err)
			pe.currentPath = nil
			pe.SetMode(PhysicsModeIdle)
			return
		}
		pe.segmentSession.status.Revision++
		pe.segmentSession.status.Complete = false
	}
	pe.pathEpoch++
	pe.currentPath = recovered
	pe.currentStep = 0
	pos, _, _, _ := pe.physicsState.GetPosition()
	pe.resetSegmentProgressLocked(pos)
}
