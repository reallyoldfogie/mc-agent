package models

import (
	"context"
	"errors"
)

// PathFinder finds paths using A* algorithm.
type PathFinder interface {
	FindPath(ctx context.Context, start, goal V3, maxSteps int) (*Path, error)
	FindGroundBelow(x, z float64, startY float64, maxSearchDepth float64) float64
}

// ErrGoalUnreachable is wrapped into the error every A*-family PathFinder
// (plain A*, EPEA*, bidirectional A*) returns when its own upfront
// goalUnreachable check finds no walkable-or-mineable cell within the
// goal's radius at all - a structural fact about the goal right now, not
// a transient pathfinding hiccup (see each pathfinder's own "no walkable
// cell within goal radius ... likely inside a solid block or missing
// ground support" error text). A caller that gets this back knows retrying
// the exact same goal again will fail again, every time, until something
// about the goal itself changes - see rlenv's own use of it (rejecting a
// memory-sourced known mine target that structurally can never be
// arrived at, rather than waiting forever for an arrival that can't
// happen).
var ErrGoalUnreachable = errors.New("goal has no walkable-or-mineable cell within goal radius")
