package resourcemodel

import (
	"context"
	"strings"

	"github.com/luxury-yacht/app/backend/resources/common"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// HelmReleaseGVK is the app's synthetic identity for a Helm release. A release
// is not a Kubernetes API object; panels, actions, and maps address it by this
// identity plus its namespace and name.
var HelmReleaseGVK = schema.GroupVersionKind{Group: "helm.sh", Version: "v3", Kind: "HelmRelease"}

// IsHelmReleaseGVK reports whether gvk is the synthetic Helm release identity.
func IsHelmReleaseGVK(gvk schema.GroupVersionKind) bool {
	return strings.TrimSpace(gvk.Group) == HelmReleaseGVK.Group &&
		strings.TrimSpace(gvk.Version) == HelmReleaseGVK.Version &&
		strings.EqualFold(strings.TrimSpace(gvk.Kind), HelmReleaseGVK.Kind)
}

// HelmReleaseStatusPresentation presents a Helm release status (Helm's
// info.status, which Flux also records in a HelmRelease's history).
func HelmReleaseStatusPresentation(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "deployed", "superseded":
		return "ready"
	case "pending-install", "pending-upgrade", "pending-rollback":
		return "progressing"
	case "failed", "uninstalled", "uninstalling":
		return "error"
	default:
		return "unknown"
	}
}

type HelmManifestResource struct {
	APIVersion        string
	Kind              string
	Namespace         string
	Name              string
	NamespaceExplicit bool
}

func BuildHelmManifestResourceLinkWithNamespaceSourceAndResolver(ctx context.Context, resolver common.ResourceResolver, clusterID string, resource HelmManifestResource) ResourceLink {
	return ResolveHelmManifestResourceIdentityWithResolver(ctx, resolver, resource.APIVersion, resource.Kind, resource.Namespace, resource.Name, resource.NamespaceExplicit).Link(clusterID)
}

func ResolveHelmManifestResourceIdentityWithResolver(ctx context.Context, resolver common.ResourceResolver, apiVersion, kind, namespace, name string, namespaceExplicit bool) ResolvedResourceIdentity {
	group, version := SplitAPIVersion(strings.TrimSpace(apiVersion))
	identity := ResolveResourceIdentity(ctx, resolver, schema.GroupVersionKind{Group: group, Version: version, Kind: kind}, namespace, name)
	// A manifest that writes its namespace stays openable when discovery does
	// not serve the kind.
	if identity.Scope == "" && namespaceExplicit && identity.Namespace != "" && identity.named() {
		identity.Scope = ResourceScopeNamespaced
		identity.Openable = true
	}
	return identity
}
