/*
 * backend/object_managed_by.go
 *
 * Names what deploys and reconciles an object, for the object panel's
 * Details tab, from what that manager recorded on the object.
 */

package backend

import (
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// objectManagedBy names the Argo CD Application recorded on obj, linked
// through this cluster's catalog. It reads only the already-fetched object
// and the in-memory catalog.
func objectManagedBy(clusterID string, catalog *objectcatalog.Service, obj *unstructured.Unstructured) []snapshot.ObjectManagerLink {
	application, ok := argocd.TrackedApplicationOf(obj)
	if !ok {
		return nil
	}
	return []snapshot.ObjectManagerLink{{
		Manager: argocd.ManagerName,
		Object: catalogObjectLink(
			clusterID, catalog, argocd.ApplicationGroup, argocd.ApplicationKind, application.Namespace, application.Name,
		),
	}}
}

// catalogObjectLink links the one object this cluster's catalog holds for a
// reference, else names it for display only: a reference to an object the
// catalog does not hold, or holds more than one of, is never guessed.
func catalogObjectLink(clusterID string, catalog *objectcatalog.Service, group, kind, namespace, name string) resourcemodel.ResourceLink {
	if summary, ok := catalog.FindUniqueObject(group, kind, namespace, name); ok {
		return resourcemodel.NewResourceLink(summary.Ref)
	}
	return resourcemodel.NewDisplayResourceLink(clusterID, group, "", kind, "", namespace, name)
}
