package backend

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// GetCatalogDiagnostics returns the latest catalog telemetry snapshot for diagnostics tools.
func (g *ResourceGateway) GetCatalogDiagnostics() (*CatalogDiagnostics, error) {
	entries := g.snapshotObjectCatalogEntries()
	diag := &CatalogDiagnostics{Enabled: len(entries) > 0}
	summary, ok := g.telemetrySummary()
	if !ok {
		return diag, nil
	}
	if summary.Catalog == nil {
		return diag, nil
	}
	applyCatalogTelemetry(diag, summary.Catalog)
	applyCatalogDomainTelemetry(diag, summary.Snapshots)
	mergeCatalogHealth(diag, singleCatalogHealth(entries))
	return diag, nil
}

// FindCatalogObjectMatch finds an object in the requested cluster, under whichever version its
// catalog lists the kind. It returns nil only when the cluster has no such object.
func (g *ResourceGateway) FindCatalogObjectMatch(target resourcemodel.ResourceRef) (*objectcatalog.Summary, error) {
	if g == nil {
		return nil, fmt.Errorf("resource gateway is not initialised")
	}

	if target.ClusterID == "" {
		return nil, fmt.Errorf("cluster ID is required")
	}
	if target.Version == "" {
		return nil, fmt.Errorf("version is required")
	}
	if target.Kind == "" {
		return nil, fmt.Errorf("kind is required")
	}
	if target.Name == "" {
		return nil, fmt.Errorf("name is required")
	}

	svc := g.objectCatalogServiceForCluster(target.ClusterID)
	if svc == nil {
		return nil, g.catalogNotReady("unavailable", target.ClusterID)
	}

	// Asked before the lookup, because the catalog may finish loading in between.
	loaded := svc.CachesReady()
	lookup := svc.LookupObject(target.Namespace, target.Group, target.Kind, target.Name)
	switch {
	case lookup.Found:
		return &lookup.Summary, nil
	case lookup.Absent:
		return nil, nil
	case lookup.Denied != "":
		return nil, catalogListDenied(target, lookup.Denied)
	case !loaded:
		return nil, g.catalogNotReady("still loading", target.ClusterID)
	}
	return nil, g.catalogKindUnread(svc, target)
}

// catalogListDenied reports a denial that no view shows, since the user asked for this lookup.
func catalogListDenied(target resourcemodel.ResourceRef, resource string) error {
	name, _, _ := strings.Cut(resource, ".")
	return errorstatus.UserAction(
		errorstatus.ObjectRef{
			ClusterID: target.ClusterID, Group: target.Group, Version: target.Version,
			Kind: target.Kind, Namespace: target.Namespace, Name: target.Name,
		},
		errorstatus.Denied(nil, errorstatus.Details{Group: target.Group, Resource: name},
			fmt.Errorf("permission denied for list %s", resource)),
	)
}

// catalogKindUnread says why a loaded catalog cannot tell whether an object exists. It is nil
// for a kind the cluster does not serve, because the cluster then has no such object.
func (g *ResourceGateway) catalogKindUnread(svc *objectcatalog.Service, target resourcemodel.ResourceRef) error {
	_, served, err := svc.ResolveResourceForGVK(g.CtxOrBackground(), schema.GroupVersionKind{
		Group: target.Group, Version: target.Version, Kind: target.Kind,
	})
	if err == nil && !served {
		return nil
	}
	name := cmp.Or(g.clusterNameForID(target.ClusterID), target.ClusterID)
	if err != nil {
		return fmt.Errorf("could not look up %s in cluster %q: %w", target.Kind, name, err)
	}
	return errorstatus.ClusterOutcome(fmt.Errorf("could not list %s in cluster %q", target.Kind, name))
}

// catalogNotReady says that a lookup could not answer yet, which is not a miss.
func (g *ResourceGateway) catalogNotReady(state, clusterID string) error {
	name := cmp.Or(g.clusterNameForID(clusterID), clusterID)
	return errorstatus.ClusterNotReady(fmt.Errorf("object catalog service %s for cluster %q", state, name))
}

// FindCatalogObjectByUID resolves a single catalog object in the requested
// cluster by resource UID.
func (g *ResourceGateway) FindCatalogObjectByUID(clusterID, uid string) (*objectcatalog.Summary, error) {
	if g == nil {
		return nil, fmt.Errorf("resource gateway is not initialised")
	}

	trimmedClusterID := clusterID
	if trimmedClusterID == "" {
		return nil, fmt.Errorf("cluster ID is required")
	}
	trimmedUID := strings.TrimSpace(uid)
	if trimmedUID == "" {
		return nil, fmt.Errorf("uid is required")
	}

	svc := g.objectCatalogServiceForCluster(trimmedClusterID)
	if svc == nil {
		return nil, g.catalogNotReady("unavailable", trimmedClusterID)
	}

	match, ok := svc.FindByUID(trimmedUID)
	if !ok {
		return nil, nil
	}

	return &match, nil
}

// HydrateCatalogCustomRows fetches rich custom-resource row facts for the
// current catalog page. It intentionally works only on caller-provided page
// rows so production Custom tables keep catalog-backed paging without starting
// the legacy full CRD fanout domains.
func (g *ResourceGateway) HydrateCatalogCustomRows(clusterID string, rows []snapshot.ResourceQueryRow) ([]snapshot.CustomResourceSummary, error) {
	ctx, client, meta, requests, err := g.prepareCatalogHydration(clusterID, rows)
	if err != nil {
		return nil, err
	}
	result, included := hydrateCatalogRequests(ctx, client, meta, requests)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	catalog := g.objectCatalogServiceForCluster(meta.ClusterID)
	for i := range result {
		result[i].ResolveLinks(catalog.ResolveRelatedResourceLink)
	}
	return compactCatalogHydrationResults(result, included), nil
}

func (g *ResourceGateway) prepareCatalogHydration(clusterID string, rows []snapshot.ResourceQueryRow) (context.Context, dynamic.Interface, snapshot.ClusterMeta, []catalogHydrationRequest, error) {
	if g == nil {
		return nil, nil, snapshot.ClusterMeta{}, nil, fmt.Errorf("resource gateway is not initialised")
	}
	trimmedClusterID := strings.TrimSpace(clusterID)
	if trimmedClusterID == "" {
		return nil, nil, snapshot.ClusterMeta{}, nil, fmt.Errorf("cluster ID is required")
	}
	deps, _, err := g.resolveClusterDependencies(trimmedClusterID)
	if err != nil {
		return nil, nil, snapshot.ClusterMeta{}, nil, err
	}
	if deps.DynamicClient == nil {
		return nil, nil, snapshot.ClusterMeta{}, nil, fmt.Errorf("dynamic client unavailable for cluster %q", deps.ClusterName)
	}
	meta := snapshot.ClusterMeta{ClusterID: deps.ClusterID, ClusterName: deps.ClusterName}
	ctx := g.CtxOrBackground()
	requests := make([]catalogHydrationRequest, 0, len(rows))
	for _, row := range rows {
		request, err := catalogHydrationRequestForRow(trimmedClusterID, row)
		if err != nil {
			return nil, nil, snapshot.ClusterMeta{}, nil, err
		}
		requests = append(requests, request)
	}
	return ctx, deps.DynamicClient, meta, requests, nil
}
