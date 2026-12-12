/*
 * backend/object_managed_by.go
 *
 * Names what deploys and reconciles an object, for the object panel's
 * Details tab, from what that manager recorded on the object, and links the
 * manager only after reading it confirms the claim.
 */

package backend

import (
	"context"
	"errors"
	"time"

	"github.com/luxury-yacht/app/backend/internal/parallel"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/flux"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// optionalReadsTimeout bounds together the optional reads the object panel's
// Details tab waits for: those that confirm an object's managers, and an Argo CD
// Application's settings and cluster registrations (object_detail_custom.go).
const optionalReadsTimeout = 2 * time.Second

var errNoDynamicClient = errors.New("dynamic client not initialized")

// managerLookup names one kind of manager recorded on obj; ok is false when obj
// records none.
type managerLookup func(ctx context.Context, deps common.Dependencies, catalog *objectcatalog.Service, obj *unstructured.Unstructured) (snapshot.ObjectManagerLink, bool)

// objectManagedBy names the Argo CD Application and the Flux deployer recorded
// on obj, in that order. Each links only the one object of that name this
// cluster's catalog holds, and only when reading that object confirms it
// manages obj; otherwise the name stays plain text. The lookups run side by
// side under one deadline, so a slow one cannot use up another's time; a read
// the deadline cuts short confirms nothing, so that name stays plain text.
func objectManagedBy(ctx context.Context, deps common.Dependencies, catalog *objectcatalog.Service, obj *unstructured.Unstructured) []snapshot.ObjectManagerLink {
	ctx, cancel := context.WithTimeout(ctx, optionalReadsTimeout)
	defer cancel()
	lookups := []managerLookup{argoCDManager, fluxManager}
	found := make([]*snapshot.ObjectManagerLink, len(lookups))
	tasks := make([]func(context.Context) error, len(lookups))
	for index, lookup := range lookups {
		tasks[index] = func(ctx context.Context) error {
			if manager, ok := lookup(ctx, deps, catalog, obj); ok {
				found[index] = &manager
			}
			return nil
		}
	}
	_ = parallel.RunLimited(ctx, 0, tasks...)
	var managers []snapshot.ObjectManagerLink
	for _, manager := range found {
		if manager != nil {
			managers = append(managers, *manager)
		}
	}
	return managers
}

// argoCDManager links the Application when its own Argo CD installation credits
// it with obj (argocd.Resolver.Credits).
func argoCDManager(ctx context.Context, deps common.Dependencies, catalog *objectcatalog.Service, obj *unstructured.Unstructured) (snapshot.ObjectManagerLink, bool) {
	tracked, ok := argocd.TrackedApplicationOf(obj)
	if !ok {
		return snapshot.ObjectManagerLink{}, false
	}
	link := resourcemodel.NewDisplayResourceLink(deps.ClusterID, argocd.ApplicationGroup, "", argocd.ApplicationKind, "", tracked.Namespace, tracked.Name)
	if summary, found := catalog.FindUniqueObject(argocd.ApplicationGroup, argocd.ApplicationKind, tracked.Namespace, tracked.Name); found && argoCDCredits(ctx, deps, summary.Ref, obj) {
		link = resourcemodel.NewResourceLink(summary.Ref)
	}
	return snapshot.ObjectManagerLink{Manager: argocd.ManagerName, Object: link}, true
}

// fluxManager links the Kustomization or HelmRelease whose labels obj carries
// when it applies to this cluster and its own inventory lists obj
// (flux.Credits).
func fluxManager(ctx context.Context, deps common.Dependencies, catalog *objectcatalog.Service, obj *unstructured.Unstructured) (snapshot.ObjectManagerLink, bool) {
	owner, ok := flux.OwnerOf(obj)
	if !ok {
		return snapshot.ObjectManagerLink{}, false
	}
	link := resourcemodel.NewDisplayResourceLink(deps.ClusterID, owner.Group, "", owner.Kind, "", owner.Namespace, owner.Name)
	if summary, found := catalog.FindUniqueObject(owner.Group, owner.Kind, owner.Namespace, owner.Name); found {
		if deployer, err := readManager(ctx, deps, summary.Ref); err == nil && flux.Credits(deployer, obj) {
			link = resourcemodel.NewResourceLink(summary.Ref)
		}
	}
	return snapshot.ObjectManagerLink{Manager: flux.ManagerName, Object: link}, true
}

// argoCDCredits reads the Application ref names and reports whether its Argo CD
// installation credits it with obj. An Application that cannot be read is not
// credited.
func argoCDCredits(ctx context.Context, deps common.Dependencies, ref resourcemodel.ResourceRef, obj *unstructured.Unstructured) bool {
	application, err := readManager(ctx, deps, ref)
	if err != nil {
		return false
	}
	return argocd.NewResolver(deps.ClusterID, deps.DynamicClient).Credits(ctx, application, obj, apiServerAddress(deps))
}

// readManager reads the manager object ref names.
func readManager(ctx context.Context, deps common.Dependencies, ref resourcemodel.ResourceRef) (*unstructured.Unstructured, error) {
	if deps.DynamicClient == nil {
		return nil, errNoDynamicClient
	}
	gvr := schema.GroupVersionResource{Group: ref.Group, Version: ref.Version, Resource: ref.Resource}
	return deps.DynamicClient.Resource(gvr).Namespace(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
}

// apiServerAddress is the address this app reaches the cluster at, or empty
// when unknown.
func apiServerAddress(deps common.Dependencies) string {
	if deps.RestConfig == nil {
		return ""
	}
	return deps.RestConfig.Host
}
