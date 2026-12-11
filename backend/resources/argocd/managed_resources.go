package argocd

import (
	"context"
	"sort"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ManagedResource is one object an Application records in status.resources,
// with Argo CD's own sync and health for it.
type ManagedResource struct {
	Resource           resourcemodel.ResourceLink `json:"resource"`
	Sync               string                     `json:"sync,omitempty"`
	SyncPresentation   string                     `json:"syncPresentation,omitempty"`
	Health             string                     `json:"health,omitempty"`
	HealthPresentation string                     `json:"healthPresentation,omitempty"`
	HealthMessage      string                     `json:"healthMessage,omitempty"`
	RequiresPruning    bool                       `json:"requiresPruning,omitempty"`
	Hook               bool                       `json:"hook,omitempty"`
}

// EnrichManagedResources adds an Application's managed resources to its
// details; table rows never carry the list. Links open only when the
// Application deploys to the cluster that holds it, which this app reaches at
// apiServer, because objects in any other destination are not in this cluster.
func (r *DestinationResolver) EnrichManagedResources(ctx context.Context, object *unstructured.Unstructured, facts *Facts, resolver common.ResourceResolver, apiServer string) {
	if facts == nil || facts.Application == nil {
		return
	}
	application := facts.Application
	// With the appTree source, Argo CD keeps per-resource health out of the
	// Application, so absent health means unknown, not healthy.
	application.ResourceHealthUnreported = crdfacts.Text(object.Object, "status", "resourceHealthSource") == "appTree"
	entries, _, _ := unstructured.NestedSlice(object.Object, "status", "resources")
	if len(entries) == 0 {
		return // Nothing to link, so no need to read cluster registrations.
	}
	if !r.deploysLocally(ctx, controllerNamespace(object), application.Spec.Destination, apiServer) {
		resolver = nil // Without a resolver every link stays display-only.
	}
	application.Resources = managedResources(ctx, r.clusterID, entries, &memoResolver{resolver: resolver})
}

func managedResources(ctx context.Context, clusterID string, entries []any, resolver common.ResourceResolver) []ManagedResource {
	resources := make([]ManagedResource, 0, len(entries))
	for _, raw := range entries {
		if entry, ok := raw.(map[string]any); ok {
			resources = append(resources, managedResource(ctx, clusterID, entry, resolver))
		}
	}
	// Problems first; Argo CD's own order within each level.
	sort.SliceStable(resources, func(i, j int) bool { return resources[i].attention() < resources[j].attention() })
	return resources
}

func managedResource(ctx context.Context, clusterID string, entry map[string]any, resolver common.ResourceResolver) ManagedResource {
	gvk := schema.GroupVersionKind{Group: crdfacts.Text(entry, "group"), Version: crdfacts.Text(entry, "version"), Kind: crdfacts.Text(entry, "kind")}
	identity := resourcemodel.ResolveResourceIdentity(ctx, resolver, gvk, crdfacts.Text(entry, "namespace"), crdfacts.Text(entry, "name"))
	hook := isTrue(crdfacts.Bool(entry, "hook"))
	resource := ManagedResource{
		Resource:      identity.Link(clusterID),
		Sync:          crdfacts.Text(entry, "status"),
		Health:        crdfacts.Text(entry, "health", "status"),
		HealthMessage: crdfacts.Text(entry, "health", "message"),
		// Argo CD flags every live hook for pruning because hooks are never in the
		// rendered manifests; that is bookkeeping, not cleanup waiting to happen.
		RequiresPruning: !hook && isTrue(crdfacts.Bool(entry, "requiresPruning")),
		Hook:            hook,
	}
	// Kinds without an Argo CD health check report no health; leave it empty
	// rather than presenting it as unknown.
	if resource.Sync != "" {
		resource.SyncPresentation = statusPresentation(resource.Sync)
	}
	if resource.Health != "" {
		resource.HealthPresentation = statusPresentation(resource.Health)
	}
	return resource
}

func isTrue(value *bool) bool { return value != nil && *value }

// presentationAttention orders presentations by how much they need attention;
// ready and absent come last.
var presentationAttention = map[string]int{"error": 0, "warning": 1, "progressing": 2, "unknown": 3}

func attentionOf(presentation string) int {
	if level, ok := presentationAttention[presentation]; ok {
		return level
	}
	return len(presentationAttention)
}

// attention is the more urgent of the resource's sync and health levels.
func (resource ManagedResource) attention() int {
	return min(attentionOf(resource.SyncPresentation), attentionOf(resource.HealthPresentation))
}

// memoResolver looks each kind up once per request, so many objects of a kind
// discovery does not serve cost one discovery miss.
type memoResolver struct {
	resolver common.ResourceResolver
	results  map[schema.GroupVersionKind]memoResult
}

type memoResult struct {
	resolved common.ResolvedResource
	ok       bool
}

func (m *memoResolver) ResolveResourceForGVK(ctx context.Context, gvk schema.GroupVersionKind) (common.ResolvedResource, bool, error) {
	if m.resolver == nil {
		return common.ResolvedResource{}, false, nil
	}
	if result, cached := m.results[gvk]; cached {
		return result.resolved, result.ok, nil
	}
	resolved, ok, err := m.resolver.ResolveResourceForGVK(ctx, gvk)
	// A failed lookup stays a miss for the rest of this request rather than
	// retrying discovery for every object of the kind.
	ok = ok && err == nil
	if m.results == nil {
		m.results = make(map[schema.GroupVersionKind]memoResult)
	}
	m.results[gvk] = memoResult{resolved: resolved, ok: ok}
	return resolved, ok, nil
}
