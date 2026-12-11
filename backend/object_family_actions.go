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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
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

// applyFamilyAction checks patch on the object, reads it, and refuses unless it is
// still the object the user selected and still offers the action. The patch it
// sends carries the target's UID, so the API server holds it to that object too.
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
	live, err := fetchObjectByGVK(ctx, deps, gvk, target.Namespace, target.Name)
	if err != nil {
		return err
	}
	if err := requireFamilyActionAvailable(target, live, definition); err != nil {
		return err
	}
	patch, err := json.Marshal(common.PatchForUID(definition.Patch(live), target.UID))
	if err != nil {
		return fmt.Errorf("encode %s patch: %w", definition.ID, err)
	}
	gvr, namespaced, err := resolveObjectYAMLGVR(ctx, deps, gvk, objectYAMLResolverStrict)
	if err != nil {
		return err
	}
	client, err := dynamicResourceForScope(deps.DynamicClient, gvr, namespaced, target.Namespace)
	if err != nil {
		return err
	}
	if _, err := client.Patch(ctx, target.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return err
	}
	g.invalidateResponseCacheForGVK(selectionKey, gvk, target.Namespace, target.Name)
	return nil
}

// requireFamilyActionAvailable refuses an object replaced since it was selected,
// and an action the live object no longer offers.
func requireFamilyActionAvailable(target ObjectActionTargetRef, live *unstructured.Unstructured, definition objectaction.FamilyActionDefinition) error {
	if target.UID != "" && string(live.GetUID()) != target.UID {
		return errorstatus.Conflict(fmt.Errorf("%s %s was replaced since it was selected", target.Kind, target.Name))
	}
	if reason := customresource.FamilyActionDisabledReason(definition, live); reason != "" {
		return errorstatus.Conflict(fmt.Errorf("%s is unavailable for %s %s: %s", definition.Label, target.Kind, target.Name, reason))
	}
	return nil
}
