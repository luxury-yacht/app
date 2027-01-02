package appwindow

import (
	"testing"

	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
)

func TestQuitSettlementKeepsApprovalFrozenUntilProcessHandoff(t *testing.T) {
	for _, outcome := range []string{"denied", "approved-window-withdrew", "collection-timeout", "delivery-failed", "quit-unavailable", "handoff-timeout", "persistence-denied", "approved"} {
		t.Run(outcome, func(t *testing.T) {
			registry, backend, source, panels := clusterCloseFixture(t)
			readyAppWindow(registry, source)
			registry.quitPreflightTimeout = 0
			backend.allowQuit = outcome != "persistence-denied"
			participants := append([]string{source}, panels...)
			var id string
			settled := make(map[string]string)
			registry.emitWindowEvent = func(target, name string, payload any) bool {
				switch name {
				case panelwindow.ApplicationQuitPreflightRequestedEventName:
					id = payload.(panelwindow.ApplicationQuitPreflightRequestedEvent).TransactionID
					return outcome != "delivery-failed" || target != panels[0]
				case panelwindow.ApplicationQuitPreflightSettledEventName:
					event := payload.(panelwindow.ApplicationQuitPreflightRequestedEvent)
					require.Equal(t, target, event.WindowName)
					settled[target] = event.TransactionID
					registry.quitMu.Lock()
					registry.quitMu.Unlock()
				}
				return true
			}
			registry.closeWindow = func(string) bool {
				t.Error("process quit must not close individual views before shutdown")
				return true
			}
			quitRequests := 0
			registry.requestApplicationQuit = func() { quitRequests++ }
			if outcome == "quit-unavailable" {
				registry.requestApplicationQuit = nil
			}
			require.False(t, registry.PrepareApplicationQuit())
			collecting := registry.pendingQuit
			if outcome != "delivery-failed" {
				require.NoError(t, registry.AcknowledgeApplicationQuitPreflight(source, id, true))
				require.Empty(t, settled, "an approved renderer remains frozen while its peers decide")
				switch outcome {
				case "collection-timeout":
					registry.expireApplicationQuitPreflight(collecting)
				case "denied":
					require.NoError(t, registry.AcknowledgeApplicationQuitPreflight(panels[0], id, false))
				case "approved-window-withdrew":
					require.NoError(t, registry.WithdrawRendererReady(source, 2))
					require.NoError(t, registry.AcknowledgePanelWorkspaceReady(source, 2))
					for _, panel := range panels {
						require.NoError(t, registry.AcknowledgeApplicationQuitPreflight(panel, id, true))
					}
					require.Zero(t, quitRequests, "the new renderer never approved this quit")
				default:
					for i, panel := range panels {
						err := registry.AcknowledgeApplicationQuitPreflight(panel, id, true)
						if outcome == "quit-unavailable" && i == len(panels)-1 {
							require.ErrorContains(t, err, "unavailable")
						} else {
							require.NoError(t, err)
						}
					}
					if outcome != "quit-unavailable" {
						require.Equal(t, 1, quitRequests)
						require.Empty(t, settled)
						registry.expireApplicationQuitPreflight(collecting)
						require.NotNil(t, registry.pendingQuit, "a stale collection timer cannot cancel the handoff")
						handoff := registry.pendingQuit
						if outcome == "handoff-timeout" {
							registry.expireApplicationQuitPreflight(handoff)
						} else {
							require.Equal(t, outcome == "approved", registry.PrepareApplicationQuit())
							registry.expireApplicationQuitPreflight(handoff)
						}
					}
				}
			}
			require.Equal(t, 1, registry.Count())
			require.ElementsMatch(t, panels, registry.panels.Names(""))
			if outcome == "approved" {
				require.Empty(t, settled, "approved renderers stay frozen until process teardown")
				require.NotNil(t, registry.pendingQuit, "a stale handoff timer cannot cancel persistence")
				return
			}
			require.Nil(t, registry.pendingQuit)
			require.Len(t, settled, len(participants))
			for _, name := range participants {
				require.Equal(t, id, settled[name])
			}
			previousID := id
			registry.emitWindowEvent = func(_ string, event string, payload any) bool {
				if event == panelwindow.ApplicationQuitPreflightRequestedEventName {
					id = payload.(panelwindow.ApplicationQuitPreflightRequestedEvent).TransactionID
				}
				return true
			}
			require.False(t, registry.PrepareApplicationQuit())
			require.NotEqual(t, previousID, id, "a rejected handoff permits a fresh quit attempt")
		})
	}
}

