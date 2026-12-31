package backend

import (
	"context"
	"errors"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/livequery"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
)

// ReadSnapshot uses the same generation and readiness path as HTTP readers.
// Callers must treat results as immutable because builds can be shared.
func (c *RefreshCoordinator) ReadSnapshot(ctx context.Context, name string, scope refresh.Scope) (*refresh.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateQueryScope(name, scope); err != nil {
		return nil, err
	}
	aggregates := c.refreshAggregates.Load()
	if aggregates == nil || aggregates.snapshot == nil {
		return nil, errorstatus.RefreshUnavailable(errors.New(refreshSubsystemUnavailableMessage))
	}
	return aggregates.snapshot.Build(livequery.WithReadTimeout(ctx, name), name, scope.String())
}

// WatchQuery delivers the first complete answer and every subsequent replacement.
func (e *HeadlessEngine) WatchQuery(ctx context.Context, name string, scope refresh.Scope) (*streammux.Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateQueryScope(name, scope); err != nil {
		return nil, err
	}
	aggregates := e.core.Refresh.refreshAggregates.Load()
	if aggregates == nil || aggregates.resources == nil {
		return nil, errorstatus.RefreshUnavailable(errors.New(refreshSubsystemUnavailableMessage))
	}
	return aggregates.resources.watchQuery(ctx, name, scope.String())
}

func validateQueryScope(name string, scope refresh.Scope) error {
	parsed, err := domain.ParseDomainScope(name, scope.String())
	if err != nil {
		return errorstatus.BadRequest(err)
	}
	// The catalog encodes only its query tail. Reject a mismatched selector
	// rather than silently broadening the caller's request to the whole cluster.
	if parsed.ClusterID != scope.ClusterID || parsed.Selector != scope.Selector || parsed.Query != scope.Query ||
		(scope.QueryMode != "" && parsed.QueryMode != scope.QueryMode) {
		return errorstatus.BadRequest(errors.New("scope does not match the domain's query contract"))
	}
	return nil
}
