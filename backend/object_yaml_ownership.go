/*
 * backend/object_yaml_ownership.go
 *
 * Advisory field-ownership check for YAML editor saves. Runs a server-side
 * apply dry run so the API server reports which edited fields are owned by
 * other field managers; the actual save remains a kubectl-edit-style patch.
 */

package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

// ObjectYAMLOwnershipConflict describes one edited field whose current owner
// is another field manager.
type ObjectYAMLOwnershipConflict struct {
	Field   string `json:"field"`
	Manager string `json:"manager"`
	Message string `json:"message"`
}

// ObjectYAMLOwnershipCheckResponse lists the ownership conflicts a save would
// create. An empty list means the save takes no contested ownership.
type ObjectYAMLOwnershipCheckResponse struct {
	Conflicts []ObjectYAMLOwnershipConflict `json:"conflicts"`
	// YAMLConflict is set when the edited object changed or was replaced since
	// editing began; the check stays advisory and the save goes on to Apply.
	YAMLConflict *ObjectYAMLConflict `json:"yamlConflict,omitempty"`
}

// Upstream apiserver conflict causes carry the owning manager only inside the
// message text, e.g. `conflict with "flux" using apps/v1`.
var objectYAMLOwnershipManagerPattern = regexp.MustCompile(`conflict with "([^"]+)"`)

// CheckObjectYamlOwnership reports which fields the edited YAML would take
// ownership of from other field managers. It is advisory: the caller decides
// whether to proceed, and the save itself never goes through server-side
// apply (which would make this editor co-owner of the entire document).
func (g *ResourceGateway) CheckObjectYamlOwnership(
	clusterID string,
	req ObjectYAMLMutationRequest,
) (*ObjectYAMLOwnershipCheckResponse, error) {
	response, err := g.checkObjectYamlOwnership(clusterID, req)
	if conflict, ok := yamlConflictOf(err); ok {
		return &ObjectYAMLOwnershipCheckResponse{Conflicts: []ObjectYAMLOwnershipConflict{}, YAMLConflict: conflict}, nil
	}
	return response, errorstatus.UserAction(objectYAMLStatusRef(clusterID, req), err)
}

func (g *ResourceGateway) checkObjectYamlOwnership(
	clusterID string,
	req ObjectYAMLMutationRequest,
) (*ObjectYAMLOwnershipCheckResponse, error) {
	deps, _, err := g.resolveClusterDependencies(clusterID)
	if err != nil {
		return nil, err
	}

	ctx, cancel := g.mutationContext()
	defer cancel()

	mc, err := g.prepareAuthorizedYAMLMutation(ctx, deps, req)
	if err != nil {
		return nil, err
	}
	noConflicts := &ObjectYAMLOwnershipCheckResponse{Conflicts: []ObjectYAMLOwnershipConflict{}}

	if isEmptyPatchDocument(mc.patch) {
		return noConflicts, nil
	}

	// The live object with only this save's edits: a field someone else changed
	// since editing began keeps its live value, so it is not reported as taken.
	patchMeta, err := strategicPatchMeta(schema.FromAPIVersionAndKind(req.APIVersion, req.Kind))
	if err != nil {
		return nil, err
	}
	edited, err := applyReloadMergePatch(mc.current, mc.patch, patchMeta)
	if err != nil {
		return nil, fmt.Errorf("failed to apply edits for the ownership check: %w", err)
	}
	// sanitizeForMerge strips managedFields (which apply intents must not
	// carry), resourceVersion (so unrelated writes such as status updates can
	// never surface as conflicts), and status.
	intent, err := json.Marshal(sanitizeForMerge(edited).Object)
	if err != nil {
		return nil, fmt.Errorf("failed to encode ownership check intent: %w", err)
	}

	force := false
	_, err = mc.resource.Patch(
		ctx,
		req.Name,
		types.ApplyPatchType,
		intent,
		metav1.PatchOptions{
			DryRun:       []string{metav1.DryRunAll},
			FieldManager: objectYAMLFieldManager,
			Force:        &force,
		},
	)
	if err == nil {
		return noConflicts, nil
	}

	conflicts, isOwnershipConflict := parseOwnershipConflicts(err)
	if !isOwnershipConflict {
		return nil, wrapKubernetesError(err, "ownership check failed")
	}
	return &ObjectYAMLOwnershipCheckResponse{Conflicts: conflicts}, nil
}

func parseOwnershipConflicts(err error) ([]ObjectYAMLOwnershipConflict, bool) {
	var statusErr *apierrors.StatusError
	if !errors.As(err, &statusErr) {
		return nil, false
	}
	if statusErr.ErrStatus.Reason != metav1.StatusReasonConflict ||
		!statusHasCauseType(statusErr.ErrStatus.Details, metav1.CauseTypeFieldManagerConflict) {
		return nil, false
	}

	conflicts := make([]ObjectYAMLOwnershipConflict, 0, len(statusErr.ErrStatus.Details.Causes))
	for _, cause := range statusErr.ErrStatus.Details.Causes {
		if cause.Type != metav1.CauseTypeFieldManagerConflict {
			continue
		}
		manager := ""
		if match := objectYAMLOwnershipManagerPattern.FindStringSubmatch(cause.Message); match != nil {
			manager = match[1]
		}
		if isBenignOwnershipManager(manager) {
			continue
		}
		conflicts = append(conflicts, ObjectYAMLOwnershipConflict{
			Field:   cause.Field,
			Manager: manager,
			Message: cause.Message,
		})
	}
	return conflicts, true
}

// isBenignOwnershipManager filters managers whose ownership is routine to
// take over: this editor's own previous edits and kubectl's field managers
// (kubectl, kubectl-client-side-apply, kubectl-edit, ...), which represent
// one-shot human edits just like ours. An unparseable manager is kept so the
// warning errs toward caution.
func isBenignOwnershipManager(manager string) bool {
	if manager == "" {
		return false
	}
	return manager == objectYAMLFieldManager || strings.HasPrefix(manager, "kubectl")
}

func isEmptyPatchDocument(patch []byte) bool {
	var doc map[string]interface{}
	if err := json.Unmarshal(patch, &doc); err != nil {
		return false
	}
	return len(doc) == 0
}