func TestWorkspaceSwitchAbortsWhenAnApprovedRendererReloadsWhileAPeerDecides(t *testing.T) {
	backend := &recordingLifecycleBackend{windowClusters: map[string][]string{}}
	registry, source := switchRegistry(t, backend, new([]panelwindow.NamedWorkspaceWarningsEvent))
	peer := registry.Create(false).Name()
	approve := registry.emitWindowEvent
	var approved string
	registry.emitWindowEvent = func(window, event string, data any) bool {
		if event == panelwindow.ApplicationQuitPreflightRequestedEventName {
			if approved != "" {
				// A new page can announce without the old page first withdrawing.
				require.NoError(t, registry.AcknowledgePanelWorkspaceReady(approved, 2))
			}
			approved = window
		}
		return approve(window, event, data)
	}

	err := registry.OpenNamedWorkspace(t.Context(), source, oneAppWindowWorkspace())
	var conflict panelwindow.WorkspaceConflict
	require.ErrorAs(t, err, &conflict)
	require.ElementsMatch(t, []string{source, peer}, registry.lifecycle.Names())
	registry.emitWindowEvent = approve
	require.NoError(t, registry.OpenNamedWorkspace(t.Context(), source, oneAppWindowWorkspace()))
}

func TestWorkspaceSwitchRechecksConsentAfterClaimingTheSavedClusters(t *testing.T) {
	backend := &recordingLifecycleBackend{windowClusters: map[string][]string{}, availableWorkspaceClusters: []string{"cluster-a"}}
	registry, source := switchRegistry(t, backend, new([]panelwindow.NamedWorkspaceWarningsEvent))
	require.NoError(t, registry.AcknowledgePanelWorkspaceReady(source, 1))
	backend.onSeed = func(string) {
		backend.onSeed = nil
		require.NoError(t, registry.WithdrawRendererReady(source, 2))
		require.NoError(t, registry.AcknowledgePanelWorkspaceReady(source, 2))
	}
	saved := oneAppWindowWorkspace("cluster-a")
	err := registry.OpenNamedWorkspace(t.Context(), source, saved)
	var conflict panelwindow.WorkspaceConflict
	require.ErrorAs(t, err, &conflict)
	requireSwitchRefused(t, registry, source)
	require.Len(t, backend.released, 1, "only the temporary claim is released")
	require.Equal(t, backend.restartSelectionHolds, backend.restartSelectionsPersisted)
	require.NoError(t, registry.OpenNamedWorkspace(t.Context(), source, saved))
}

func TestQuitRequiresTheCurrentReadyWindowsAtHandoff(t *testing.T) {
	for _, change := range []string{"peer finishes loading", "approved panel reloads", "guards remount on the same page"} {
		t.Run(change, func(t *testing.T) {
			registry, backend, source, panels := clusterCloseFixture(t)
			backend.allowQuit = true
			registry.quitPreflightTimeout = 0
			require.NoError(t, registry.AcknowledgePanelWorkspaceReady(source, 1))
			peer := registry.Create(false).Name()
			var id string
			var asked, released []string
			registry.emitWindowEvent = func(target, event string, data any) bool {
				switch event {
				case panelwindow.ApplicationQuitPreflightRequestedEventName:
					id = data.(panelwindow.ApplicationQuitPreflightRequestedEvent).TransactionID
					asked = append(asked, target)
				case panelwindow.ApplicationQuitPreflightSettledEventName:
					released = append(released, target)
				}
				return true
			}
			registry.requestApplicationQuit = func() {
				// Wails reenters the quit hook after all the replies have arrived.
				switch change {
				case "approved panel reloads":
					require.NoError(t, registry.AcknowledgePanelWorkspaceReady(panels[0], 2))
				case "guards remount on the same page":
					require.NoError(t, registry.WithdrawRendererReady(source, 1))
					require.NoError(t, registry.AcknowledgePanelWorkspaceReady(source, 1))
				}
				require.False(t, registry.PrepareApplicationQuit())
			}
			require.False(t, registry.PrepareApplicationQuit())
			require.ElementsMatch(t, append([]string{source}, panels...), asked)
			if change == "peer finishes loading" {
				require.NoError(t, registry.AcknowledgePanelWorkspaceReady(peer, 1))
			}
			for _, name := range asked {
				require.NoError(t, registry.AcknowledgeApplicationQuitPreflight(name, id, true))
			}
			require.Empty(t, backend.preparedWindow)
			require.ElementsMatch(t, asked, released)
			asked = nil
			require.False(t, registry.PrepareApplicationQuit())
			require.ElementsMatch(t, registry.readyWorkspaceNames(), asked)
			require.NoError(t, registry.AcknowledgeApplicationQuitPreflight(source, id, false))
		})
	}
}
