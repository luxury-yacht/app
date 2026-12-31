package backend

import (
	"context"
	"fmt"
)

func (a *WorkspaceCoordinator) dispatchClusterAuthMutation(intent ClusterRuntimeIntent, command clusterAuthStateCommand) {
	if command.mutation == clusterAuthMutationNone {
		return
	}
	reason := fmt.Sprintf("cluster-auth-%s:%s", command.mutation, a.clusterRuntime.clusterLabelForID(command.clusterID))
	a.runSelectionWorkInBackground(reason, func() error {
		return a.clusterRuntime.runQueuedClusterOperation(a.CtxOrBackground(), command.clusterID, func(opCtx context.Context) error {
			client := a.clusterRuntime.clusterClientsForID(command.clusterID)
			if intent.authManager == nil || client == nil || client.authManager != intent.authManager || !a.clusterRuntimeIntentIsCurrent(intent) {
				return nil
			}
			return a.executeClusterAuthMutation(opCtx, command)
		})
	})
}

func (a *WorkspaceCoordinator) executeClusterAuthMutation(ctx context.Context, command clusterAuthStateCommand) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch command.mutation {
	case clusterAuthMutationRebuild:
		a.refresh.rebuildClusterSubsystem(ctx, command.clusterID)
	case clusterAuthMutationTeardown:
		a.refresh.teardownClusterSubsystem(command.clusterID)
	default:
		return fmt.Errorf("unsupported cluster auth mutation %q", command.mutation)
	}
	return ctx.Err()
}
