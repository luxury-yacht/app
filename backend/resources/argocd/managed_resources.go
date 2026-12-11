package argocd

import (
	"context"
	"sort"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// FindObject finds the live object this cluster holds under group, kind,
// namespace and name, at whichever version the cluster serves it.
type FindObject func(group, kind, namespace, name string) (resourcemodel.ResourceRef, bool)

// EnrichManagedResources adds an Application's managed resources to its
// details; table rows never carry the list. A resource opens only when the
// destination Argo CD compared it against is the cluster that holds the
// Application, which this app reaches at apiServer, and find holds its object:
// objects in another destination are not in this cluster, and Argo CD also
// lists objects its manifests want that do not exist yet.
func (r *Resolver) EnrichManagedResources(ctx context.Context, object *unstructured.Unstructured, facts *Facts, find FindObject, apiServer string) {
	if facts == nil || facts.Application == nil {
		return
	}
	application := facts.Application
	entries, _, _ := unstructured.NestedSlice(object.Object, "status", "resources")
	if len(entries) == 0 {
		return // Nothing to link, so no need to read cluster registrations.
	}
	if !r.comparedLocally(ctx, object, apiServer) {
		find = nil // Without a finder every link stays display-only.
	}
	application.Resources = managedResources(r.clusterID, entries, find)
}

// comparedLocally reports whether application's resource list describes this
// cluster, which this app reaches at apiServer. Argo CD records the destination
// with the resources it compared; until it compares again, a changed
// spec.destination does not describe them.
func (r *Resolver) comparedLocally(ctx context.Context, application *unstructured.Unstructured, apiServer string) bool {
	recorded := read[Destination](application.Object, "status", "sync", "comparedTo", "destination")
	return recorded != nil && r.deploysLocally(ctx, controllerNamespace(application), *recorded, apiServer)
}

func managedResources(clusterID string, entries []any, find FindObject) []ManagedResource {
	resources := make([]ManagedResource, 0, len(entries))
	for _, raw := range entries {
		if entry, ok := raw.(map[string]any); ok {
			resources = append(resources, managedResource(clusterID, entry, find))
		}
	}
	// Problems first; Argo CD's own order within each level.
	sort.SliceStable(resources, func(i, j int) bool { return resources[i].attention() < resources[j].attention() })
	return resources
}

func managedResource(clusterID string, entry map[string]any, find FindObject) ManagedResource {
	hook := isTrue(crdfacts.Bool(entry, "hook"))
	resource := ManagedResource{
		Resource:      managedResourceLink(clusterID, entry, find),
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

// managedResourceLink opens the object an entry records when find holds it;
// otherwise it names the entry as Argo CD recorded it. Argo CD records no
// namespace for cluster-scoped kinds and the destination namespace for
// namespaced ones (controller/state.go), so the recorded namespace is exact.
func managedResourceLink(clusterID string, entry map[string]any, find FindObject) resourcemodel.ResourceLink {
	group, kind := crdfacts.Text(entry, "group"), crdfacts.Text(entry, "kind")
	namespace, name := crdfacts.Text(entry, "namespace"), crdfacts.Text(entry, "name")
	if find != nil && kind != "" && name != "" {
		if ref, found := find(group, kind, namespace, name); found {
			return resourcemodel.NewResourceLink(ref)
		}
	}
	return resourcemodel.NewDisplayResourceLink(clusterID, group, crdfacts.Text(entry, "version"), kind, "", namespace, name)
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
