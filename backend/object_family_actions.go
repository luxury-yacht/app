/*
 * backend/object_family_actions.go
 *
 * Runs the object actions add-on families declare
 * (objectaction.FamilyActionDefinition), all through the one generic action.
 */

package backend

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/customresource"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// runFamilyObjectAction runs the family action the request names. Its declaration
// must fit the target before anything reaches the cluster.
func runFamilyObjectAction(ctx context.Context, invocation objectActionInvocation) (ObjectActionResponse, error) {
	target := invocation.target
	definition, err := customresource.ResolveFamilyAction(invocation.request.FamilyActionID, target.Group, target.Kind, target.Namespace != "")
	if err != nil {
		return ObjectActionResponse{}, errorstatus.BadRequest(err)
	}
	return ObjectActionResponse{}, invocation.gateway.applyFamilyAction(ctx, target, definition)
}

// familyActionAttempts bounds how often a family action re-reads an object that
// changed between its read and its patch. Argo CD rewrites an Application's
// status as it reconciles, so one lost race is routine.
const familyActionAttempts = 5

// applyFamilyAction checks patch on the object, reads it, and refuses unless it is
// still the object the user selected and still offers the action. The patch it
// sends carries the target's UID and the version it was judged on, so the API
// server holds it to that object as it was read; when the object changed first,
// the action reads it again and decides again.
func (g *ResourceGateway) applyFamilyAction(ctx context.Context, target ObjectActionTargetRef, definition objectaction.FamilyActionDefinition) error {
	deps, selectionKey, err := g.resolveClusterDependencies(target.ClusterID)
	if err != nil {
		return err
	}
	gvk := objectActionTargetGVK(target)
	if err := requireResourcePermission(ctx, deps, resourcePermissionCheck{
		Group: target.Group, Version: target.Version, Kind: target.Kind,
		Namespace: target.Namespace, Name: target.Name, Verb: "patch",
	}); err != nil {
		return err
	}
	gvr, namespaced, err := resolveObjectYAMLGVR(ctx, deps, gvk, objectYAMLResolverStrict)
	if err != nil {
		return err
	}
	client, err := dynamicResourceForScope(deps.DynamicClient, gvr, namespaced, target.Namespace)
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		stale, err := attemptFamilyAction(ctx, deps, client, target, definition)
		if stale && attempt < familyActionAttempts {
			continue
		}
		if err != nil {
			return err
		}
		g.invalidateResponseCacheForGVK(selectionKey, gvk, target.Namespace, target.Name)
		return nil
	}
}

// attemptFamilyAction reads the live object, refuses unless it still offers the
// action, and patches it at the version it read. stale reports a patch the API
// server refused because the object changed after that read.
func attemptFamilyAction(ctx context.Context, deps common.Dependencies, client dynamic.ResourceInterface, target ObjectActionTargetRef, definition objectaction.FamilyActionDefinition) (stale bool, err error) {
	live, err := fetchObjectByGVK(ctx, deps, objectActionTargetGVK(target), target.Namespace, target.Name)
	if err != nil {
		return false, err
	}
	if err := requireFamilyActionAvailable(target, live, definition); err != nil {
		return false, err
	}
	patch, err := json.Marshal(common.PatchAtVersion(definition.Patch(live), target.UID, live.GetResourceVersion()))
	if err != nil {
		return false, fmt.Errorf("encode %s patch: %w", definition.ID, err)
	}
	_, err = client.Patch(ctx, target.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	return apierrors.IsConflict(err), err
}

// requireFamilyActionAvailable refuses an object replaced since it was selected,
// and an action the live object no longer offers or cannot take now.
func requireFamilyActionAvailable(target ObjectActionTargetRef, live *unstructured.Unstructured, definition objectaction.FamilyActionDefinition) error {
	if target.UID != "" && string(live.GetUID()) != target.UID {
		return errorstatus.Conflict(fmt.Errorf("%s %s was replaced since it was selected", target.Kind, target.Name))
	}
	if !customresource.FamilyActionOffered(definition, live) {
		return errorstatus.Conflict(fmt.Errorf("%s no longer applies to %s %s", definition.Label, target.Kind, target.Name))
	}
	if reason := customresource.FamilyActionDisabledReason(definition, live); reason != "" {
		return errorstatus.Conflict(fmt.Errorf("%s is unavailable for %s %s: %s", definition.Label, target.Kind, target.Name, reason))
	}
	return nil
}
