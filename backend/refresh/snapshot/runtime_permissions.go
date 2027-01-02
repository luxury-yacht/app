package snapshot

import (
	"context"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
)

// A page index can outlive the request that populated it. A grant or
// partition can change without advancing any of the underlying stores.
func tableAccessFingerprint(ctx context.Context, domain string) string {
	grants, _ := domainpermissions.AllowedResourcesFromContext(ctx, domain)
	states, _ := ctx.Value(resourceReadinessContextKey{}).(map[string]refresh.ResourceReadiness)
	return domainpermissions.AllowedResourcesFingerprint(grants) + " " + resourceReadinessFingerprint(states)
}

func runtimeResourceAllowed(ctx context.Context, domainName, group, resource string) bool {
	allowed, ok := domainpermissions.AllowedResourcesFromContext(ctx, domainName)
	if !ok {
		return true
	}
	return allowed.Allows(group, resource)
}
