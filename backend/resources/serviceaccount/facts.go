/*
 * backend/resources/serviceaccount/facts.go
 *
 * Canonical ServiceAccount facts. Secret links reference the shared
 * ResourceLink primitive (resourcemodel); the pod usage links are reverse links
 * from the shared relationship index. The bindings that grant the account
 * access are resolved at serve time with its Permissions section
 * (backend/refresh/snapshot/object_permissions.go).
 */

package serviceaccount

import "github.com/luxury-yacht/app/backend/resourcemodel"

// Facts is the canonical ServiceAccount model facts.
type Facts struct {
	Secrets          []resourcemodel.ResourceLink `json:"secrets,omitempty"`
	ImagePullSecrets []resourcemodel.ResourceLink `json:"imagePullSecrets,omitempty"`
	AutomountToken   *bool                        `json:"automountToken,omitempty"`
	UsedByPods       []resourcemodel.ResourceLink `json:"usedByPods,omitempty"`
}
