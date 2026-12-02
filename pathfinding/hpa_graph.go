package pathfinding

import (
	"container/heap"
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/utils"
)

// AbstractNode represents a node in the abstract graph (an entrance point)
type AbstractNode struct {
	// Entrance is the entrance this node represents (nil for temporary nodes)
	Entrance *Entrance
	// Edges are the outgoing edges from this node
	Edges []*AbstractEdge
	// Temporary nodes are used for inserting start/goal positions
	IsTemporary bool
	// Position is used for temporary nodes
	TempPosition models.V3
}

// removeCluster drops nodes owned by this cluster, including incoming edges.
// Neighbors' independently built entrance nodes remain available for reconnection.
func (g *AbstractGraph) removeCluster(clusterID ClusterID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for entrance, node := range g.Nodes {
		if entrance.Cluster1 == clusterID {
			g.removeNode(node)
		}
	}
}

// KnownGraphSnapshot contains detached known-terrain graph data. No cached
// path or mutable entrance/node pointers escape into a request-local overlay.
type KnownGraphSnapshot struct {
	Nodes []KnownNodeSnapshot
}

type KnownNodeSnapshot struct {
	Position         models.V3
	OppositePosition models.V3
	Cluster1         ClusterID
	Cluster2         ClusterID
	Edges            []KnownEdgeSnapshot
}

// Refined is independent of terrain knowledge: every edge in this snapshot
// represents known terrain, including lazy edges without a cached detailed path.
type KnownEdgeSnapshot struct {
	To      int
	Cost    float64
	Refined bool
}

func (g *AbstractGraph) snapshot() KnownGraphSnapshot {
	g.mu.RLock()
	defer g.mu.RUnlock()
	snapshot := KnownGraphSnapshot{Nodes: make([]KnownNodeSnapshot, 0, len(g.Nodes))}
	indices := make(map[*AbstractNode]int, len(g.Nodes))
	for entrance, node := range g.Nodes {
		if node.IsTemporary {
			continue
		}
		indices[node] = len(snapshot.Nodes)
		snapshot.Nodes = append(snapshot.Nodes, KnownNodeSnapshot{
			Position: entrance.Pos1, OppositePosition: entrance.Pos2,
			Cluster1: entrance.Cluster1, Cluster2: entrance.Cluster2,
		})
	}
	for node, index := range indices {
		for _, edge := range node.Edges {
			if destination, exists := indices[edge.To]; exists {
				snapshot.Nodes[index].Edges = append(snapshot.Nodes[index].Edges, KnownEdgeSnapshot{
					To: destination, Cost: edge.Cost, Refined: edge.Path != nil,
				})
			}
		}
	}
	return snapshot
}

// String returns a string representation of the abstract node
func (n *AbstractNode) String() string {
	if n.IsTemporary {
		return fmt.Sprintf("TempNode(%.0f,%.0f,%.0f)", n.TempPosition.X, n.TempPosition.Y, n.TempPosition.Z)
	}
	if n.Entrance != nil {
		return fmt.Sprintf("Node[%s]", n.Entrance.String())
	}
	return "Node[nil]"
}

// GetPosition returns the position of this node
func (n *AbstractNode) GetPosition() models.V3 {
	if n.IsTemporary {
		return n.TempPosition
	}
	if n.Entrance != nil {
		return n.Entrance.Pos1
	}
	return models.V3{}
}

// AbstractEdge represents a connection between two abstract nodes
type AbstractEdge struct {
	// To is the destination node
	To *AbstractNode
	// Cost is the total movement cost of the path
	Cost float64
	// Path is the cached low-level path (may be nil for edges being built)
	Path *Path
}

// String returns a string representation of the abstract edge
func (e *AbstractEdge) String() string {
	return fmt.Sprintf("Edge[->%s cost=%.2f]", e.To.String(), e.Cost)
}

// AbstractGraph represents the high-level graph of cluster entrances
type AbstractGraph struct {
	// Nodes maps entrances to their abstract nodes
	Nodes map[*Entrance]*AbstractNode
	// ClusterSize is the size of each cluster dimension
	ClusterSize int
	// mu protects Nodes and all shared node edge slices and cached edge paths.
	// Callers must not mutate exported graph pointers without coordination.
	mu sync.RWMutex
	// logger defaults to slog.Default() here (NewAbstractGraph itself takes
	// no logger param to keep this type's zero-arg construction simple for
	// tests) - NewHPABuilder overwrites it with its own injected per-agent
	// logger immediately after construction, so production callers still
	// get proper attribution.
	logger *slog.Logger
}

// NewAbstractGraph creates a new abstract graph
func NewAbstractGraph(clusterSize int) *AbstractGraph {
	return &AbstractGraph{
		Nodes:       make(map[*Entrance]*AbstractNode),
		ClusterSize: clusterSize,
		logger:      utils.SafeLogger(nil),
	}
}

// GetOrCreateNode gets or creates an abstract node for an entrance
func (g *AbstractGraph) GetOrCreateNode(entrance *Entrance) *AbstractNode {
	// First try read lock for existing node
	g.mu.RLock()
	if node, exists := g.Nodes[entrance]; exists {
		g.mu.RUnlock()
		return node
	}
	g.mu.RUnlock()

	// Need to create - acquire write lock
	g.mu.Lock()
	defer g.mu.Unlock()

	// Double-check after acquiring write lock
	if node, exists := g.Nodes[entrance]; exists {
		return node
	}

	node := &AbstractNode{
		Entrance:    entrance,
		Edges:       make([]*AbstractEdge, 0),
		IsTemporary: false,
	}
	g.Nodes[entrance] = node
	return node
}

