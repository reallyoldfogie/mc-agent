package movement

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reallyoldfogie/mc-agent/models"
)

// Regression tests for the dig hang found live 2026-12-29 (mc-rsi-trainer
// mine_buried step_timeouts) - see mineRunning's own doc comment.

// A second dig must not start while the first is still running, even after
// the step that started it was judged clear and the next step asks for one.
func TestMineRequestsNeverOverlap(t *testing.T) {
	executor, _ := newSegmentTestExecutor(t)
	release := make(chan struct{})
	var running, maxRunning atomic.Int32
	var mu sync.Mutex
	var dug []models.V3
	executor.SetMineCallback(func(ctx context.Context, p models.V3) error {
		n := running.Add(1)
		defer running.Add(-1)
		for {
			m := maxRunning.Load()
			if n <= m || maxRunning.CompareAndSwap(m, n) {
				break
			}
		}
		mu.Lock()
		dug = append(dug, p)
		first := len(dug) == 1
		mu.Unlock()
		if first {
			<-release // the leftover corner still being dug
		}
		return nil
	})
	corner := models.V3{X: 1, Y: 65, Z: 1}
	next := models.V3{X: 2, Y: 64, Z: 0}

	executor.triggerMineRequest([]models.V3{corner})
	require.Eventually(t, func() bool { return running.Load() == 1 }, time.Second, time.Millisecond)

	// The tick loop judged that step clear and moved on (the old code's
	// waitingForMine = false), then the next mine step asks to dig.
	executor.waitingForMine = false
	executor.triggerMineRequest([]models.V3{next})
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	assert.Equal(t, []models.V3{corner}, dug, "the next dig started while the first was still running")
	mu.Unlock()

	close(release)
	require.Eventually(t, func() bool { return !executor.mineRunning.Load() }, time.Second, time.Millisecond)
	executor.triggerMineRequest([]models.V3{next})
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(dug) == 2
	}, time.Second, time.Millisecond, "the next dig must start once the first has finished")
	assert.Equal(t, int32(1), maxRunning.Load())
}

// A dig that fails (the server dropped it, so the break was never
// confirmed) is retried while the step's target is still solid, instead of
// the step sitting idle for good.
func TestFailedMineIsRetried(t *testing.T) {
	executor, world := newSegmentTestExecutor(t)
	target := models.V3{X: 1, Y: 64, Z: 0}
	path := segmentTestPath(0.5, 1.5)
	path.Steps[0].Movement = models.MineThrough
	path.Steps[0].MineTargets = []models.V3{target}
	world.obstacles[[3]int{1, 64, 0}] = 1
	_, err := executor.BeginSegmentNavigation(context.Background(), path)
	require.NoError(t, err)

	var calls atomic.Int32
	executor.SetMineCallback(func(ctx context.Context, p models.V3) error {
		if calls.Add(1) == 1 {
			return errors.New("break never confirmed")
		}
		return nil
	})

	deadline := time.Now().Add(3 * time.Second)
	for calls.Load() < 2 && time.Now().Before(deadline) {
		executor.generateNavigationInputs()
		time.Sleep(10 * time.Millisecond)
	}
	assert.Equal(t, int32(2), calls.Load(), "a failed dig was never retried")
}

// The retry waits mineRetryDelay, so an immediately failing dig doesn't
// start a new goroutine every tick.
func TestFailedMineRetryIsDelayed(t *testing.T) {
	executor, _ := newSegmentTestExecutor(t)
	var calls atomic.Int32
	executor.SetMineCallback(func(context.Context, models.V3) error {
		calls.Add(1)
		return errors.New("refused")
	})
	target := []models.V3{{X: 1, Y: 64, Z: 0}}
	executor.triggerMineRequest(target)
	require.Eventually(t, func() bool { return !executor.mineRunning.Load() && calls.Load() == 1 }, time.Second, time.Millisecond)
	for i := 0; i < 20; i++ {
		executor.triggerMineRequest(target)
	}
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, int32(1), calls.Load(), "retried before mineRetryDelay")
}

// A dig cut off by the navigation's own cancellation is not a failure: the
// next navigation may dig straight away.
func TestCancelledMineIsNotDelayed(t *testing.T) {
	executor, _ := newSegmentTestExecutor(t)
	ctx, cancel := context.WithCancel(context.Background())
	executor.ctx = ctx
	executor.SetMineCallback(func(ctx context.Context, _ models.V3) error {
		<-ctx.Done()
		return ctx.Err()
	})
	executor.triggerMineRequest([]models.V3{{X: 1, Y: 64, Z: 0}})
	require.Eventually(t, executor.mineRunning.Load, time.Second, time.Millisecond)
	cancel()
	require.Eventually(t, func() bool { return !executor.mineRunning.Load() }, time.Second, time.Millisecond)
	assert.Zero(t, executor.mineRetryAt.Load())
}
