package system

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sync/errgroup"
	"k8s.io/klog/v2"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
)

// StartRevalidation tells the generation owner when the permissions or Gateway API
// kinds this subsystem was built with no longer hold.
// The owner publishes replacement routing before retiring this subsystem. It reports
// false when it did nothing because the cluster was at other work.
func (s *Subsystem) StartRevalidation(ctx context.Context, onChanged func(context.Context) bool) {
	if s == nil || s.RuntimePerms == nil || s.PermissionGrants == nil || s.Manager == nil || onChanged == nil {
		return
	}
	interval := config.PermissionCacheTTL
	if interval <= 0 {
		return
	}
	go s.runRevalidation(ctx, interval, onChanged)
}

func (s *Subsystem) runRevalidation(ctx context.Context, interval time.Duration, onChanged func(context.Context) bool) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	// settled fires once the Gateway API kinds have stopped changing; until then an
	// install or removal is under way and a replacement would be out of date at once.
	var settled <-chan time.Time
	// owed is a replacement the owner could not make because the cluster was busy.
	owed := false

	for {
		replace := false
		select {
		case <-ctx.Done():
			return
		case <-s.gatewayKinds.changes:
			settled = time.After(config.GatewayKindsSettleDelay)
		case <-settled:
			settled = nil
			replace = owed || s.gatewayKinds.outdated()
		case <-ticker.C:
			replace = settled == nil && s.gatewayKinds.outdated() || s.permissionsChanged(ctx)
		}
		if !replace {
			continue
		}
		if owed = !onChanged(ctx); owed {
			settled = time.After(config.GatewayKindsSettleDelay)
		}
	}
}

// permissionsChanged compares access with the decisions used to build this generation.
func (s *Subsystem) permissionsChanged(ctx context.Context) bool {
	// One confirmed change warrants a replacement. A failed review tells us
	// nothing about that grant and must not stop the other reviews.
	changed := errors.New("permission changed")
	reviews, reviewCtx := errgroup.WithContext(ctx)
	reviews.SetLimit(permissions.ReviewConcurrency)
	for grant, original := range s.PermissionGrants.Snapshot() {
		if reviewCtx.Err() != nil {
			break
		}
		reviews.Go(func() error {
			decision, err := grant.Revalidate(reviewCtx, s.RuntimePerms)
			if err != nil || reviewCtx.Err() != nil || (original.Confirmed && decision.Allowed == original.Allowed) {
				return nil
			}
			group, resource, verb := grant.Identity()
			klog.V(1).Infof("Permission changed for %s/%s verb %s; requesting refresh replacement", group, resource, verb)
			return changed
		})
	}
	return errors.Is(reviews.Wait(), changed) && ctx.Err() == nil
}
