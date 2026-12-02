package pathfinding

import (
	"container/heap"
	"context"
	"math"
	"sort"

	"github.com/reallyoldfogie/mc-agent/models"
)

func regionAt(position models.V3) models.AbstractRegion {
	return models.AbstractRegion{
		Chunk:      models.ChunkPos{X: int32(math.Floor(position.X)) >> 4, Z: int32(math.Floor(position.Z)) >> 4},
		HeightBand: int(math.Floor(position.Y / 32)), Knowledge: models.UnknownTerrain,
	}
}

func regionCenter(region models.AbstractRegion) models.V3 {
	return models.V3{X: float64(region.Chunk.X)*16 + 8, Y: float64(region.HeightBand)*32 + 16, Z: float64(region.Chunk.Z)*16 + 8}
}

type overlayKey struct {
	region models.AbstractRegion
	known  int // -1 for an unknown region; otherwise a known graph node index
}

type overlayNode struct {
	key            overlayKey
	parent         *overlayNode
	root           int
	cost, priority float64
}

type overlayHeap []*overlayNode

func (queue overlayHeap) Len() int { return len(queue) }
func (queue overlayHeap) Less(first, second int) bool {
	if queue[first].priority != queue[second].priority {
		return queue[first].priority < queue[second].priority
	}
	if queue[first].root != queue[second].root {
		return queue[first].root < queue[second].root
	}
	left, right := queue[first].key.region, queue[second].key.region
	if left.Chunk.X != right.Chunk.X {
		return left.Chunk.X < right.Chunk.X
	}
	if left.Chunk.Z != right.Chunk.Z {
		return left.Chunk.Z < right.Chunk.Z
	}
	return left.HeightBand < right.HeightBand
}
func (queue overlayHeap) Swap(first, second int) {
	queue[first], queue[second] = queue[second], queue[first]
}
func (queue *overlayHeap) Push(value any) { *queue = append(*queue, value.(*overlayNode)) }
func (queue *overlayHeap) Pop() any {
	last := len(*queue) - 1
	result := (*queue)[last]
	*queue = (*queue)[:last]
	return result
}

// regionUnknown is deliberately a query, not a cached loaded-column registry.
// An unknown region has no executable physical cell or claimed entrance.
func (planner *SegmentPlanner) regionUnknown(region models.AbstractRegion) bool {
	position := regionCenter(region)
	if !planner.inBounds(position) {
		return false
	}
	_, loaded := planner.world.GetBlockAt(position.X, position.Y, position.Z)
	return !loaded
}

