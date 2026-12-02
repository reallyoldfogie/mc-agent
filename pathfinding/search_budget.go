package pathfinding

import (
	"context"
	"sync/atomic"
)

type expansionBudgetKey struct{}
type expansionBudget struct{ remaining atomic.Int64 }

func withExpansionBudget(ctx context.Context, maximum int) context.Context {
	budget := &expansionBudget{}
	budget.remaining.Store(int64(maximum))
	return context.WithValue(ctx, expansionBudgetKey{}, budget)
}

func consumeExpansion(ctx context.Context) bool {
	budget, bounded := ctx.Value(expansionBudgetKey{}).(*expansionBudget)
	return !bounded || budget.remaining.Add(-1) >= 0
}
