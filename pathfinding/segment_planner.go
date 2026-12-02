package pathfinding

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	navconfig "github.com/reallyoldfogie/mc-agent/navigation/config"
	"github.com/reallyoldfogie/mc-agent/utils"
)

// SegmentPlanner preserves complete-route APIs and adds explicit continuations.
type SegmentPlanner struct {
	base       models.PathFinder
	hierarchy  models.PathFinder
	world      models.World
	shapes     models.BlockShapeManager
	settings   navconfig.Settings
	goalRadius float64
	logger     *slog.Logger
}

// PathMovementsValid rechecks declared movements against current terrain,
// independently of their cached planning result. Cleared mining moves may
// become ordinary movements to the same cell, but newly blocked routes fail.
func PathMovementsValid(world models.World, shapes models.BlockShapeManager, path *models.Path) bool {
	if !PathTerrainLoaded(world, path) || shapes == nil {
		return false
	}
	validator := NewMovementValidator(world, shapes, nil)
	validator.ResetBlockCache()
	previous := path.StartPos
	previous.X, previous.Z = math.Floor(previous.X), math.Floor(previous.Z)
	for _, step := range path.Steps {
		target := step.Position
		target.X, target.Z = math.Floor(target.X), math.Floor(target.Z)
		matched := false
		for _, possible := range validator.GetPossibleMoves(previous, target, nil) {
			if possible.Position.DistanceTo(target) < 1e-6 {
				// A route may not acquire a new mining requirement after
				// planning; those blocks are absent from MineTargets.
				if len(possible.MineTargets) > 0 {
					covered := true
					for _, needed := range possible.MineTargets {
						listed := false
						for _, planned := range step.MineTargets {
							if needed == planned {
								listed = true
								break
							}
						}
						if !listed {
							covered = false
							break
						}
					}
					if !covered {
						continue
					}
				}
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
		previous = target
	}
	return true
}

func NewSegmentPlanner(base, hierarchy models.PathFinder, world models.World, shapes models.BlockShapeManager, settings navconfig.Settings, goalRadius float64, logger *slog.Logger) *SegmentPlanner {
	return &SegmentPlanner{base: base, hierarchy: hierarchy, world: world, shapes: shapes, settings: settings.Normalize(), goalRadius: normalizeGoalRadius(goalRadius), logger: utils.SafeLogger(logger)}
}

func (planner *SegmentPlanner) FindPath(ctx context.Context, start, goal models.V3, maxSteps int) (*models.Path, error) {
	return planner.base.FindPath(ctx, start, goal, maxSteps)
}

func (planner *SegmentPlanner) FindGroundBelow(x, z, startY, depth float64) float64 {
	return planner.base.FindGroundBelow(x, z, startY, depth)
}

// StepTerrainLoaded checks the swept block footprint, including jump headroom,
// support and mining targets. It never interprets missing data as air.
func StepTerrainLoaded(world models.World, from models.V3, step models.PathStep) bool {
	if world == nil {
		return false
	}
	to := step.Position
	if !finitePosition(from) || !finitePosition(to) || from.DistanceTo(to) > 8 {
		return false
	}
	minX, maxX := int(math.Floor(math.Min(from.X, to.X))), int(math.Floor(math.Max(from.X, to.X)))
	minZ, maxZ := int(math.Floor(math.Min(from.Z, to.Z))), int(math.Floor(math.Max(from.Z, to.Z)))
	minY, maxY := int(math.Floor(math.Min(from.Y, to.Y)))-1, int(math.Ceil(math.Max(from.Y, to.Y)))+2
	for blockX := minX; blockX <= maxX; blockX++ {
		for blockZ := minZ; blockZ <= maxZ; blockZ++ {
			for blockY := minY; blockY <= maxY; blockY++ {
				if _, loaded := world.GetBlockAt(float64(blockX), float64(blockY), float64(blockZ)); !loaded {
					return false
				}
			}
		}
	}
	for _, target := range step.MineTargets {
		if _, loaded := world.GetBlockAt(target.X, target.Y, target.Z); !loaded {
			return false
		}
	}
	return true
}

func finitePosition(position models.V3) bool {
	return !math.IsNaN(position.X) && !math.IsNaN(position.Y) && !math.IsNaN(position.Z) &&
		!math.IsInf(position.X, 0) && !math.IsInf(position.Y, 0) && !math.IsInf(position.Z, 0)
}

func PathTerrainLoaded(world models.World, path *models.Path) bool {
	if path == nil || !path.Found {
		return false
	}
	previous := path.StartPos
	for _, step := range path.Steps {
		if !StepTerrainLoaded(world, previous, step) {
			return false
		}
		previous = step.Position
	}
	return true
}

type segmentFrontier struct {
	end     *node
	unknown []models.V3
}

// cachedSegmentWorld shares only this search's block memoization. It does not
// survive into another planning attempt or execution-time validation.
type cachedSegmentWorld struct {
	models.World
	validator *MovementValidator
}

func (world cachedSegmentWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	return world.validator.getBlock(x, y, z)
}

func (world cachedSegmentWorld) GetBlockStatus(x, y, z int) (uint32, bool) {
	return world.GetBlockAt(float64(x), float64(y), float64(z))
}

func (planner *SegmentPlanner) safePause(position models.V3) bool {
	feet, feetLoaded := planner.world.GetBlockAt(position.X, position.Y, position.Z)
	head, headLoaded := planner.world.GetBlockAt(position.X, position.Y+1, position.Z)
	below, belowLoaded := planner.world.GetBlockAt(position.X, position.Y-1, position.Z)
	if !feetLoaded || !headLoaded || !belowLoaded || planner.shapes.IsDangerous(feet) || planner.shapes.IsDangerous(head) || planner.shapes.IsDangerous(below) {
		return false
	}
	if !planner.shapes.IsPassable(head) {
		return false
	}
	// A stopped swimmer can sink. Wait only in supported shallow water,
	// never at an unsupported surface stance that can become submerged.
	if planner.shapes.IsWater(feet) {
		return !planner.shapes.IsWater(head) && !planner.shapes.IsPassable(below)
	}
	return planner.shapes.IsPassable(feet) && !planner.shapes.IsPassable(below)
}

func (planner *SegmentPlanner) frontierAt(position models.V3) []models.V3 {
	if !planner.safePause(position) {
		return nil
	}
	own := regionAt(position)
	var unknown []models.V3
	for _, offset := range []models.V3{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
		neighbor := position.Add(offset)
		if regionAt(neighbor).Chunk == own.Chunk {
			continue
		}
		for _, deltaY := range []float64{-1, 0, 1} {
			location := neighbor.Add(models.V3{Y: deltaY})
			if _, loaded := planner.world.GetBlockAt(location.X, location.Y, location.Z); !loaded {
				unknown = append(unknown, location)
			}
		}
	}
	return unknown
}

func (planner *SegmentPlanner) goalKnown(goal models.V3) bool {
	radius := int(math.Ceil(planner.goalRadius))
	for deltaX := -radius; deltaX <= radius; deltaX++ {
		for deltaY := -radius; deltaY <= radius; deltaY++ {
			for deltaZ := -radius; deltaZ <= radius; deltaZ++ {
				position := goal.Add(models.V3{X: float64(deltaX), Y: float64(deltaY), Z: float64(deltaZ)})
				if position.DistanceTo(goal) > planner.goalRadius {
					continue
				}
				for _, height := range []float64{-1, 0, 1} {
					if _, loaded := planner.world.GetBlockAt(position.X, position.Y+height, position.Z); !loaded {
						return false
					}
				}
			}
		}
	}
	return true
}

// FindSegment refines only observed terrain. Unknown suffixes remain metadata.
func (planner *SegmentPlanner) FindSegment(parent context.Context, start, goal models.V3, maxSteps int) (*models.PathSegment, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if planner.base == nil || planner.world == nil || planner.shapes == nil || !finitePosition(start) || !finitePosition(goal) {
		return nil, fmt.Errorf("segment planner requires a world, shapes, pathfinder and finite positions")
	}
	ctx, cancel := context.WithTimeout(parent, planner.settings.PlanningTimeout())
	defer cancel()
	ctx = withExpansionBudget(ctx, minPositive(maxSteps, planner.settings.LowLevelExpansions))
	began := time.Now()
	goal = snapGoalToReachableGrid(start, goal)
	if start.DistanceTo(goal) <= planner.goalRadius {
		return &models.PathSegment{Path: &models.Path{Found: true, StartPos: start, GoalPos: goal}}, nil
	}
	if planner.goalKnown(goal) {
		if goalUnreachable(planner.world, planner.shapes, planner.goalRadius, goal) {
			return nil, fmt.Errorf("known destination: %w", models.ErrGoalUnreachable)
		}
		// Reserve time for frontier discovery if the known goal is separated
		// from the start by unknown columns.
		exactCtx, exactCancel := context.WithTimeout(ctx, planner.settings.PlanningTimeout()/3)
		path, err := planner.base.FindPath(exactCtx, start, goal, minPositive(maxSteps, planner.settings.LowLevelExpansions/2))
		exactCancel()
		if err == nil && PathTerrainLoaded(planner.world, path) {
			return &models.PathSegment{Path: path}, nil
		}
		if errors.Is(err, models.ErrGoalUnreachable) {
			return nil, err
		}
		if parent.Err() != nil {
			return nil, parent.Err()
		}
	}
	discoveryCtx, discoveryCancel := context.WithTimeout(ctx, planner.settings.PlanningTimeout()*2/3)
	frontiers, complete, expanded, limited, err := planner.discoverFrontiers(discoveryCtx, start, goal, minPositive(maxSteps, planner.settings.LowLevelExpansions/2))
	discoveryCancel()
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if complete != nil {
		return &models.PathSegment{Path: complete}, nil
	}
	if len(frontiers) == 0 {
		return nil, fmt.Errorf("no reachable loaded frontier (expanded %d, limited=%t)", expanded, limited)
	}
	chosen, corridor, abstractExpanded, overlayLimited := planner.routeFrontiers(ctx, frontiers, start, goal)
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if chosen < 0 {
		return nil, fmt.Errorf("no abstract corridor from reachable frontiers: %w", models.ErrNavigationBudget)
	}
	frontier := frontiers[chosen]
	path := (&aStarPathFinder{}).reconstructPath(frontier.end, start, frontier.end.pos)
	// Reuse HPA* for the selected observed approach, not for fabricating an
	// entrance into an unknown column. Discovery is the bounded fallback.
	if planner.hierarchy != nil && len(path.Steps) > 0 {
		approachCtx, approachCancel := context.WithTimeout(ctx, time.Until(deadlineOf(ctx))/3)
		refined, refineErr := planner.hierarchy.FindPath(approachCtx, start, frontier.end.pos, minPositive(maxSteps, planner.settings.LowLevelExpansions/2))
		approachCancel()
		if refineErr == nil && PathTerrainLoaded(planner.world, refined) {
			path = refined
		}
	}
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !PathTerrainLoaded(planner.world, path) || !planner.safePause(path.GoalPos) {
		return nil, models.ErrNavigationUnloaded
	}
	path.SearchTime = float64(time.Since(began).Microseconds()) / 1000
	planner.logger.Debug("streaming route planned", "endpoint", path.GoalPos, "goal", goal, "steps", len(path.Steps), "known_expansions", expanded, "abstract_expansions", abstractExpanded, "duration", time.Since(began))
	return &models.PathSegment{Path: path, Continuation: &models.PathContinuation{Goal: goal, Boundary: path.GoalPos, UnknownLocations: frontier.unknown, Corridor: corridor, BudgetLimited: limited || overlayLimited}}, nil
}

func deadlineOf(ctx context.Context) time.Time { deadline, _ := ctx.Deadline(); return deadline }
func minPositive(value, limit int) int {
	if value <= 0 || value > limit {
		return limit
	}
	return value
}

func (planner *SegmentPlanner) discoverFrontiers(ctx context.Context, start, goal models.V3, budget int) ([]segmentFrontier, *models.Path, int, bool, error) {
	validator := NewMovementValidator(planner.world, planner.shapes, planner.logger)
	validator.ResetBlockCache()
	search := *planner
	search.world = cachedSegmentWorld{World: planner.world, validator: validator}
	open := &nodeHeap{}
	root := &node{pos: start, hCost: heuristic(start, goal), fCost: heuristic(start, goal)}
	heap.Push(open, root)
	closed := make(map[models.V3]bool)
	scores := map[models.V3]float64{start: 0}
	frontiers := make([]segmentFrontier, 0)
	expanded, firstFrontier := 0, -1
	margin := float64(planner.settings.CorridorMargin * 32)
	for open.Len() > 0 && expanded < budget {
		if err := ctx.Err(); err != nil {
			if len(frontiers) > 0 {
				return frontiers, nil, expanded, true, nil
			}
			return nil, nil, expanded, false, err
		}
		current := heap.Pop(open).(*node)
		if closed[current.pos] || current.gCost > scores[current.pos] {
			continue
		}
		closed[current.pos] = true
		expanded++
		if !consumeExpansion(ctx) {
			break
		}
		if current.pos.DistanceTo(goal) <= planner.goalRadius {
			return frontiers, (&aStarPathFinder{}).reconstructPath(current, start, goal), expanded, false, nil
		}
		if unknown := search.frontierAt(current.pos); len(unknown) > 0 {
			frontiers = append(frontiers, segmentFrontier{end: current, unknown: unknown})
			if firstFrontier < 0 {
				firstFrontier = expanded
			}
		}
		// Once a useful boundary is found, reserve budget for coarse routing
		// and detailed attachment rather than exhaust every loaded cave.
		if firstFrontier >= 0 && expanded-firstFrontier >= 32 {
			break
		}
		for _, step := range validator.GetPossibleMoves(current.pos, goal, nil) {
			neighbor := step.Position
			if closed[neighbor] || !search.inBounds(neighbor) || !StepTerrainLoaded(search.world, current.pos, step) {
				continue
			}
			if neighbor.X < math.Min(start.X, goal.X)-margin || neighbor.X > math.Max(start.X, goal.X)+margin ||
				neighbor.Z < math.Min(start.Z, goal.Z)-margin || neighbor.Z > math.Max(start.Z, goal.Z)+margin {
				continue
			}
			cost := current.gCost + step.Cost
			if knownCost, found := scores[neighbor]; found && cost >= knownCost {
				continue
			}
			scores[neighbor] = cost
			estimate := heuristic(neighbor, goal)
			heap.Push(open, &node{pos: neighbor, parent: current, movement: step.Movement, mineTargets: step.MineTargets, gCost: cost, hCost: estimate, fCost: cost + estimate})
		}
	}
	return frontiers, nil, expanded, open.Len() > 0, nil
}

func (planner *SegmentPlanner) inBounds(position models.V3) bool {
	minY, maxY := planner.world.GetHeightBounds()
	if maxY > minY && (position.Y < float64(minY)+1 || position.Y+1 > float64(maxY)) {
		return false
	}
	if border, present := planner.world.GetWorldBorder(); present {
		diameter := border.NewDiameter
		if border.OldDiameter > 0 {
			diameter = math.Min(diameter, border.OldDiameter)
		}
		if diameter > 0 && (math.Abs(position.X-border.CenterX)+0.3 >= diameter/2 || math.Abs(position.Z-border.CenterZ)+0.3 >= diameter/2) {
			return false
		}
	}
	return true
}
