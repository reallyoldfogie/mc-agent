package models

import (
	"context"
	"time"
)

// NavigationStatistics describes the latest navigation request, not world state.
type NavigationStatistics struct {
	PlanCalls        uint64
	ProactivePlans   uint64
	QueuedExtensions uint64
	Handoffs         uint64
	Segments         uint64
	BoundaryWaits    uint64
	PlanningTime     time.Duration
}

// TerrainKnowledge is independent of whether a detailed path has been cached.
type TerrainKnowledge uint8

const (
	KnownTerrain TerrainKnowledge = iota
	UnknownTerrain
)

// AbstractRegion is a geometric routing hypothesis, not a terrain snapshot.
type AbstractRegion struct {
	Chunk      ChunkPos
	HeightBand int
	Knowledge  TerrainKnowledge
}

// PathContinuation is metadata; none of its corridor entries are movements.
type PathContinuation struct {
	Goal             V3
	Boundary         V3
	UnknownLocations []V3
	Corridor         []AbstractRegion
	BudgetLimited    bool
}

// PathSegment contains only a validated executable prefix.
type PathSegment struct {
	Path         *Path
	Continuation *PathContinuation
}

// SegmentPathFinder is optional; FindPath continues to mean a complete path.
type SegmentPathFinder interface {
	FindSegment(ctx context.Context, start, goal V3, maxSteps int) (*PathSegment, error)
}

// SegmentExecution is an immutable snapshot of a streaming executor session.
// Revision changes when recovery or handoff replaces the committed segment.
type SegmentExecution struct {
	ID       uint64
	Revision uint64
	Endpoint V3
	Complete bool
	Queued   bool
	Err      error
}

// ContinuationExecutor queues at most one extension without replacing a
// moving path or signalling final request completion at an internal handoff.
type ContinuationExecutor interface {
	BeginSegmentNavigation(ctx context.Context, path *Path) (SegmentExecution, error)
	QueuePathExtension(id, revision uint64, path *Path) error
	SegmentNavigationStatus(id uint64) SegmentExecution
	StopSegmentNavigation(id uint64)
}

// NavigationError identifies bounded navigation failures without globals.
type NavigationError string

func (failure NavigationError) Error() string { return string(failure) }

const (
	ErrNavigationStale      NavigationError = "navigation request or segment was replaced"
	ErrNavigationUnloaded   NavigationError = "navigation movement requires unloaded terrain"
	ErrNavigationChanged    NavigationError = "navigation movement is no longer valid in observed terrain"
	ErrNavigationNoProgress NavigationError = "navigation made no progress at the frontier"
	ErrNavigationBudget     NavigationError = "navigation planning budget exhausted"
)
