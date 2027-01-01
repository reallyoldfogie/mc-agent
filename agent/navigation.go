package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
)

func (a *agent) NavigationStats() models.NavigationStatistics {
	a.navigationMu.Lock()
	defer a.navigationMu.Unlock()
	return a.navigationStats
}

func (a *agent) navigationEndpointReady(endpoint models.V3) bool {
	if a.worldMgr == nil || a.shapeMgr == nil {
		return true
	}
	for _, height := range []float64{0, 1} {
		state, loaded := a.worldMgr.GetBlockAt(endpoint.X, endpoint.Y+height, endpoint.Z)
		if !loaded || !a.shapeMgr.IsPassable(state) || a.shapeMgr.IsDangerous(state) {
			return false
		}
	}
	return true
}

func (a *agent) navigationRecoveryContext() (context.Context, context.CancelFunc) {
	a.navigationMu.Lock()
	ctx := a.navigationContext
	a.navigationMu.Unlock()
	if ctx == nil {
		a.lifecycleMu.RLock()
		ctx = a.ctx
		a.lifecycleMu.RUnlock()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, a.cfg.Navigation.PlanningTimeout())
}

func (a *agent) recordNavigation(request uint64, record func(*models.NavigationStatistics)) {
	a.navigationMu.Lock()
	defer a.navigationMu.Unlock()
	if request == a.navigationID {
		record(&a.navigationStats)
	}
}

func (a *agent) cancelNavigation() {
	a.navigationMu.Lock()
	if a.navigationCancel != nil {
		a.navigationCancel()
	}
	a.navigationMu.Unlock()
}

func (a *agent) notifyNavigationWorldChange(chunk models.ChunkPos) {
	a.navigationMu.Lock()
	defer a.navigationMu.Unlock()
	if !a.navigationInterest[chunk] {
		return
	}
	select {
	case a.navigationEvents <- chunk:
	default:
	}
}

func navigationChunk(position models.V3) models.ChunkPos {
	return models.ChunkPos{X: int32(math.Floor(position.X)) >> 4, Z: int32(math.Floor(position.Z)) >> 4}
}

func (a *agent) setNavigationInterest(request uint64, segments ...*models.PathSegment) {
	interest := make(map[models.ChunkPos]bool)
	monitor := false
	for _, segment := range segments {
		if segment != nil && segment.Continuation != nil {
			monitor = true
		}
	}
	if monitor {
		for _, segment := range segments {
			if segment == nil || segment.Path == nil {
				continue
			}
			for _, step := range segment.Path.Steps {
				interest[navigationChunk(step.Position)] = true
			}
			interest[navigationChunk(segment.Path.StartPos)] = true
			if segment.Continuation == nil {
				continue
			}
			for _, location := range segment.Continuation.UnknownLocations {
				interest[navigationChunk(location)] = true
			}
			for _, region := range segment.Continuation.Corridor {
				interest[region.Chunk] = true
			}
		}
	}
	a.navigationMu.Lock()
	if a.navigationID == request {
		a.navigationInterest = interest
	}
	a.navigationMu.Unlock()
}

func (a *agent) continuationFingerprint(continuation *models.PathContinuation) string {
	if continuation == nil || a.worldMgr == nil {
		return ""
	}
	var fingerprint strings.Builder
	for _, height := range []float64{-1, 0, 1} {
		boundary := continuation.Boundary
		state, loaded := a.worldMgr.GetBlockAt(boundary.X, boundary.Y+height, boundary.Z)
		fmt.Fprintf(&fingerprint, "boundary:%g:%t:%d;", height, loaded, state)
	}
	for _, location := range continuation.UnknownLocations {
		state, loaded := a.worldMgr.GetBlockAt(location.X, location.Y, location.Z)
		fmt.Fprintf(&fingerprint, "%g,%g,%g:%t:%d;", location.X, location.Y, location.Z, loaded, state)
	}
	for _, region := range continuation.Corridor {
		location := models.V3{X: float64(region.Chunk.X)*16 + 8, Y: float64(region.HeightBand)*32 + 16, Z: float64(region.Chunk.Z)*16 + 8}
		state, loaded := a.worldMgr.GetBlockAt(location.X, location.Y, location.Z)
		fmt.Fprintf(&fingerprint, "%d,%d,%d:%t:%d;", region.Chunk.X, region.HeightBand, region.Chunk.Z, loaded, state)
	}
	return fingerprint.String()
}

