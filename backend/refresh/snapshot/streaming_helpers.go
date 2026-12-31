package snapshot

import "k8s.io/apimachinery/pkg/runtime/schema"

// WorkloadOwnerKey identifies an owner within one cluster's Pod indexes.
func WorkloadOwnerKey(gvk schema.GroupVersionKind, namespace, name string) string {
	return namespace + "/" + gvk.Group + "/" + gvk.Version + "/" + gvk.Kind + "/" + name
}

func workloadRowOwnerKey(row WorkloadSummary) string {
	ref := row.Ref
	gvk := schema.GroupVersionKind{Group: ref.Group, Version: ref.Version, Kind: ref.Kind}
	return WorkloadOwnerKey(gvk, ref.Namespace, ref.Name)
}
