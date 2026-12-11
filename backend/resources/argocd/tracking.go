/*
 * backend/resources/argocd/tracking.go
 *
 * Reads the Argo CD Application recorded on an object Argo CD deploys.
 */

package argocd

import (
	"strings"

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