func (a *agent) navigationArrived(goal models.V3) bool {
	position, initialized := a.GetPositionSimple()
	if !initialized {
		return false
	}
	// MoveTo has always normalized its goals to block coordinates. Preserve
	// that convention while accounting for execution at horizontal centers.
	normalized := models.V3{X: math.Floor(position.X), Y: math.Floor(position.Y + 1e-6), Z: math.Floor(position.Z)}
	radius := a.cfg.PathfinderGoalRadius
	if radius <= 0 {
		radius = 0.5
	}
	return normalized.DistanceTo(goal) <= radius
}

func (a *agent) navigationStart() (models.V3, error) {
	position, initialized := a.GetPositionSimple()
	if !initialized {
		return models.V3{}, fmt.Errorf("navigation position unavailable")
	}
	return models.V3{X: math.Floor(position.X), Y: math.Floor(position.Y + 1e-6), Z: math.Floor(position.Z)}, nil
}

type navigationExtension struct {
	revision    uint64
	segment     *models.PathSegment
	err         error
	fingerprint string
}

func (a *agent) navigateSegments(parent context.Context, planner models.SegmentPathFinder, start, goal models.V3) error {
	settings := a.cfg.Navigation.Normalize()
	ctx, cancel := context.WithTimeout(parent, settings.Timeout())
	defer cancel()
	a.lifecycleMu.RLock()
	lifecycle := a.ctx
	a.lifecycleMu.RUnlock()
	if lifecycle != nil {
		stopLifecycle := context.AfterFunc(lifecycle, cancel)
		defer stopLifecycle()
	}
	a.navigationMu.Lock()
	if a.navigationCancel != nil {
		a.navigationCancel()
	}
	a.navigationID++
	request := a.navigationID
	a.navigationCancel = cancel
	a.navigationContext = ctx
	a.navigationStats = models.NavigationStatistics{Phase: "planning"}
	events := make(chan models.ChunkPos, 1)
	a.navigationEvents = events
	a.navigationMu.Unlock()
	// A replaced request must finish cleanup before a successor can start
	// execution; callbacks only cancel and never wait for this lock.
	a.navigationSerial.Lock()
	defer a.navigationSerial.Unlock()
	defer func() {
		a.navigationMu.Lock()
		if a.navigationID == request {
			a.navigationCancel = nil
			a.navigationContext = nil
			a.navigationEvents = nil
			a.navigationInterest = nil
		}
		a.navigationMu.Unlock()
	}()
	defer a.recordNavigation(request, func(stats *models.NavigationStatistics) { stats.Phase = "done" })
	if ctx.Err() != nil {
		return ctx.Err()
	}
	find := func(searchCtx context.Context, from models.V3) (segment *models.PathSegment, err error) {
		began := time.Now()
		defer func() {
			a.recordNavigation(request, func(stats *models.NavigationStatistics) {
				elapsed := time.Since(began)
				if stats.PlanCalls == 0 {
					stats.FirstPlanTime = elapsed
				}
				stats.PlanCalls++
				stats.PlanningTime += elapsed
				if err != nil {
					stats.PlanFailures++
					stats.LastPlanError = err.Error()
				}
			})
		}()
		bounded, finish := context.WithTimeout(searchCtx, settings.PlanningTimeout())
		defer finish()
		segment, err = planner.FindSegment(bounded, from, goal, settings.LowLevelExpansions)
		if err != nil {
			return nil, err
		}
		if segment == nil || segment.Path == nil || !segment.Path.Found {
			return nil, fmt.Errorf("segment planner returned no executable path")
		}
		if a.worldMgr != nil && !pathfinding.PathTerrainLoaded(a.worldMgr, segment.Path) {
			return nil, models.ErrNavigationUnloaded
		}
		if segment.Continuation != nil && a.IsMounted() {
			return nil, fmt.Errorf("unloaded-chunk continuation while mounted is unsupported")
		}
		return segment, nil
	}
	current, err := find(ctx, start)
	if err != nil {
		return err
	}
	if current.Continuation == nil {
		for _, step := range current.Path.Steps {
			if step.VehicleEntityID != 0 || step.Movement == models.MountVehicle || step.Movement == models.PlaceVehicle || step.Movement == models.DismountVehicle {
				if err := a.followPath(ctx, current.Path); err != nil {
					return err
				}
				if !a.navigationArrived(goal) {
					return fmt.Errorf("vehicle route ended before final arrival")
				}
				return nil
			}
		}
	}
	if executor, supported := a.moveExec.(models.ContinuationExecutor); supported {
		for range settings.UnchangedRetries {
			err = a.runContinuations(ctx, request, executor, current, goal, events, find)
			if !errors.Is(err, models.ErrNavigationUnloaded) && !errors.Is(err, models.ErrNavigationChanged) {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			position, positionErr := a.navigationStart()
			if positionErr != nil {
				return positionErr
			}
			current, err = find(ctx, position)
			if err != nil {
				return err
			}
		}
		return fmt.Errorf("repeated route dependency unloads: %w", models.ErrNavigationNoProgress)
	}
	// Complete-only injected executors retain a safe stopped fallback.
	for segmentIndex := range settings.MaxSegments {
		a.setNavigationInterest(request, current)
		if len(current.Path.Steps) > 0 {
			if err := a.followPath(ctx, current.Path); err != nil {
				return err
			}
		}
		if !a.navigationArrived(current.Path.GoalPos) {
			return fmt.Errorf("segment %d execution ended before its endpoint", segmentIndex)
		}
		if current.Continuation == nil {
			if !a.navigationArrived(goal) {
				return fmt.Errorf("navigation ended before final arrival")
			}
			return nil
		}
		if err := a.waitContinuationData(ctx, current.Continuation, events); err != nil {
			return err
		}
		position, err := a.navigationStart()
		if err != nil {
			return err
		}
		current, err = find(ctx, position)
		if err != nil {
			return err
		}
	}
	return models.ErrNavigationBudget
}

func (a *agent) waitContinuationData(ctx context.Context, continuation *models.PathContinuation, events <-chan models.ChunkPos) error {
	settings := a.cfg.Navigation.Normalize()
	initial := a.continuationFingerprint(continuation)
	timeout := time.NewTimer(settings.WaitTimeout())
	defer timeout.Stop()
	ticker := time.NewTicker(settings.PollInterval())
	defer ticker.Stop()
	for {
		if a.worldMgr != nil {
			for _, location := range continuation.UnknownLocations {
				if _, loaded := a.worldMgr.GetBlockAt(location.X, location.Y, location.Z); loaded {
					return nil
				}
			}
		}
		if a.continuationFingerprint(continuation) != initial {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return fmt.Errorf("frontier data did not arrive: %w", models.ErrNavigationNoProgress)
		case <-ticker.C:
		case <-events:
		}
	}
}

func (a *agent) runContinuations(ctx context.Context, request uint64, executor models.ContinuationExecutor, current *models.PathSegment, goal models.V3, events <-chan models.ChunkPos, find func(context.Context, models.V3) (*models.PathSegment, error)) error {
	settings := a.cfg.Navigation.Normalize()
	results := make(chan navigationExtension, 1)
	var workers sync.WaitGroup
	var workerCancel context.CancelFunc
	defer func() {
		if workerCancel != nil {
			workerCancel()
		}
		workers.Wait()
	}()
	var session models.SegmentExecution
	defer func() {
		if session.ID != 0 {
			executor.StopSegmentNavigation(session.ID)
		}
	}()
	var pending *models.PathSegment
	var ready *models.PathSegment
	inFlight := false
	attempted := ""
	lastState := attempted
	stagnant := 0
	segments := 0
	stoppedAt := time.Time{}
	ticker := time.NewTicker(settings.PollInterval())
	defer ticker.Stop()
	begin := func(segment *models.PathSegment) error {
		if len(segment.Path.Steps) == 0 {
			return nil
		}
		if segments >= settings.MaxSegments {
			return models.ErrNavigationBudget
		}
		if session.ID != 0 {
			executor.StopSegmentNavigation(session.ID)
		}
		snapshot, err := executor.BeginSegmentNavigation(ctx, segment.Path)
		if err != nil {
			return err
		}
		session = snapshot
		segments++
		a.recordNavigation(request, func(stats *models.NavigationStatistics) { stats.Segments++; stats.Phase = "executing" })
		stoppedAt = time.Time{}
		return nil
	}
	if err := begin(current); err != nil {
		return err
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if segments > settings.MaxSegments {
			return models.ErrNavigationBudget
		}
		a.setNavigationInterest(request, current, pending)
		status := session
		if session.ID != 0 {
			status = executor.SegmentNavigationStatus(session.ID)
			if status.Err != nil {
				if errors.Is(status.Err, models.ErrNavigationUnloaded) {
					executor.StopSegmentNavigation(session.ID)
					if workerCancel != nil {
						workerCancel()
					}
					return status.Err
				}
				return status.Err
			}
			if reporter, reports := executor.(models.SegmentProgressReporter); reports {
				if step, steps, known := reporter.SegmentNavigationProgress(session.ID); known {
					a.recordNavigation(request, func(stats *models.NavigationStatistics) { stats.SegmentStep, stats.SegmentSteps = step, steps })
				}
			}
			if status.Revision != session.Revision {
				if pending != nil && status.Endpoint == pending.Path.GoalPos {
					current, pending = pending, nil
					segments++
					a.recordNavigation(request, func(stats *models.NavigationStatistics) { stats.Segments++; stats.Handoffs++ })
					stoppedAt = time.Time{}
				} else {
					a.recordNavigation(request, func(stats *models.NavigationStatistics) { stats.Recoveries++ })
				}
				pending = nil
				ready = nil
				// Recovery invalidates any worker result tied to the old
				// revision, even when its endpoint stayed the same.
				if workerCancel != nil {
					workerCancel()
				}
				session = status
				attempted = ""
			}
		} else {
			status.Complete = true
		}
		if status.Complete {
			if !a.navigationArrived(current.Path.GoalPos) {
				return fmt.Errorf("executor completion before verified segment arrival")
			}
			if current.Continuation == nil {
				if !a.navigationArrived(goal) {
					return fmt.Errorf("executor completion before final arrival")
				}
				return nil
			}
			if segments >= settings.MaxSegments {
				return models.ErrNavigationBudget
			}
			if stoppedAt.IsZero() {
				stoppedAt = time.Now()
				attempted = ""
				a.recordNavigation(request, func(stats *models.NavigationStatistics) { stats.BoundaryWaits++; stats.Phase = "boundary_wait" })
			}
			if time.Since(stoppedAt) >= settings.WaitTimeout() {
				return fmt.Errorf("frontier wait expired: %w", models.ErrNavigationNoProgress)
			}
			if ready != nil {
				current, ready = ready, nil
				if err := begin(current); err != nil {
					return err
				}
				attempted = a.continuationFingerprint(current.Continuation)
				continue
			}
		}
		fingerprint := a.continuationFingerprint(current.Continuation)
		if fingerprint != lastState {
			lastState = fingerprint
			stagnant = 0
		}
		canPlan := current.Continuation != nil && segments < settings.MaxSegments && pending == nil && !inFlight && (status.Complete || !settings.DisableProactive)
		if canPlan && fingerprint != attempted && a.navigationEndpointReady(current.Path.GoalPos) {
			if !status.Complete {
				a.recordNavigation(request, func(stats *models.NavigationStatistics) { stats.ProactivePlans++ })
			}
			attempted = fingerprint
			inFlight = true
			workerCtx, stopWorker := context.WithCancel(ctx)
			workerCancel = stopWorker
			revision, endpoint := session.Revision, current.Path.GoalPos
			workers.Add(1)
			go func() {
				defer workers.Done()
				segment, err := find(workerCtx, endpoint)
				results <- navigationExtension{revision: revision, segment: segment, err: err, fingerprint: fingerprint}
			}()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		case <-events:
			// Availability is re-queried on the next pass; no per-packet
			// goroutine or search is started by the callback.
		case result := <-results:
			inFlight = false
			if result.revision != session.Revision {
				continue
			}
			if result.err != nil {
				if errors.Is(result.err, context.Canceled) && ctx.Err() == nil {
					attempted = ""
					continue
				}
				if errors.Is(result.err, models.ErrGoalUnreachable) {
					return result.err
				}
				stagnant++
				if stagnant >= settings.UnchangedRetries {
					return result.err
				}
				continue
			}
			if len(result.segment.Path.Steps) == 0 && result.segment.Continuation != nil {
				stagnant++
				if stagnant >= settings.UnchangedRetries {
					return models.ErrNavigationNoProgress
				}
				continue
			}
			latest := session
			if session.ID != 0 {
				latest = executor.SegmentNavigationStatus(session.ID)
			}
			if latest.Err != nil {
				continue
			}
			if latest.Revision != result.revision {
				continue
			}
			if latest.Complete || session.ID == 0 {
				ready = result.segment
				continue
			}
			if err := executor.QueuePathExtension(session.ID, result.revision, result.segment.Path); err != nil {
				if errors.Is(err, models.ErrNavigationStale) {
					ready = result.segment
					continue
				}
				return err
			}
			pending = result.segment
			a.recordNavigation(request, func(stats *models.NavigationStatistics) { stats.QueuedExtensions++ })
			a.log().Debug("navigation extension queued", "request", request, "revision", result.revision, "join", current.Path.GoalPos, "endpoint", pending.Path.GoalPos)
		}
	}
}