func (planner *SegmentPlanner) routeFrontiers(ctx context.Context, frontiers []segmentFrontier, start, goal models.V3) (int, []models.AbstractRegion, int, bool) {
	// Read known graph state through a synchronized immutable snapshot.
	var known KnownGraphSnapshot
	if hierarchy, supported := planner.hierarchy.(interface {
		Snapshot(context.Context) (KnownGraphSnapshot, error)
	}); supported {
		snapshot, err := hierarchy.Snapshot(ctx)
		if err == nil {
			known = snapshot
		}
	}
	goalRegion := regionAt(goal)
	goalUnknown := planner.regionUnknown(goalRegion)
	// A loaded goal cannot be made reachable by relabelling its column
	// unknown. Attach only observed, independently validated approaches.
	goalPorts := planner.knownGoalPorts(ctx, start, goal)
	knownPorts := make(map[models.AbstractRegion][]int)
	knownGoals := make(map[int]bool)
	for index, entry := range known.Nodes {
		if entry.Position.DistanceTo(goal) <= planner.goalRadius {
			knownGoals[index] = true
		}
		for _, location := range planner.frontierAt(entry.Position) {
			region := regionAt(location)
			knownPorts[region] = append(knownPorts[region], index)
		}
	}
	queue := &overlayHeap{}
	scores := make(map[overlayKey]float64)
	push := func(key overlayKey, parent *overlayNode, root int, cost float64) {
		if previous, found := scores[key]; found && previous <= cost {
			return
		}
		scores[key] = cost
		position := regionCenter(key.region)
		if key.known >= 0 {
			position = known.Nodes[key.known].Position
		}
		heap.Push(queue, &overlayNode{key: key, parent: parent, root: root, cost: cost, priority: cost + position.DistanceTo(goal)})
	}
	for index, frontier := range frontiers {
		seen := make(map[models.AbstractRegion]bool)
		for _, location := range frontier.unknown {
			region := regionAt(location)
			if seen[region] || !planner.regionUnknown(region) {
				continue
			}
			seen[region] = true
			push(overlayKey{region: region, known: -1}, nil, index, frontier.end.gCost+frontier.end.pos.DistanceTo(regionCenter(region)))
		}
	}
	margin := int32(planner.settings.CorridorMargin * 2)
	startRegion := regionAt(start)
	minChunkX, maxChunkX := min(startRegion.Chunk.X, goalRegion.Chunk.X)-margin, max(startRegion.Chunk.X, goalRegion.Chunk.X)+margin
	minChunkZ, maxChunkZ := min(startRegion.Chunk.Z, goalRegion.Chunk.Z)-margin, max(startRegion.Chunk.Z, goalRegion.Chunk.Z)+margin
	expanded := 0
	for queue.Len() > 0 && expanded < planner.settings.AbstractExpansions {
		if ctx.Err() != nil {
			return -1, nil, expanded, false
		}
		current := heap.Pop(queue).(*overlayNode)
		if current.cost > scores[current.key] {
			continue
		}
		expanded++
		reached := current.key.known >= 0 && knownGoals[current.key.known]
		if current.key.known < 0 {
			_, port := goalPorts[current.key.region]
			reached = (goalUnknown && current.key.region == goalRegion) || port
		}
		if reached {
			corridor := make([]models.AbstractRegion, 0)
			for cursor := current; cursor != nil; cursor = cursor.parent {
				corridor = append(corridor, cursor.key.region)
			}
			for left, right := 0, len(corridor)-1; left < right; left, right = left+1, right-1 {
				corridor[left], corridor[right] = corridor[right], corridor[left]
			}
			if !goalUnknown {
				goalRegion.Knowledge = models.KnownTerrain
				corridor = append(corridor, goalRegion)
			}
			return current.root, corridor, expanded, false
		}
		if current.key.known >= 0 {
			entry := known.Nodes[current.key.known]
			for _, edge := range entry.Edges {
				target := known.Nodes[edge.To]
				region := regionAt(target.Position)
				region.Knowledge = models.KnownTerrain
				push(overlayKey{region: region, known: edge.To}, current, current.root, current.cost+edge.Cost)
			}
			for _, location := range planner.frontierAt(entry.Position) {
				region := regionAt(location)
				if planner.regionUnknown(region) {
					push(overlayKey{region: region, known: -1}, current, current.root, current.cost+entry.Position.DistanceTo(regionCenter(region)))
				}
			}
			continue
		}
		for _, index := range knownPorts[current.key.region] {
			entry := known.Nodes[index]
			region := regionAt(entry.Position)
			region.Knowledge = models.KnownTerrain
			push(overlayKey{region: region, known: index}, current, current.root, current.cost+regionCenter(current.key.region).DistanceTo(entry.Position))
		}
		for _, offset := range [][3]int{{1, 0, 0}, {-1, 0, 0}, {0, 0, 1}, {0, 0, -1}, {0, 1, 0}, {0, -1, 0}} {
			region := current.key.region
			region.Chunk.X += int32(offset[0])
			region.HeightBand += offset[1]
			region.Chunk.Z += int32(offset[2])
			if region.Chunk.X < minChunkX || region.Chunk.X > maxChunkX || region.Chunk.Z < minChunkZ || region.Chunk.Z > maxChunkZ || !planner.regionUnknown(region) {
				continue
			}
			cost := regionCenter(current.key.region).DistanceTo(regionCenter(region)) * (1 + planner.settings.UncertaintyPenalty)
			push(overlayKey{region: region, known: -1}, current, current.root, current.cost+cost)
		}
	}
	return -1, nil, expanded, queue.Len() > 0
}

// knownGoalPorts validates a small bounded set of loaded-side portals. This
// supports a known goal beyond an unknown gap without traversing known walls
// speculatively. Broader known topology is supplied by the cached HPA* graph.
func (planner *SegmentPlanner) knownGoalPorts(ctx context.Context, start, goal models.V3) map[models.AbstractRegion]float64 {
	ports := make(map[models.AbstractRegion]float64)
	if !planner.goalKnown(goal) {
		return ports
	}
	chunk := regionAt(goal).Chunk
	var candidates []models.V3
	gridX, gridZ := goal.X-math.Floor(goal.X), goal.Z-math.Floor(goal.Z)
	for offset := range 16 {
		candidates = append(candidates,
			models.V3{X: float64(chunk.X)*16 + gridX, Y: goal.Y, Z: float64(chunk.Z)*16 + float64(offset) + gridZ},
			models.V3{X: float64(chunk.X)*16 + 15 + gridX, Y: goal.Y, Z: float64(chunk.Z)*16 + float64(offset) + gridZ},
			models.V3{X: float64(chunk.X)*16 + float64(offset) + gridX, Y: goal.Y, Z: float64(chunk.Z)*16 + gridZ},
			models.V3{X: float64(chunk.X)*16 + float64(offset) + gridX, Y: goal.Y, Z: float64(chunk.Z)*16 + 15 + gridZ})
	}
	sort.SliceStable(candidates, func(first, second int) bool {
		return candidates[first].DistanceTo(start) < candidates[second].DistanceTo(start)
	})
	attempts := 0
	for _, candidate := range candidates {
		locations := planner.frontierAt(candidate)
		if len(locations) == 0 {
			continue
		}
		if ctx.Err() != nil || attempts >= 4 {
			break
		}
		attempts++
		validator := NewAStarPathFinderWithConfig(planner.world, planner.shapes, PathfinderConfig{GoalRadius: planner.goalRadius}, planner.logger)
		path, err := validator.FindPath(ctx, candidate, goal, 512)
		if err != nil || !PathTerrainLoaded(planner.world, path) {
			continue
		}
		for _, location := range locations {
			ports[regionAt(location)] = path.TotalCost
		}
	}
	return ports
}
