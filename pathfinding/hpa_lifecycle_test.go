package pathfinding

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lifecycleWorld uses channels to pause a real cluster scan deterministically.
type lifecycleWorld struct {
	*testMockWorld
	once    sync.Once
	entered chan struct{}
	resume  chan struct{}
}

func (world *lifecycleWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	world.once.Do(func() {
		close(world.entered)
		<-world.resume
	})
	return world.testMockWorld.GetBlockAt(x, y, z)
}

func lifecycleFinder() *hpaPathFinder {
	world := newTestMockWorld()
	for x := -4; x <= 20; x++ {
		for z := -4; z <= 8; z++ {
			world.SetBlockAt(float64(x), 0, float64(z), 1)
		}
	}
	return NewHPAPathFinderWithAStar(world, newTestMockShapeManager(), 4, nil).(*hpaPathFinder)
}

func TestHPALifecycleBuildWaitCancellation(t *testing.T) {
	world := &lifecycleWorld{
		testMockWorld: newTestMockWorld(),
		entered:       make(chan struct{}), resume: make(chan struct{}),
	}
	builder := NewHPABuilder(world, newTestMockShapeManager(), nil, 4, nil)
	done := make(chan error, 1)
	go func() {
		_, err := builder.BuildClusterWithContext(context.Background(), ClusterID{})
		done <- err
	}()
	<-world.entered

	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() {
		_, err := builder.BuildClusterWithContext(ctx, ClusterID{})
		waiting <- err
	}()
	cancel()
	select {
	case err := <-waiting:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		require.FailNow(t, "cancelled build waiter did not return")
	}
	// The first build is still in its world query, independent of its waiter.
	select {
	case <-done:
		require.FailNow(t, "build unexpectedly finished before world scan resumed")
	default:
	}
	close(world.resume)
	require.NoError(t, <-done)
}

func TestHPALifecycleResetJoinsBuild(t *testing.T) {
	world := &lifecycleWorld{
		testMockWorld: newTestMockWorld(),
		entered:       make(chan struct{}), resume: make(chan struct{}),
	}
	builder := NewHPABuilder(world, newTestMockShapeManager(), nil, 4, nil)
	built := make(chan struct{})
	go func() {
		builder.BuildCluster(ClusterID{})
		close(built)
	}()
	<-world.entered
	resetStarted := make(chan struct{})
	resetDone := make(chan struct{})
	go func() {
		close(resetStarted)
		builder.Reset()
		close(resetDone)
	}()
	<-resetStarted
	close(world.resume)
	<-built
	<-resetDone
	require.Empty(t, builder.clusterManager.ExistingClusters())
	snapshot, err := builder.Snapshot(context.Background())
	require.NoError(t, err)
	require.Empty(t, snapshot.Nodes, "old build must not republish after Reset")
}

func TestHPALifecycleChunkChangeAllExistingBands(t *testing.T) {
	finder := lifecycleFinder()
	builder := finder.builder
	handler := NewWorldUpdateHandler(builder)
	ids := []ClusterID{
		{X: -1, Y: -2, Z: -1}, {X: -1, Y: 8, Z: -1},
		{X: 0, Y: 8, Z: -1},  // neighboring east boundary
		{X: 10, Y: 8, Z: 10}, // unrelated
	}
	// Use the production cluster size to cover a partial 2x2 chunk footprint.
	builder.clusterManager = NewClusterManager(32)
	for _, id := range ids {
		builder.clusterManager.GetCluster(id).SetDirty(false)
	}
	beforeCount := len(builder.clusterManager.ExistingClusters())
	require.NoError(t, builder.acquire(context.Background()))
	callbackDone := make(chan struct{})
	go func() {
		handler.OnChunkChange(models.ChunkPos{X: -1, Z: -1})
		close(callbackDone)
	}()
	select {
	case <-callbackDone:
	case <-time.After(time.Second):
		require.FailNow(t, "chunk callback waited for graph operation")
	}
	assert.False(t, builder.clusterManager.GetCluster(ids[0]).IsDirty(), "callback only enqueues")
	builder.release()
	require.NoError(t, handler.FlushBatchWithContext(context.Background()))
	for _, id := range ids[:3] {
		assert.True(t, builder.clusterManager.GetCluster(id).IsDirty(), "cluster %v", id)
	}
	assert.False(t, builder.clusterManager.GetCluster(ids[3]).IsDirty())
	assert.Len(t, builder.clusterManager.ExistingClusters(), beforeCount, "invalidation creates no clusters")
}

func TestHPALifecycleRemovesCachedEntrancesAfterBlockChange(t *testing.T) {
	finder := lifecycleFinder()
	builder := finder.builder
	cluster, err := builder.BuildClusterWithContext(context.Background(), ClusterID{})
	require.NoError(t, err)
	require.NotEmpty(t, cluster.GetEntrances())
	oldEntrances := cluster.GetEntrances()
	before, err := finder.Snapshot(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, before.Nodes)

	// Replace the complete ground plane by air so no entrances remain.
	world := finder.world.(*testMockWorld)
	for x := -4; x <= 20; x++ {
		for z := -4; z <= 8; z++ {
			world.SetBlockAt(float64(x), 0, float64(z), 0)
		}
	}
	handler := NewWorldUpdateHandler(builder)
	handler.EnableBatchMode()
	handler.OnBlockChange(models.V3{X: 1, Y: 0, Z: 1})
	after, err := finder.Snapshot(context.Background()) // quiet batch auto-flush
	require.NoError(t, err)
	require.Empty(t, after.Nodes)
	require.True(t, cluster.IsDirty())
	rebuilt, err := builder.BuildClusterWithContext(context.Background(), ClusterID{})
	require.NoError(t, err)
	require.Empty(t, rebuilt.GetEntrances(), "validator's old support cache must not survive")
	for _, entrance := range oldEntrances {
		assert.NotContains(t, builder.abstractGraph.Nodes, entrance)
	}
	assert.NotEmpty(t, before.Nodes, "old snapshot is detached from rebuilds")
}

