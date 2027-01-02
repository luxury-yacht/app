package system

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sync/errgroup"
	"k8s.io/klog/v2"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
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
	// An unanswered admission has no cached decision to expire and may
	// have left a domain without its notifier. Retry only these grants
	// with backoff until the first regular pass takes over.
	pending := s.PermissionGrants.Unanswered()
	delay := config.PermissionCheckTimeout
	var retry <-chan time.Time
	if len(pending) > 0 {
		retry = time.After(delay)
	}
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
		case <-retry:
			replace = s.grantsChanged(ctx, pending)
			delay *= 2
			retry = time.After(delay)
		case <-ticker.C:
			pending, retry = nil, nil
			replace = settled == nil && s.gatewayKinds.outdated() || s.permissionsChanged(ctx)
		}
		if !replace {
			continue
		}
		pending, retry = nil, nil
		if owed = !onChanged(ctx); owed {
			settled = time.After(config.GatewayKindsSettleDelay)
		}
	}
}

// permissionsChanged compares access with the decisions used to build this generation.
func (s *Subsystem) permissionsChanged(ctx context.Context) bool {
	return s.grantsChanged(ctx, s.PermissionGrants.Snapshot())
}

func (s *Subsystem) grantsChanged(ctx context.Context, grants map[permissions.Grant]permissions.GrantDecision) bool {
	// One confirmed change warrants a replacement. An unanswered review
	// must not stop the other reviews.
	changed := errors.New("permission changed")
	reviews, reviewCtx := errgroup.WithContext(ctx)
	reviews.SetLimit(permissions.ReviewConcurrency)
	for grant, original := range grants {
		if reviewCtx.Err() != nil {
			break
		}
		reviews.Go(func() error {
			decision, err := grant.Revalidate(reviewCtx, s.RuntimePerms)
			if reviewCtx.Err() != nil || !grantChanged(original, decision, err) {
				return nil
			}
			group, resource, verb := grant.Identity()
			klog.V(1).Infof("Permission changed for %s/%s verb %s; requesting refresh replacement", group, resource, verb)
			return changed
		})
	}
	return errors.Is(reviews.Wait(), changed) && ctx.Err() == nil
}

func grantChanged(original permissions.GrantDecision, decision permissions.Decision, err error) bool {
	// A rejected review settles an unanswered admission, but cannot
	// establish that a previously confirmed permission has changed.
	if !original.Confirmed {
		return errorstatus.ClusterAnswered(err)
	}
	return err == nil && decision.Allowed != original.Allowed
}
