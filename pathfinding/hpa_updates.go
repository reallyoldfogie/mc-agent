package pathfinding

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/utils"
)

// WorldUpdateHandler coalesces world notifications. Callbacks only enqueue:
// they never wait for a search, scan terrain, or build a cluster. Pending work
// is flushed automatically before graph searches, builds, and snapshots.
type WorldUpdateHandler struct {
	builder        *HPABuilder
	logger         *slog.Logger
	batchMutex     sync.Mutex
	batchMode      bool
	lastBatchFlush time.Time
}

func NewWorldUpdateHandler(builder *HPABuilder) *WorldUpdateHandler {
	logger := utils.SafeLogger(nil)
	if builder != nil {
		logger = utils.SafeLogger(builder.logger)
	}
	return &WorldUpdateHandler{builder: builder, logger: logger, lastBatchFlush: time.Now()}
}

func (h *WorldUpdateHandler) EnableBatchMode() {
	h.batchMutex.Lock()
	defer h.batchMutex.Unlock()
	h.batchMode = true
}

func (h *WorldUpdateHandler) DisableBatchMode() {
	h.batchMutex.Lock()
	h.batchMode = false
	h.batchMutex.Unlock()
	h.FlushBatch()
}

func (h *WorldUpdateHandler) OnBlockChange(pos models.V3) {
	if h.builder == nil {
		return
	}
	h.builder.pendingMu.Lock()
	h.builder.pendingClusters[h.builder.clusterManager.GetClusterID(pos)] = true
	h.builder.pendingMu.Unlock()
}

func (h *WorldUpdateHandler) OnMultipleBlockChanges(positions []models.V3) {
	for _, pos := range positions {
		h.OnBlockChange(pos)
	}
}

// OnChunkChange handles both load and unload after the world update is applied.
// Chunk positions are column coordinates, not block or HPA cluster coordinates.
func (h *WorldUpdateHandler) OnChunkChange(pos models.ChunkPos) {
	if h.builder != nil {
		h.builder.InvalidateChunk(pos)
	}
}

// InvalidateChunk queues a chunk without enumerating or creating 3D clusters.
func (b *HPABuilder) InvalidateChunk(pos models.ChunkPos) {
	b.pendingMu.Lock()
	b.pendingChunks[pos] = true
	b.pendingMu.Unlock()
}

// FlushBatch preserves the legacy synchronous entrypoint. Context-aware callers
// should prefer FlushBatchWithContext.
func (h *WorldUpdateHandler) FlushBatch() {
	_ = h.FlushBatchWithContext(context.Background())
}

func (h *WorldUpdateHandler) FlushBatchWithContext(ctx context.Context) error {
	if h.builder == nil {
		return nil
	}
	if err := h.builder.FlushInvalidations(ctx); err != nil {
		return err
	}
	h.batchMutex.Lock()
	h.lastBatchFlush = time.Now()
	h.batchMutex.Unlock()
	return nil
}

func (b *HPABuilder) FlushInvalidations(ctx context.Context) error {
	ctx, cancel := boundedHPAContext(ctx)
	defer cancel()
	if err := b.acquire(ctx); err != nil {
		return err
	}
	defer b.release()
	b.flushInvalidations()
	return ctx.Err()
}

// flushInvalidations requires operation. Only existing clusters are invalidated:
// chunk columns span every existing vertical band, and neighboring faces can
// contain entrances/support/headroom affected by the update.
func (b *HPABuilder) flushInvalidations() {
	b.pendingMu.Lock()
	dirty := b.pendingClusters
	chunks := b.pendingChunks
	b.pendingClusters = make(map[ClusterID]bool)
	b.pendingChunks = make(map[models.ChunkPos]bool)
	b.pendingMu.Unlock()
	if len(dirty) == 0 && len(chunks) == 0 {
		return
	}

	existing := b.clusterManager.ExistingClusters()
	for _, cluster := range existing {
		for chunk := range chunks {
			minX, minZ := float64(chunk.X*16), float64(chunk.Z*16)
			if cluster.Bounds.MinX < minX+16 && cluster.Bounds.MaxX > minX &&
				cluster.Bounds.MinZ < minZ+16 && cluster.Bounds.MaxZ > minZ {
				dirty[cluster.ID] = true
				break
			}
		}
	}

	affected := make(map[ClusterID]bool, len(dirty)*7)
	for clusterID := range dirty {
		affected[clusterID] = true
		for _, direction := range []Direction{North, South, East, West, Up, Down} {
			affected[b.clusterManager.GetAdjacentClusterID(clusterID, direction)] = true
		}
	}
	for _, cluster := range existing {
		if affected[cluster.ID] {
			// removeCluster drops every node this cluster owns (Entrance.Cluster1
			// == cluster.ID) along with their edges, and also strips any
			// surviving node's edge that pointed at one of those removed nodes
			// (see AbstractGraph.removeNode). Since affected already includes
			// every dirty cluster's 6 neighbors, and an AbstractEdge only ever
			// connects a cluster's own entrances to each other or to a directly
			// adjacent cluster's, no edge.Path can survive this loop while still
			// crossing terrain the invalidation actually touched - a separate
			// graph-wide edge.Path sweep after this loop would only re-clear
			// caches on untouched clusters for no correctness benefit.
			b.abstractGraph.removeCluster(cluster.ID)
			cluster.Clear()
		} else {
			// Low-level refinement is not constrained to the cluster bounds.
			// Discard its detailed caches even outside the changed cluster.
			cluster.mu.Lock()
			cluster.InternalPaths = make(map[EntranceKey]*Path)
			cluster.mu.Unlock()
		}
	}
	b.movementValidator.ResetBlockCache()
}

// Snapshot flushes queued invalidations and returns only detached known graph
// data. It does not build new clusters or expose temporary search nodes.
func (b *HPABuilder) Snapshot(ctx context.Context) (KnownGraphSnapshot, error) {
	ctx, cancel := boundedHPAContext(ctx)
	defer cancel()
	if err := b.acquire(ctx); err != nil {
		return KnownGraphSnapshot{}, err
	}
	defer b.release()
	b.flushInvalidations()
	return b.abstractGraph.snapshot(), ctx.Err()
}

func (h *WorldUpdateHandler) GetStats() map[string]any {
	h.batchMutex.Lock()
	defer h.batchMutex.Unlock()
	pending := 0
	if h.builder != nil {
		h.builder.pendingMu.Lock()
		pending = len(h.builder.pendingClusters) + len(h.builder.pendingChunks)
		h.builder.pendingMu.Unlock()
	}
	return map[string]any{
		"batch_mode": h.batchMode, "pending_batch_size": pending,
		"time_since_flush": time.Since(h.lastBatchFlush).Seconds(),
	}
}

func (h *WorldUpdateHandler) RebuildDirtyCluster(clusterID ClusterID) {
	if h.builder != nil {
		h.builder.BuildCluster(clusterID)
	}
}

// ClearOldClusters is retained for compatibility; eviction is not implemented.
func (h *WorldUpdateHandler) ClearOldClusters(maxClusters int) {}

func (h *WorldUpdateHandler) Reset() {
	if h.builder != nil {
		h.builder.Reset()
	}
	h.EnableBatchMode()
}