func TestHPALifecycleSnapshotIsDetached(t *testing.T) {
	finder := lifecycleFinder()
	_, err := finder.builder.BuildClusterWithContext(context.Background(), ClusterID{})
	require.NoError(t, err)
	first, err := finder.Snapshot(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, first.Nodes)
	require.NotEmpty(t, first.Nodes[0].Edges)
	first.Nodes[0].Position.X = 999
	first.Nodes[0].Edges[0].Cost = 999
	second, err := finder.Snapshot(context.Background())
	require.NoError(t, err)
	for _, node := range second.Nodes {
		assert.NotEqual(t, float64(999), node.Position.X)
		for _, edge := range node.Edges {
			assert.NotEqual(t, float64(999), edge.Cost)
			assert.False(t, edge.Refined, "lazy known edges need not have cached paths")
		}
	}
}

func TestHPALifecycleConcurrentFindsUpdatesAndSnapshots(t *testing.T) {
	finder := lifecycleFinder()
	handler := NewWorldUpdateHandler(finder.builder)
	path, err := finder.FindPath(context.Background(), models.V3{X: 1, Y: 1, Z: 1}, models.V3{X: 13, Y: 1, Z: 1}, 3000)
	require.NoError(t, err)
	require.True(t, path.Found, "exercise actual graph-backed temporary nodes")
	var group sync.WaitGroup
	for worker := range 4 {
		group.Add(1)
		go func() {
			defer group.Done()
			for range 8 {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				switch worker {
				case 0, 1:
					// Multiple clusters force temporary-node insertion/refinement.
					_, _ = finder.FindPath(ctx, models.V3{X: 1, Y: 1, Z: 1}, models.V3{X: 13, Y: 1, Z: 1}, 3000)
				case 2:
					handler.OnBlockChange(models.V3{X: 4, Y: 0, Z: 1})
					handler.OnChunkChange(models.ChunkPos{X: 0, Z: 0})
					assert.NoError(t, handler.FlushBatchWithContext(ctx))
				case 3:
					_, err := finder.Snapshot(ctx)
					assert.NoError(t, err)
				}
				cancel()
			}
		}()
	}
	group.Wait()
	finder.builder.Reset()
	snapshot, err := finder.Snapshot(context.Background())
	require.NoError(t, err)
	require.Empty(t, snapshot.Nodes)
}

func TestHPALifecycleCancellationDuringBuildLeavesDirty(t *testing.T) {
	world := &lifecycleWorld{
		testMockWorld: newTestMockWorld(),
		entered:       make(chan struct{}), resume: make(chan struct{}),
	}
	builder := NewHPABuilder(world, newTestMockShapeManager(), nil, 4, nil)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := builder.BuildClusterWithContext(ctx, ClusterID{})
		result <- err
	}()
	<-world.entered
	cancel()
	close(world.resume)
	require.ErrorIs(t, <-result, context.Canceled)
	require.True(t, builder.clusterManager.GetCluster(ClusterID{}).IsDirty())
	snapshot, err := builder.Snapshot(context.Background())
	require.NoError(t, err)
	require.Empty(t, snapshot.Nodes)
}

type chunkLifecycleWorld struct {
	*testMockWorld
	unloaded atomic.Bool
}

func (world *chunkLifecycleWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	if world.unloaded.Load() {
		return 0, false
	}
	return world.testMockWorld.GetBlockAt(x, y, z)
}

func TestHPALifecycleUnloadReloadRevokesEntrances(t *testing.T) {
	base := lifecycleFinder()
	world := &chunkLifecycleWorld{testMockWorld: base.world.(*testMockWorld)}
	finder := NewHPAPathFinderWithAStar(world, newTestMockShapeManager(), 4, nil).(*hpaPathFinder)
	handler := NewWorldUpdateHandler(finder.builder)
	cluster, err := finder.builder.BuildClusterWithContext(context.Background(), ClusterID{})
	require.NoError(t, err)
	require.NotEmpty(t, cluster.GetEntrances())

	world.unloaded.Store(true)
	handler.OnChunkChange(models.ChunkPos{})
	after, err := finder.Snapshot(context.Background())
	require.NoError(t, err)
	require.Empty(t, after.Nodes)
	cluster, err = finder.builder.BuildClusterWithContext(context.Background(), ClusterID{})
	require.NoError(t, err)
	require.Empty(t, cluster.GetEntrances())

	world.unloaded.Store(false)
	handler.OnChunkChange(models.ChunkPos{})
	cluster, err = finder.builder.BuildClusterWithContext(context.Background(), ClusterID{})
	require.NoError(t, err)
	require.NotEmpty(t, cluster.GetEntrances(), "reload re-queries terrain, not old unloaded cache")
}
