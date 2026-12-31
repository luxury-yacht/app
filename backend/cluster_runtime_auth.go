package backend

import (
	"cmp"
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/internal/logsources"
)

// handleClusterAuthStateChange handles auth state changes for a specific cluster.
// It only affects the cluster that experienced the auth failure, allowing other
// clusters to continue operating.
//
// This can run inside client construction. Dependent work waits on its
// cluster operation slot so the issuing clients can finish installing.
func (m *ClusterRuntimeManager) handleClusterAuthStateChange(clusterID string, manager *authstate.Manager, state authstate.State, diag authstate.FailureDiagnostic) {
	if m == nil || clusterID == "" {
		return
	}

	command, ok := newClusterAuthStateCommand(clusterID, m.clusterAuthDisplayName(clusterID), state, diag)
	if !ok {
		return
	}

	m.reportClusterAuthState(command)
	m.applyClusterAuthLifecycle(command)
	if command.mutation != clusterAuthMutationNone {
		m.intents.Publish(ClusterRuntimeIntent{
			Kind:        ClusterRuntimeIntentAuthRebuild,
			ClusterID:   clusterID,
			Generation:  m.intentGeneration.Add(1),
			authManager: manager,
			AuthState:   state,
			Diagnostic:  diag,
		})
	}
	// A host can close and reopen this tab from the notification itself.
	// Commit lifecycle state and reserve the intent generation first.
	m.emitEvent(command.eventName, command.eventPayload)
}

func (m *ClusterRuntimeManager) clusterAuthDisplayName(clusterID string) string {
	return cmp.Or(m.clusterNameForID(clusterID), clusterID)
}

func (m *ClusterRuntimeManager) reportClusterAuthState(command clusterAuthStateCommand) {
	switch command.state {
	case authstate.StateValid:
		m.logger.Info(fmt.Sprintf("Cluster %s: auth recovered", command.clusterName), logsources.Auth, command.clusterID, command.clusterName)
	case authstate.StateRecovering:
		m.logger.Warn(fmt.Sprintf("Cluster %s: auth recovering - %s", command.clusterName, command.diagnostic.Reason), logsources.Auth, command.clusterID, command.clusterName)
	case authstate.StateInvalid:
		m.reportInvalidClusterAuthState(command)
	}
}

func (m *ClusterRuntimeManager) reportInvalidClusterAuthState(command clusterAuthStateCommand) {
	m.logger.Warn(fmt.Sprintf("Cluster %s: auth failed - %s", command.clusterName, command.diagnostic.Reason), logsources.Auth, command.clusterID, command.clusterName)
}

func (m *ClusterRuntimeManager) applyClusterAuthLifecycle(command clusterAuthStateCommand) {
	if command.state != authstate.StateInvalid || m.clusterLifecycle == nil {
		return
	}
	m.clusterLifecycle.SetState(command.clusterID, ClusterStateAuthFailed)
}

// RetryClusterAuth triggers a manual authentication recovery attempt for a specific cluster.
// Called when user clicks "Retry" for a specific cluster after re-authenticating externally.
func (m *ClusterRuntimeManager) RetryClusterAuth(clusterID string) {
	if m == nil || clusterID == "" {
		return
	}

	clients := m.clusterClientsForID(clusterID)
	if clients == nil || clients.authManager == nil {
		return
	}

	clients.authManager.TriggerRetry()
}

// GetClusterAuthState returns the current auth state for a specific cluster.
func (m *ClusterRuntimeManager) GetClusterAuthState(clusterID string) (string, string) {
	if m == nil || clusterID == "" {
		return "unknown", ""
	}

	clients := m.clusterClientsForID(clusterID)
	if clients == nil || clients.authManager == nil {
		return "unknown", ""
	}

	state, reason := clients.authManager.State()
	return state.String(), reason
}

// handleClusterAuthRecoveryProgress handles recovery progress updates for a specific cluster.
// This is called periodically during recovery to allow the frontend to show countdowns.
func (m *ClusterRuntimeManager) handleClusterAuthRecoveryProgress(clusterID string, progress authstate.RecoveryProgress) {
	if m == nil || clusterID == "" {
		return
	}

	// Get cluster name and the stored failure diagnostic. FailureDiagnostic is
	// read outside the manager's lock (OnRecoveryProgress fires after emitProgress
	// releases it), so this cannot deadlock.
	clusterName := m.clusterAuthDisplayName(clusterID)
	var diag authstate.FailureDiagnostic
	if clients := m.clusterClientsForID(clusterID); clients != nil && clients.authManager != nil {
		diag = clients.authManager.FailureDiagnostic()
	}

	// Emit per-cluster progress event for the frontend. errorClass carries the
	// latest probe verdict ("auth", "connectivity", or "" before any verdict)
	// so the UI can distinguish an unreachable cluster from rejected credentials.
	// The typed diagnostic fields let a late-subscribing UI render exec-helper
	// copy without having seen the failed/recovering event.
	payload := authEventPayload(clusterID, clusterName, diag)
	m.emitEvent(clusterAuthProgressEventName, ClusterAuthProgressEvent{
		ClusterID:         payload.ClusterID,
		ClusterName:       payload.ClusterName,
		Reason:            payload.Reason,
		Class:             payload.Class,
		Kind:              payload.Kind,
		Summary:           payload.Summary,
		ExecCommand:       payload.ExecCommand,
		SecondsUntilRetry: progress.SecondsUntilRetry,
		ErrorClass:        string(progress.ErrorClass),
	})
}
