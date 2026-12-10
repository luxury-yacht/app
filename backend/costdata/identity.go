package costdata

import (
	"fmt"

	"github.com/luxury-yacht/app/backend/resourcemodel"
)

func validateNode(clusterID string, ref resourcemodel.ResourceRef) error {
	if !isCoreKind(ref, "Node") || ref.Namespace != "" {
		return fmt.Errorf("expected a core v1 Node reference for %q", ref.Name)
	}
	return validateClusterRef(clusterID, ref)
}

func validatePod(clusterID string, pod ScheduledPod) error {
	if !isCoreKind(pod.Ref, "Pod") || pod.Ref.Namespace == "" {
		return fmt.Errorf("expected a namespaced core v1 Pod reference for %q", pod.Ref.Name)
	}
	if err := validateClusterRef(clusterID, pod.Ref); err != nil {
		return err
	}
	if err := validateNode(clusterID, pod.Node); err != nil {
		return err
	}
	if pod.Workload == nil {
		return nil
	}
	if pod.Workload.Namespace != "" && pod.Workload.Namespace != pod.Ref.Namespace {
		return fmt.Errorf("workload %q is outside pod %q's namespace", pod.Workload.Name, pod.Ref.Name)
	}
	return validateClusterRef(clusterID, *pod.Workload)
}

func validateClusterRef(clusterID string, ref resourcemodel.ResourceRef) error {
	if ref.ClusterID != clusterID {
		return fmt.Errorf("%s %q belongs to cluster %q, expected %q", ref.Kind, ref.Name, ref.ClusterID, clusterID)
	}
	return resourcemodel.ValidateResourceRef(ref)
}

func isCoreKind(ref resourcemodel.ResourceRef, kind string) bool {
	return ref.Group == "" && ref.Version == "v1" && ref.Kind == kind
}

// costRef groups the snapshot by object identity regardless of which optional
// catalog fields were available for a reference.
func costRef(ref resourcemodel.ResourceRef) resourcemodel.ResourceRef {
	ref.Resource = ""
	ref.UID = ""
	return ref
}
