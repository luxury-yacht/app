package snapshot

import (
	"context"
	"fmt"
	"slices"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

var eventSources = []typedTableResourceSource{{Kind: "Event", Group: EventGVR.Group, Resource: EventGVR.Resource}}

// A grant in any partition admits the domain. A request for just one
// namespace must distinguish a denied or pending partition from no events.
func requireEventAccess(ctx context.Context, domain, namespace string) error {
	if namespace == "" {
		return nil
	}
	switch currentStoreAccess(ctx, domain, nil)(EventGVR, namespace) {
	case storeUnreadable:
		return errorstatus.NewPermissionDenied(domain, "core/events")
	case storePending:
		return errorstatus.ClusterNotReady(fmt.Errorf("events permission review in %s is pending", namespace))
	}
	return nil
}

// The permission belongs to the Event's namespace, even for an Event
// about a cluster-scoped object. Filter before sorting, paging and facets.
func readableEventRows[T EventSummary | ClusterEventEntry](ctx context.Context, domain string, rows []T) []T {
	visible := tableVisibility(ctx, domain, eventSources)
	return slices.DeleteFunc(rows, func(row T) bool {
		return !visible("Event", EventSummary(row).Ref.Namespace)
	})
}

func eventQueryIssues(ctx context.Context, domain string, query typedTableQuery) []ResourceQueryIssue {
	// A kind filter can select the involved object. Every kind needs Events.
	query.Request.Kinds = nil
	return typedTableQueryResourceIssues(ctx, domain, query, eventSources)
}
