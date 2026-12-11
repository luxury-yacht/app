/*
 * backend/resources/argocd/tracking.go
 *
 * Reads the Argo CD Application recorded on an object Argo CD deploys.
 */

package argocd

import (
	"context"
	"slices"
	"strings"

	"github.com/luxury-yacht/app/backend/resources/crdfacts"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	// ManagerName is how the object panel names Argo CD as an object's manager.
	ManagerName = "Argo CD"
	// ApplicationGroup and ApplicationKind identify an Argo CD Application.
	ApplicationGroup = "argoproj.io"
	ApplicationKind  = "Application"

	// trackingAnnotation is where Argo CD records the Application that
	// manages an object it deploys.
	trackingAnnotation = "argocd.argoproj.io/tracking-id"
	// installationAnnotation records which Argo CD installation deployed an
	// object, when that installation sets an installation ID.
	installationAnnotation = "argocd.argoproj.io/installation-id"
)

// TrackedApplication names the Application recorded in an object's tracking
// id. Namespace is empty when the Application lives in Argo CD's own
// namespace, which the id does not record.
type TrackedApplication struct {
	Namespace string
	Name      string
}

// trackingID is the parsed form of `<app>:<group>/<kind>:<namespace>/<name>`.
type trackingID struct {
	app, group, kind, namespace, name string
}

// TrackedApplicationOf reads the object's tracking id the way Argo CD does
// (util/argo/resource_tracking.go ParseAppInstanceValue): app is
// `<appNamespace>_<appName>` outside Argo CD's own namespace (Application
// InstanceName), and, like Argo CD (controller/state.go isSelfReferencedObj),
// an id that names another object, such as one copied with a manifest, is
// ignored. The app.kubernetes.io/instance label is never read: charts set it
// without Argo CD.
func TrackedApplicationOf(obj *unstructured.Unstructured) (TrackedApplication, bool) {
	if obj == nil {
		return TrackedApplication{}, false
	}
	id, ok := parseTrackingID(obj.GetAnnotations()[trackingAnnotation])
	if !ok || !id.names(obj) {
		return TrackedApplication{}, false
	}
	if appNamespace, appName, qualified := strings.Cut(id.app, "_"); qualified {
		if appNamespace == "" || appName == "" {
			return TrackedApplication{}, false
		}
		return TrackedApplication{Namespace: appNamespace, Name: appName}, true
	}
	if id.app == "" {
		return TrackedApplication{}, false
	}
	return TrackedApplication{Name: id.app}, true
}

func parseTrackingID(value string) (trackingID, bool) {
	parts := strings.SplitN(value, ":", 3)
	if len(parts) != 3 {
		return trackingID{}, false
	}
	groupKind := strings.Split(parts[1], "/")
	namespaceName := strings.Split(parts[2], "/")
	if len(groupKind) != 2 || len(namespaceName) != 2 {
		return trackingID{}, false
	}
	return trackingID{
		app: parts[0], group: groupKind[0], kind: groupKind[1],
		namespace: namespaceName[0], name: namespaceName[1],
	}, true
}

// names reports whether the id describes obj itself. A cluster-scoped object
// carries its Application's destination namespace, so only a namespaced
// object's namespace must match.
func (id trackingID) names(obj *unstructured.Unstructured) bool {
	gvk := obj.GroupVersionKind()
	if gvk.Group != id.group || gvk.Kind != id.kind || obj.GetName() != id.name {
		return false
	}
	return obj.GetNamespace() == "" || obj.GetNamespace() == id.namespace
}

// Credits reports whether application is the Application that manages obj, as
// application's own Argo CD installation decides
// (util/argo/resource_tracking.go getAppInstanceValue): obj's tracking id must
// name application's instance (its bare name only in Argo CD's own namespace)
// and obj must carry exactly the installation ID its settings set. Unlike Argo
// CD, an installation without an ID does not claim an object stamped with one:
// only an installation with an ID stamps it, and Argo CD removes the stamp when
// the ID is cleared, so the stamp names another deployer. Neither proves this
// installation applied obj, since another controller can use the same names,
// so application's own resource list must also include obj, as compared against
// this cluster (comparedLocally). Settings or cluster registrations that cannot
// be read leave it uncredited.
func (r *Resolver) Credits(ctx context.Context, application, obj *unstructured.Unstructured, apiServer string) bool {
	tracked, ok := TrackedApplicationOf(obj)
	if !ok || application == nil || !tracked.instanceOf(application) || !listsObject(application, obj) {
		return false
	}
	settings := r.settings(ctx, controllerNamespace(application))
	if settings == nil || obj.GetAnnotations()[installationAnnotation] != settings.installationID {
		return false
	}
	return r.comparedLocally(ctx, application, apiServer)
}

// listsObject reports whether application's resource list (status.resources)
// includes obj. Argo CD records each resource's namespace as applied: empty for
// cluster-scoped kinds.
func listsObject(application, obj *unstructured.Unstructured) bool {
	entries, _, _ := unstructured.NestedSlice(application.Object, "status", "resources")
	group := obj.GroupVersionKind().Group
	return slices.ContainsFunc(entries, func(raw any) bool {
		entry, ok := raw.(map[string]any)
		return ok && crdfacts.Text(entry, "group") == group && crdfacts.Text(entry, "kind") == obj.GetKind() &&
			crdfacts.Text(entry, "namespace") == obj.GetNamespace() && crdfacts.Text(entry, "name") == obj.GetName()
	})
}

// instanceOf reports whether tracked names application's instance
// (Application.InstanceName): the bare name in Argo CD's own namespace,
// `<namespace>_<name>` in any other.
func (tracked TrackedApplication) instanceOf(application *unstructured.Unstructured) bool {
	inArgoNamespace := application.GetNamespace() == controllerNamespace(application)
	if tracked.Name != application.GetName() || inArgoNamespace != (tracked.Namespace == "") {
		return false
	}
	return inArgoNamespace || tracked.Namespace == application.GetNamespace()
}
