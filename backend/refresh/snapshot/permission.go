package snapshot

import (
	"context"
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
)

// RegisterPermissionDeniedDomain registers a domain that always returns a permission denied error.
func RegisterPermissionDeniedDomain(reg *domain.Registry, name string, resource string) error {
	if reg == nil {
		return nil
	}
	return reg.Register(refresh.DomainConfig{
		Name:             name,
		PermissionDenied: true,
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			return nil, errorstatus.NewPermissionDenied(name, resource)
		},
	})
}

// RegisterUnansweredDomain registers a domain whose permission check got no
// answer. Its reads ask to be repeated, because the user may well have access:
// permission revalidation replaces the generation once the cluster answers.
func RegisterUnansweredDomain(reg *domain.Registry, name string, reviewErr error) error {
	if reg == nil {
		return nil
	}
	return reg.Register(refresh.DomainConfig{
		Name: name,
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			return nil, errorstatus.ClusterNotReady(fmt.Errorf("the cluster has not answered the permission check for %s: %w", name, reviewErr))
		},
	})
}
