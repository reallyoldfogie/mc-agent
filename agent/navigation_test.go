package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	navconfig "github.com/reallyoldfogie/mc-agent/navigation/config"
	"github.com/stretchr/testify/require"
)

type navigationWorld struct {
	models.World
	extended atomic.Bool
}

func TestNavigationSegmentBudgetDoesNotStartAnExtraSegment(t *testing.T) {
	bot, world, planner, executor := newNavigationTest(t, true)
	bot.cfg.Navigation.MaxSegments = 1
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- bot.navigateSegments(ctx, planner, models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 22, Y: 65, Z: 8})
	}()
	receiveNavigationPath(t, executor.starts)
	world.extended.Store(true)
	executor.advance()
	select {
	case err := <-result:
		require.ErrorIs(t, err, models.ErrNavigationBudget)
	case <-ctx.Done():
		t.Fatal("segment budget did not terminate navigation")
	}
	require.Empty(t, executor.starts)
	require.Empty(t, executor.queues)
}

func TestNavigationPreCancelledRequestCleansUp(t *testing.T) {
	bot, _, planner, _ := newNavigationTest(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := bot.navigateSegments(ctx, planner, models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 22, Y: 65, Z: 8})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, bot.navigationEvents)
	require.Nil(t, bot.navigationCancel)
	require.Nil(t, bot.navigationContext)
}

func TestNavigationMissingDataFailsBoundedly(t *testing.T) {
	bot, _, planner, executor := newNavigationTest(t, true)
	bot.cfg.Navigation.WaitSeconds = 0.05
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- bot.navigateSegments(ctx, planner, models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 22, Y: 65, Z: 8})
	}()
	receiveNavigationPath(t, executor.starts)
	executor.advance()
	select {
	case err := <-result:
		require.ErrorIs(t, err, models.ErrNavigationNoProgress)
	case <-ctx.Done():
		t.Fatal("missing chunk data did not respect its wait budget")
	}
}

func TestNavigationDisconnectCancelsOwnedRequest(t *testing.T) {
	bot, _, planner, executor := newNavigationTest(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- bot.navigateSegments(ctx, planner, models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 22, Y: 65, Z: 8})
	}()
	receiveNavigationPath(t, executor.starts)
	bot.onDisconnect("test disconnect")
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-ctx.Done():
		t.Fatal("disconnect left an active navigation request")
	}
}

func (world *navigationWorld) GetBlockAt(x, y, z float64) (uint32, bool) {
	return 0, x < 16 || world.extended.Load()
}

type navigationTestPlanner struct {
	world *navigationWorld
	calls chan models.V3
}

func navigationTestPath(start, goal models.V3) *models.Path {
	path := &models.Path{StartPos: start, GoalPos: goal, Found: true}
	for next := start.X + 1; next <= goal.X; next++ {
		path.Steps = append(path.Steps, models.PathStep{Position: models.V3{X: next, Y: goal.Y, Z: goal.Z}, Movement: models.Traverse, Cost: 1})
	}
	return path
}

func (planner *navigationTestPlanner) FindSegment(ctx context.Context, start, goal models.V3, budget int) (*models.PathSegment, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	select {
	case planner.calls <- start:
	default:
	}
	if planner.world.extended.Load() {
		return &models.PathSegment{Path: navigationTestPath(start, goal)}, nil
	}
	boundary := models.V3{X: 15, Y: goal.Y, Z: goal.Z}
	return &models.PathSegment{Path: navigationTestPath(start, boundary), Continuation: &models.PathContinuation{
		Goal: goal, Boundary: boundary, UnknownLocations: []models.V3{{X: 16, Y: goal.Y, Z: goal.Z}},
	}}, nil
}

type navigationTestExecutor struct {
	*fakeMoveExec
	mutex  sync.Mutex
	status models.SegmentExecution
	active *models.Path
	queued *models.Path
	starts chan *models.Path
	queues chan *models.Path
	owner  *agent
}

func (executor *navigationTestExecutor) BeginSegmentNavigation(ctx context.Context, path *models.Path) (models.SegmentExecution, error) {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()
	executor.status = models.SegmentExecution{ID: executor.status.ID + 1, Revision: 1, Endpoint: path.GoalPos}
	executor.active, executor.queued = path, nil
	executor.starts <- path
	return executor.status, nil
}
func (executor *navigationTestExecutor) QueuePathExtension(id, revision uint64, path *models.Path) error {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()
	if executor.status.ID != id || executor.status.Revision != revision || executor.status.Complete {
		return models.ErrNavigationStale
	}
	executor.queued = path
	executor.status.Queued = true
	executor.queues <- path
	return nil
}
func (executor *navigationTestExecutor) SegmentNavigationStatus(id uint64) models.SegmentExecution {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()
	if executor.status.ID != id {
		return models.SegmentExecution{Err: models.ErrNavigationStale}
	}
	return executor.status
}
func (executor *navigationTestExecutor) StopSegmentNavigation(id uint64) {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()
	if executor.status.ID == id {
		executor.status.Err = context.Canceled
		executor.queued = nil
	}
}
func (executor *navigationTestExecutor) advance() {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()
	endpoint := executor.active.GoalPos
	executor.owner.UpdatePosition(models.V3{X: endpoint.X + 0.5, Y: endpoint.Y, Z: endpoint.Z + 0.5}, 0, 0)
	if executor.queued != nil {
		executor.active, executor.queued = executor.queued, nil
		executor.status.Endpoint = executor.active.GoalPos
		executor.status.Revision++
		executor.status.Queued = false
	} else {
		executor.status.Complete = true
	}
}

