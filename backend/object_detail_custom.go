package backend

import (
	"context"
	"fmt"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"github.com/luxury-yacht/app/backend/resources/customresource"
	"k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// Custom enrichments use the discovered GVR and the live GET authorization on
// every request. They do not enter the feed-invalidated built-in detail cache.
func (p *objectDetailProvider) fetchDiscoveredResourceDetails(ctx context.Context, resolved resolvedObjectDetailContext, gvk schema.GroupVersionKind, namespace, name string) (snapshot.ObjectDetail, error) {
	if !resolved.scoped {
		return snapshot.ObjectDetail{}, fmt.Errorf("cluster scope is required")
	}
	gvr, namespaced, err := resolveObjectYAMLGVR(ctx, resolved.deps, gvk, objectYAMLResolverStrict)
	if err != nil {
		return snapshot.ObjectDetail{}, err
	}
	if namespaced != (namespace != "") {
		return snapshot.ObjectDetail{}, fmt.Errorf("resource namespace does not match discovered scope")
	}
	if resolved.deps.DynamicClient == nil {
		return snapshot.ObjectDetail{}, fmt.Errorf("dynamic client not initialized")
	}
	resource := resolved.deps.DynamicClient.Resource(gvr)
	var client dynamic.ResourceInterface = resource
	scope := resourcemodel.ResourceScopeCluster
	if namespaced {
		client = resource.Namespace(namespace)
		scope = resourcemodel.ResourceScopeNamespaced
	}
	since := p.gateway.responseCacheGeneration()
	object, err := client.Get(ctx, name, v1.GetOptions{})
	if err != nil {
		return snapshot.ObjectDetail{}, err
	}
	// Snapshot ETags read header metadata after details. Publish both from this
	// live object so a prior header cache entry cannot conceal a changed spec.
	p.gateway.responseCacheStore(resolved.selectionKey, objectHeaderMetadataCacheKey(gvk, namespace, name), objectHeaderMetadata(object), since)
	descriptor := customresource.NewDescriptor(gvr.Group, gvr.Version, gvr.Resource, gvk.Kind, gvr.Resource+"."+gvr.Group)
	clusterID := snapshot.ClusterMetaFromContext(ctx).ClusterID
	details := customresource.BuildDetails(clusterID, object, descriptor, scope)
	argo := argocd.NewResolver(clusterID, resolved.deps.DynamicClient)
	argo.EnrichFacts(ctx, object, details.ArgoCD)
	apiServer := ""
	if resolved.deps.RestConfig != nil {
		apiServer = resolved.deps.RestConfig.Host
	}
	argo.EnrichManagedResources(ctx, object, details.ArgoCD, resolved.deps.ResourceResolver, apiServer)
	details.FamilyWebLinks = argo.WebLinks(ctx, object)
	details.ResolveLinks(p.gateway.objectCatalogServiceForCluster(clusterID).ResolveRelatedResourceLink)
	return tagObjectDetail[*customresource.Details](customResourceDetailType, details, nil)
}
