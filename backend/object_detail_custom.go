package backend

import (
	"context"
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"github.com/luxury-yacht/app/backend/resources/customresource"
	"github.com/luxury-yacht/app/backend/resources/flux"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	// The optional reads below (what manages the object, Argo CD's cluster
	// registrations and settings) share one deadline, since the Details tab
	// waits for them; a read it cuts short leaves its value display-only.
	optional, cancel := context.WithTimeout(ctx, config.ObjectDetailsOptionalReadsTimeout)
	defer cancel()
	// Snapshot ETags read header metadata after details. Publish both from this
	// live object so a prior header cache entry cannot conceal a changed spec.
	p.gateway.responseCacheStore(resolved.selectionKey, objectHeaderMetadataCacheKey(gvk, namespace, name), p.headerMetadata(optional, resolved, object), since)
	descriptor := customresource.NewDescriptor(gvr.Group, gvr.Version, gvr.Resource, gvk.Kind, gvr.Resource+"."+gvr.Group)
	clusterID := snapshot.ClusterMetaFromContext(ctx).ClusterID
	details := customresource.BuildDetails(clusterID, object, descriptor, scope)
	argo := argocd.NewResolver(clusterID, resolved.deps.DynamicClient)
	argo.EnrichFacts(optional, object, details.ArgoCD)
	catalog := p.gateway.objectCatalogServiceForCluster(clusterID)
	argo.EnrichManagedResources(optional, object, details.ArgoCD, catalogObjectFinder(catalog), apiServerAddress(resolved.deps))
	flux.EnrichManagedResources(clusterID, object, details.Flux, catalogObjectFinder(catalog))
	details.FamilyWebLinks = argo.WebLinks(optional, object)
	details.ResolveLinks(catalog.ResolveRelatedResourceLink)
	return tagObjectDetail[*customresource.Details](customResourceDetailType, details, nil)
}

// objectLookup is the part of the object catalog that confirms an object exists.
type objectLookup interface {
	LookupObject(namespace, group, kind, name string) objectcatalog.ObjectLookup
}

// catalogObjectFinder finds objects in this cluster's catalog, under whichever
// served version it lists them, only when its current publication confirms
// them: a row kept from before a partial discovery failure, or one not yet
// listed after the catalog starts, may name an object deleted since.
func catalogObjectFinder(catalog objectLookup) resourcemodel.ObjectFinder {
	return func(group, kind, namespace, name string) (resourcemodel.ResourceRef, bool) {
		lookup := catalog.LookupObject(namespace, group, kind, name)
		return lookup.Summary.Ref, lookup.Found && lookup.Confirmed
	}
}