func newNavigationTest(t *testing.T, proactive bool) (*agent, *navigationWorld, *navigationTestPlanner, *navigationTestExecutor) {
	t.Helper()
	created, err := New(models.AgentConfig{Address: "test", Navigation: navconfig.Settings{
		DisableProactive: !proactive, PollMilliseconds: 1, PlanningSeconds: 1, WaitSeconds: 2, TimeoutSeconds: 5,
	}})
	require.NoError(t, err)
	bot := created.(*agent)
	world := &navigationWorld{}
	planner := &navigationTestPlanner{world: world, calls: make(chan models.V3, 16)}
	executor := &navigationTestExecutor{fakeMoveExec: &fakeMoveExec{}, starts: make(chan *models.Path, 8), queues: make(chan *models.Path, 8), owner: bot}
	bot.worldMgr = world
	bot.moveExec = executor
	bot.UpdatePosition(models.V3{X: 8.5, Y: 65, Z: 8.5}, 0, 0)
	return bot, world, planner, executor
}

func receiveNavigationPath(t *testing.T, paths <-chan *models.Path) *models.Path {
	t.Helper()
	select {
	case path := <-paths:
		return path
	case <-time.After(3 * time.Second):
		t.Fatal("navigation did not publish path")
		return nil
	}
}

func TestNavigationQueuesExtensionBeforeEndpoint(t *testing.T) {
	bot, world, planner, executor := newNavigationTest(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	goal := models.V3{X: 22, Y: 65, Z: 8}
	go func() { result <- bot.navigateSegments(ctx, planner, models.V3{X: 8, Y: 65, Z: 8}, goal) }()
	first := receiveNavigationPath(t, executor.starts)
	require.Equal(t, float64(15), first.GoalPos.X)
	world.extended.Store(true)
	require.NoError(t, bot.HandleChunkLoad(models.ChunkPos{X: 1, Z: 0}))
	extension := receiveNavigationPath(t, executor.queues)
	require.Equal(t, first.GoalPos, extension.StartPos)
	require.Equal(t, goal, extension.GoalPos)
	position, _ := bot.GetPositionSimple()
	require.Less(t, position.X, first.GoalPos.X, "extension must be queued while committed prefix is moving")
	executor.advance()
	executor.advance()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("navigation did not complete")
	}
	bot.navigationMu.Lock()
	require.Nil(t, bot.navigationEvents)
	require.Nil(t, bot.navigationInterest)
	bot.navigationMu.Unlock()
}

func TestNavigationStoppedFallbackWhenProactiveDisabled(t *testing.T) {
	bot, world, planner, executor := newNavigationTest(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	goal := models.V3{X: 22, Y: 65, Z: 8}
	go func() { result <- bot.navigateSegments(ctx, planner, models.V3{X: 8, Y: 65, Z: 8}, goal) }()
	receiveNavigationPath(t, executor.starts)
	executor.advance()
	world.extended.Store(true)
	bot.notifyNavigationWorldChange(models.ChunkPos{X: 1, Z: 0})
	second := receiveNavigationPath(t, executor.starts)
	require.Equal(t, goal, second.GoalPos)
	executor.advance()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("late extension did not complete")
	}
}

func TestNavigationCancellationDuringFrontierWait(t *testing.T) {
	bot, _, planner, executor := newNavigationTest(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- bot.navigateSegments(ctx, planner, models.V3{X: 8, Y: 65, Z: 8}, models.V3{X: 22, Y: 65, Z: 8})
	}()
	receiveNavigationPath(t, executor.starts)
	executor.advance()
	cancel()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("frontier wait ignored cancellation")
	}
}

func TestNavigationNotificationsAreFilteredAndCoalesced(t *testing.T) {
	bot := &agent{navigationID: 7, navigationEvents: make(chan models.ChunkPos, 1)}
	segment := &models.PathSegment{Path: navigationTestPath(models.V3{}, models.V3{X: 1}), Continuation: &models.PathContinuation{
		UnknownLocations: []models.V3{{X: 16}},
	}}
	bot.setNavigationInterest(7, segment)
	bot.notifyNavigationWorldChange(models.ChunkPos{X: 99})
	require.Empty(t, bot.navigationEvents)
	for range 100 {
		bot.notifyNavigationWorldChange(models.ChunkPos{X: 1})
	}
	require.Len(t, bot.navigationEvents, 1)
	bot.setNavigationInterest(7, &models.PathSegment{Path: segment.Path})
	require.Empty(t, bot.navigationInterest)
}
