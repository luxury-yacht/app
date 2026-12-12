/*
 * backend/resources/flux/inventory.go
 *
 * A Flux deployer's managed resources, from the inventory kustomize-controller
 * and helm-controller record in status.inventory, and the owner Flux labels
 * each applied object with.
 */

package flux

import (
	"strings"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// ManagerName is how the object panel names Flux as an object's manager.
const ManagerName = "Flux"

type inventoryObject struct {
	group, version, kind, namespace, name string
}

// parseInventoryID reads an inventory id as Flux writes it with cli-utils'
// ObjMetadata: "<namespace>_<name>_<group>_<kind>". The namespace is before the
// first "_" and the group and kind after the last two, so a name may contain
// "_"; Flux writes ":" in a name (RBAC object names) as "__".
func parseInventoryID(id string) (inventoryObject, bool) {
	namespace, rest, found := strings.Cut(id, "_")
	if !found {
		return inventoryObject{}, false
	}
	index := strings.LastIndex(rest, "_")
	if index < 0 {
		return inventoryObject{}, false
	}
	kind, rest := rest[index+1:], rest[:index]
	index = strings.LastIndex(rest, "_")
	if index < 0 {
		return inventoryObject{}, false
	}
	group, name := rest[index+1:], strings.ReplaceAll(rest[:index], "__", ":")
	if kind == "" || name == "" {
		return inventoryObject{}, false
	}
	return inventoryObject{group: group, kind: kind, namespace: namespace, name: name}, true
}

func inventory(object *unstructured.Unstructured) []inventoryObject {
	entries, _, _ := unstructured.NestedSlice(object.Object, "status", "inventory", "entries")
	objects := make([]inventoryObject, 0, len(entries))
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := entry["id"].(string)
		parsed, ok := parseInventoryID(id)
		if !ok {
			continue
		}
		parsed.version, _ = entry["v"].(string)
		objects = append(objects, parsed)
	}
	return objects
}

// appliedHere reports whether deployer's inventory lists what Flux applied to
// this cluster. Flux keeps the inventory from its last apply, wherever that
// applied: a deployer with spec.kubeConfig applies to another cluster, and until
// Flux has applied the current spec (status.observedGeneration) the inventory
// may still be another target's, say just after spec.kubeConfig was removed.
// Flux also advances observedGeneration without applying while the deployer is
// suspended, and when it stalls on the current spec, so neither counts.
func appliedHere(deployer *unstructured.Unstructured) bool {
	if Remote(deployer) || reconcileState(deployer) != ReconcileActive {
		return false
	}
	observed, found, _ := unstructured.NestedInt64(deployer.Object, "status", "observedGeneration")
	if !found || observed != deployer.GetGeneration() {
		return false
	}
	stalled := crdfacts.FindCondition(crdfacts.Conditions(deployer), "Stalled")
	return stalled == nil || stalled.Status != "True"
}

// EnrichManagedResources adds a deployer's inventory to its details; table rows
// never carry the list. An object opens only when find holds it and the
// inventory is this cluster's (appliedHere); an inventory can also list objects
// deleted since.
func EnrichManagedResources(clusterID string, object *unstructured.Unstructured, facts *Facts, find resourcemodel.ObjectFinder) {
	if facts == nil || (facts.Kustomization == nil && facts.HelmRelease == nil) {
		return
	}
	if !appliedHere(object) {
		find = nil
	}
	objects := inventory(object)
	links := make([]resourcemodel.ResourceLink, 0, len(objects))
	for _, item := range objects {
		links = append(links, item.link(clusterID, find))
	}
	facts.ManagedResources = links
}

func (item inventoryObject) link(clusterID string, find resourcemodel.ObjectFinder) resourcemodel.ResourceLink {
	if find != nil {
		if ref, found := find(item.group, item.kind, item.namespace, item.name); found {
			return resourcemodel.NewResourceLink(ref)
		}
	}
	return resourcemodel.NewDisplayResourceLink(clusterID, item.group, item.version, item.kind, "", item.namespace, item.name)
}

// Owner is the Flux deployer an applied object names in its labels.
type Owner struct {
	Group, Kind, Namespace, Name string
}

// ownerLabels are the labels each deployer stamps on what it applies:
// kustomize-controller's ssa owner labels and helm-controller's post-renderer.
var ownerLabels = []struct{ group, kind string }{
	{KustomizeGroup, "Kustomization"},
	{HelmGroup, "HelmRelease"},
}

// OwnerOf names the deployer recorded on object, from both its name and
// namespace labels.
func OwnerOf(object *unstructured.Unstructured) (Owner, bool) {
	labels := object.GetLabels()
	for _, owner := range ownerLabels {
		name, namespace := labels[owner.group+"/name"], labels[owner.group+"/namespace"]
		if name != "" && namespace != "" {
			return Owner{Group: owner.group, Kind: owner.kind, Namespace: namespace, Name: name}, true
		}
	}
	return Owner{}, false
}

// Credits reports whether deployer applies object in this cluster: it has no
// spec.kubeConfig and its inventory lists the object. Managed By asks only about
// an object whose own owner labels name deployer (OwnerOf), which shows Flux
// applied it here, so unlike Managed Resources rows it does not need
// appliedHere: a suspended deployer, or one Flux has yet to apply in its
// current spec, still manages what its inventory lists.
func Credits(deployer, object *unstructured.Unstructured) bool {
	if Remote(deployer) {
		return false
	}
	gvk := object.GroupVersionKind()
	for _, item := range inventory(deployer) {
		if item.group == gvk.Group && item.kind == gvk.Kind && item.namespace == object.GetNamespace() && item.name == object.GetName() {
			return true
		}
	}
	return false
}
