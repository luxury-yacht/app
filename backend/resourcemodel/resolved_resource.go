package resourcemodel

import (
	"context"
	"strings"

	"github.com/luxury-yacht/app/backend/resources/common"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ResolvedResourceIdentity is a recorded GVK-plus-name reference checked
// against the cluster's discovered resources, such as a Helm manifest entry or
// an object an Argo CD Application manages.
type ResolvedResourceIdentity struct {
	Group     string
	Version   string
	Kind      string
	Resource  string
	Namespace string
	Name      string
	Scope     ResourceScope
	Openable  bool
}

// ResolveResourceIdentity resolves gvk through the cluster's discovered
// resources. A kind discovery does not serve stays unresolved, a namespaced
// kind needs a namespace to open, and a cluster-scoped kind drops it.
func ResolveResourceIdentity(ctx context.Context, resolver common.ResourceResolver, gvk schema.GroupVersionKind, namespace, name string) ResolvedResourceIdentity {
	identity := ResolvedResourceIdentity{
		Group:     strings.TrimSpace(gvk.Group),
		Version:   strings.TrimSpace(gvk.Version),
		Kind:      strings.TrimSpace(gvk.Kind),
		Namespace: strings.TrimSpace(namespace),
		Name:      strings.TrimSpace(name),
	}
	if !identity.named() || resolver == nil {
		return identity
	}
	if ctx == nil {
		ctx = context.Background()
	}
	resolved, ok, err := resolver.ResolveResourceForGVK(ctx, schema.GroupVersionKind{Group: identity.Group, Version: identity.Version, Kind: identity.Kind})
	if err != nil || !ok {
		return identity
	}
	identity.Group = resolved.Group
	identity.Version = resolved.Version
	identity.Kind = resolved.Kind
	identity.Resource = resolved.Resource
	if resolved.Namespaced {
		identity.Scope = ResourceScopeNamespaced
		identity.Openable = identity.Namespace != ""
		return identity
	}
	identity.Scope = ResourceScopeCluster
	identity.Namespace = ""
	identity.Openable = true
	return identity
}

// named reports whether the reference has the version, kind and name that any
// lookup needs; a missing version is never guessed.
func (identity ResolvedResourceIdentity) named() bool {
	return identity.Kind != "" && identity.Name != "" && identity.Version != ""
}

// Link is the identity as a ResourceLink: openable when resolved, display-only
// otherwise.
func (identity ResolvedResourceIdentity) Link(clusterID string) ResourceLink {
	if !identity.Openable {
		return displayResourceLink(clusterID, identity.Group, identity.Version, identity.Kind, identity.Resource, identity.Namespace, identity.Name)
	}
	if identity.Scope == ResourceScopeCluster {
		return ClusterResourceLink(clusterID, identity.Group, identity.Version, identity.Kind, identity.Resource, identity.Name, "")
	}
	return NewNamespacedResourceLink(ResourceRef{ClusterID: clusterID, Group: identity.Group, Version: identity.Version, Kind: identity.Kind, Resource: identity.Resource, Namespace: identity.Namespace, Name: identity.Name})
}