// AddEdge adds an edge from one entrance to another
func (g *AbstractGraph) AddEdge(from, to *Entrance, cost float64, path *Path) {
	fromNode := g.GetOrCreateNode(from)
	toNode := g.GetOrCreateNode(to)

	edge := &AbstractEdge{
		To:   toNode,
		Cost: cost,
		Path: path,
	}

	// Lock for edge addition (node's Edges slice)
	g.mu.Lock()
	fromNode.Edges = append(fromNode.Edges, edge)
	g.mu.Unlock()
}

// RemoveNode removes a node from the graph (used for temporary nodes)
func (g *AbstractGraph) RemoveNode(node *AbstractNode) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.removeNode(node)
}

func (g *AbstractGraph) removeNode(node *AbstractNode) {
	if node.Entrance != nil {
		delete(g.Nodes, node.Entrance)
	}

	// Remove edges pointing to this node
	for _, n := range g.Nodes {
		newEdges := make([]*AbstractEdge, 0)
		for _, edge := range n.Edges {
			if edge.To != node {
				newEdges = append(newEdges, edge)
			}
		}
		n.Edges = newEdges
	}
}

// Clear removes all nodes and edges from the graph
func (g *AbstractGraph) Clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Nodes = make(map[*Entrance]*AbstractNode)
}

// abstractSearchNode represents a node in the A* search on the abstract graph
type abstractSearchNode struct {
	node     *AbstractNode
	parent   *abstractSearchNode
	gCost    float64
	hCost    float64
	fCost    float64
	index    int
	fromEdge *AbstractEdge // The edge used to reach this node
}

// abstractNodeHeap implements heap.Interface for abstract A* search
type abstractNodeHeap []*abstractSearchNode

func (h abstractNodeHeap) Len() int           { return len(h) }
func (h abstractNodeHeap) Less(i, j int) bool { return h[i].fCost < h[j].fCost }
func (h abstractNodeHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *abstractNodeHeap) Push(x any) {
	n := len(*h)
	item := x.(*abstractSearchNode)
	item.index = n
	*h = append(*h, item)
}

func (h *abstractNodeHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	item.index = -1
	*h = old[0 : n-1]
	return item
}

// SearchAbstractGraph performs A* search on the abstract graph
func (g *AbstractGraph) SearchAbstractGraph(ctx context.Context, startNodes, goalNodes []*AbstractNode) []*AbstractEdge {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if len(startNodes) == 0 || len(goalNodes) == 0 {
		return nil
	}

	// Check context before starting
	if ctx.Err() != nil {
		return nil
	}

	// Create goal set for quick lookup
	goalSet := make(map[*AbstractNode]bool)
	for _, node := range goalNodes {
		goalSet[node] = true
	}

	// Initialize A* search
	openSet := &abstractNodeHeap{}
	heap.Init(openSet)

	closedSet := make(map[*AbstractNode]bool)
	gScores := make(map[*AbstractNode]float64)

	// Add all start nodes to open set
	for _, startNode := range startNodes {
		// Use first goal node for heuristic
		goalPos := goalNodes[0].GetPosition()
		startPos := startNode.GetPosition()

		searchNode := &abstractSearchNode{
			node:   startNode,
			parent: nil,
			gCost:  0,
			hCost:  abstractHeuristic(startPos, goalPos),
		}
		searchNode.fCost = searchNode.gCost + searchNode.hCost
		heap.Push(openSet, searchNode)
		gScores[startNode] = 0
	}

	nodesExpanded := 0

	// A* main loop
	for openSet.Len() > 0 {
		// Check context cancellation periodically (every 100 expansions to reduce overhead)
		if nodesExpanded%100 == 0 {
			select {
			case <-ctx.Done():
				utils.SafeLogger(g.logger).Debug("[HPA* Graph] abstract search cancelled", "nodesExpanded", nodesExpanded)
				return nil
			default:
			}
		}

		current := heap.Pop(openSet).(*abstractSearchNode)

		// Check if we reached any goal
		if goalSet[current.node] {
			// Reconstruct path (as list of edges)
			return reconstructAbstractPath(current)
		}

		closedSet[current.node] = true

		// Explore neighbors
		nodesExpanded++
		for _, edge := range current.node.Edges {
			neighbor := edge.To

			if closedSet[neighbor] {
				continue
			}

			tentativeGCost := current.gCost + edge.Cost

			existingGCost, exists := gScores[neighbor]
			if !exists || tentativeGCost < existingGCost {
				gScores[neighbor] = tentativeGCost

				goalPos := goalNodes[0].GetPosition()
				neighborPos := neighbor.GetPosition()

				searchNode := &abstractSearchNode{
					node:     neighbor,
					parent:   current,
					gCost:    tentativeGCost,
					hCost:    abstractHeuristic(neighborPos, goalPos),
					fromEdge: edge,
				}
				searchNode.fCost = searchNode.gCost + searchNode.hCost
				heap.Push(openSet, searchNode)
			}
		}
	}

	// No path found
	utils.SafeLogger(g.logger).Debug("[HPA* Graph] abstract search failed, no path found", "nodesExpanded", nodesExpanded)
	return nil
}

// reconstructAbstractPath reconstructs the path from the goal node
func reconstructAbstractPath(goalNode *abstractSearchNode) []*AbstractEdge {
	path := make([]*AbstractEdge, 0)
	current := goalNode

	for current.parent != nil {
		if current.fromEdge != nil {
			path = append(path, current.fromEdge)
		}
		current = current.parent
	}

	// Reverse to get start -> goal order
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}

	return path
}

// abstractHeuristic calculates the heuristic cost for abstract graph search
// Uses Euclidean distance as straight-line distance between cluster entrances
func abstractHeuristic(pos, goal models.V3) float64 {
	dx := goal.X - pos.X
	dy := goal.Y - pos.Y
	dz := goal.Z - pos.Z
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}
