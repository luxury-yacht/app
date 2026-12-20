/*
 * backend/resources/helm/helm.go
 *
 * Helm service wiring.
 * - Holds Helm dependencies and action configuration helpers.
 */

package helm

import (
	"github.com/luxury-yacht/app/backend/resources/common"
	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
)

// Helm writes objects as the field manager named here, or as the program's own
// name when it is empty. The helm CLI sets this name, and the cluster refuses a
// rollback that changes another manager's fields.
func init() { kube.ManagedFieldsManager = "helm" }

type Dependencies struct {
	Common common.Dependencies
	// ActionConfigFactory allows callers (primarily tests) to supply a pre-wired Helm action configuration.
	ActionConfigFactory func(settings *cli.EnvSettings, namespace string) (*action.Configuration, error)
}

type Service struct {
	deps Dependencies
}

func NewService(deps Dependencies) *Service {
	return &Service{deps: deps}
}
