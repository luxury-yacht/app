import { AppearanceModeProvider } from '@core/contexts/AppearanceModeContext';
import { AuthErrorProvider } from '@core/contexts/AuthErrorContext';
import { ClusterLifecycleProvider } from '@core/contexts/ClusterLifecycleContext';
import { ErrorProvider } from '@core/contexts/ErrorContext';
import { ZoomProvider } from '@core/contexts/ZoomContext';
import { useDocumentVisibilityEvents } from '@core/refresh/hooks/useDocumentVisibilityEvents';
import { FixedClusterProvider } from '@modules/kubernetes/config/KubeconfigContext';
import { NamespaceProvider } from '@modules/namespace/contexts/NamespaceContext';
import { useYamlPanelGuard } from '@modules/object-panel/components/ObjectPanel/Yaml/yamlPanelGuard';
import ObjectPanel from '@modules/object-panel/components/PanelContent';
import {
  ObjectPanelStateProvider,
  useObjectPanelActiveTabs,
  useObjectPanelState,
} from '@modules/object-panel/contexts/ObjectPanelStateContext';
import { ErrorNotificationSystem } from '@shared/components/errors/ErrorNotificationSystem';
import { DockablePanelLayer, DockablePanelProvider } from '@ui/dockable';
import type { TabGroupState } from '@ui/dockable/tabGroupTypes';
import { AppErrorBoundary, PanelErrorBoundary } from '@ui/errors';
import { AppRegionNavigation } from '@ui/layout/AppRegionNavigation';
import WindowHeader from '@ui/layout/WindowHeader';
import { KeyboardProvider } from '@ui/shortcuts';
import TextContextMenu from '@ui/shortcuts/components/TextContextMenu';
import { type ReactNode, useCallback, useEffect, useMemo, useState } from 'react';
import type { panelwindow } from '@/core/backend-api/models';
import { useActivePermissionCluster } from '@/core/capabilities/useActivePermissionCluster';
import { clusterDisplayNames } from '@/core/cluster-workspace/clusterDisplayName';
import { useClusterWorkspaceSnapshot } from '@/core/cluster-workspace/useClusterWorkspace';
import {
  acknowledgePanelWindowReady,
  beginPanelWindowDock,
  failPanelWindowTransfer,
  onPanelWindowTransferFailed,
  type PanelWindowDescriptor,
  requestPanelTabClose,
  requestPanelTabTransfer,
} from '@/core/panel-windows';
import { PanelLayoutLifecycle } from '@/core/panel-windows/PanelLayoutLifecycle';
import { PanelWindowRoleProvider } from '@/core/panel-windows/PanelWindowRoleContext';
import {
  PanelLifecycleGuardProvider,
  usePanelLifecycleGuardRegistry,
} from '@/core/panel-windows/panelLifecycleGuards';
import { requestPanelTabMove } from '@/core/panel-windows/panelTabActions';
import {
  type DockableTabDragPayload,
  objectPanelTabSnapshot,
  tabTransferRequestFromDragPayload,
} from '@/core/panel-windows/tabTransfer';
import { useWindowTheme } from '@/core/settings/useWindowTheme';
import { PanelWindowShortcuts } from '@/ui/shortcuts/components/PanelWindowShortcuts';
import { reportOperationalError } from '@/utils/errorHandler';
import '@styles/index.css';
import './App.css';
import './PanelWindowApp.css';

const acknowledgedTransfers = new Map<string, Promise<boolean>>();

/** Test helper to clear acknowledged transfers between runs. */
export const resetAcknowledgedPanelTransfersForTesting = (): void => {
  acknowledgedTransfers.clear();
};

// Acknowledges the transfer that opened this window, once per page. A remount
// (React StrictMode, or recovery from the crash screen) waits on the same
// acknowledgement, so it becomes ready without sending it twice. A refused
// acknowledgement rolls the transfer back and may be tried again.
function acknowledgeTransfer({ windowName, transferId }: PanelWindowDescriptor): Promise<boolean> {
  const acknowledging = acknowledgedTransfers.get(transferId);
  if (acknowledging) {
    return acknowledging;
  }
  const acknowledge = async () => {
    try {
      await acknowledgePanelWindowReady(windowName, transferId);
      return true;
    } catch (error) {
      acknowledgedTransfers.delete(transferId);
      try {
        await failPanelWindowTransfer(windowName, windowName, transferId);
      } catch (cleanupError) {
        reportOperationalError(cleanupError, {
          source: 'PanelWindowApp',
          action: 'fail-ready-transfer',
        });
      }
      reportOperationalError(error, { source: 'PanelWindowApp', action: 'acknowledge-ready' });
      // A window that reloaded in the middle of a move is still open, and live
      // once the move is rolled back. A window whose open failed is gone.
      return acknowledgePanelWindowReady(windowName, '').then(
        () => true,
        () => false
      );
    }
  };
  const started = acknowledge();
  acknowledgedTransfers.set(transferId, started);
  return started;
}

const initialGroups = (group: panelwindow.WorkspaceGroup): TabGroupState => ({
  right: {
    tabs: group.tabs?.map((tab) => tab.panelId) ?? [],
    activeTab: group.activePanelId,
  },
  bottom: { tabs: [], activeTab: null },
  floating: [],
});

const createTransferId = (): string =>
  globalThis.crypto?.randomUUID?.() ?? `panel-transfer-${Date.now()}`;

function PanelWindowSurface({
  descriptor,
  clusterName,
  children,
}: Readonly<{ descriptor: PanelWindowDescriptor; clusterName: string; children?: ReactNode }>) {
  const { openPanels } = useObjectPanelState();
  const activeTabs = useObjectPanelActiveTabs();
  const guards = usePanelLifecycleGuardRegistry();
  useYamlPanelGuard();
  useActivePermissionCluster(descriptor.clusterId);
  const [ready, setReady] = useState(false);
  useEffect(
    () =>
      onPanelWindowTransferFailed((event) => {
        if (event.windowName === descriptor.windowName) {
          guards.releaseTransfer(event.transferId);
        }
      }),
    [descriptor.windowName, guards]
  );
  const initialTabGroups = useMemo(() => initialGroups(descriptor.group), [descriptor.group]);

  const requestTabClose = useCallback(
    (panelId: string) => {
      void requestPanelTabClose(descriptor.windowName, panelId).catch((error) =>
        reportOperationalError(error, {
          source: 'PanelWindowApp',
          action: 'request-tab-close',
          clusterId: descriptor.clusterId,
        })
      );
    },
    [descriptor.clusterId, descriptor.windowName]
  );

  useEffect(() => {
    let mounted = true;
    void acknowledgeTransfer(descriptor).then((acknowledged) => {
      if (acknowledged && mounted) {
        setReady(true);
      }
    });
    return () => {
      mounted = false;
    };
  }, [descriptor]);

  const getTabSnapshot = useCallback(
    (panelId: string) => {
      const objectRef = openPanels.get(panelId);
      return objectRef
        ? objectPanelTabSnapshot(panelId, objectRef, activeTabs.get(panelId) ?? 'details')
        : undefined;
    },
    [activeTabs, openPanels]
  );

  const handleGroupMove = useCallback(
    (
      group: { tabs: string[]; activeTab: string | null },
      targetPosition: 'right' | 'bottom' | 'floating'
    ): undefined => {
      if (targetPosition === 'floating') {
        return;
      }
      const blocker = guards.firstBlocker(group.tabs);
      if (blocker) {
        blocker.focus();
        return;
      }
      const snapshot: panelwindow.GroupSnapshot = {
        schemaVersion: 1,
        transferId: createTransferId(),
        sourceWindowName: descriptor.windowName,
        clusterId: descriptor.clusterId,
        groupId: descriptor.groupId,
        tabs: group.tabs.flatMap((panelId) => {
          const tab = getTabSnapshot(panelId);
          return tab ? [tab] : [];
        }),
        activePanelId: group.activeTab ?? group.tabs[0] ?? '',
      };
      guards.freeze(snapshot.transferId, group.tabs);
      // The directory validates the group against its own placement, so a
      // queued window snapshot need not land first.
      void beginPanelWindowDock(descriptor.windowName, targetPosition, snapshot).catch((error) => {
        guards.releaseTransfer(snapshot.transferId);
        reportOperationalError(error, { source: 'PanelWindowApp', action: 'dock-group' });
      });
    },
    [descriptor, guards, getTabSnapshot]
  );

  const tabDragIdentity = useMemo(
    () => ({
      windowName: descriptor.windowName,
      clusterId: descriptor.clusterId,
      nativeGroupId: descriptor.groupId,
      getTabSnapshot,
    }),
    [descriptor, getTabSnapshot]
  );

  const canStartTabDrag = useCallback(
    (panelId: string) => {
      const blocker = guards.firstBlocker([panelId]);
      blocker?.focus();
      return blocker === null;
    },
    [guards]
  );

  const handleExternalTabDrop = useCallback(
    (payload: DockableTabDragPayload, _targetGroupId: string, insertIndex: number) => {
      const request = tabTransferRequestFromDragPayload(payload, {
        transferId: createTransferId(),
        targetWindowName: descriptor.windowName,
        targetGroupId: descriptor.groupId,
        targetIndex: insertIndex,
        targetKind: 'panel-window' as panelwindow.TabTransferTarget,
      });
      if (!request) {
        return;
      }
      void requestPanelTabTransfer(descriptor.windowName, request).catch((error) =>
        reportOperationalError(error, {
          source: 'PanelWindowApp',
          action: 'request-tab-drop',
          clusterId: descriptor.clusterId,
        })
      );
    },
    [descriptor]
  );

  const handleTabTearOff = useCallback(
    (payload: DockableTabDragPayload, cursor: { x: number; y: number }) => {
      if (payload.sourceWindowName !== descriptor.windowName) {
        return;
      }
      const request = tabTransferRequestFromDragPayload(payload, {
        transferId: createTransferId(),
        targetWindowName: '',
        targetGroupId: `panel-group-${createTransferId()}`,
        targetIndex: 0,
        targetKind: 'new-window' as panelwindow.TabTransferTarget,
        cursor,
      });
      if (!request) {
        return;
      }
      void requestPanelTabTransfer(descriptor.windowName, request).catch((error) =>
        reportOperationalError(error, {
          source: 'PanelWindowApp',
          action: 'tear-off-tab',
          clusterId: descriptor.clusterId,
        })
      );
    },
    [descriptor]
  );

  return (
    <DockablePanelProvider
      initialTabGroups={initialTabGroups}
      onGroupMoveRequest={handleGroupMove}
      onTabMoveRequest={(payload, target) => {
        void requestPanelTabMove(payload, target, '').catch((error) =>
          reportOperationalError(error, {
            source: 'PanelWindowApp',
            action: 'move-panel-tab',
            clusterId: descriptor.clusterId,
          })
        );
      }}
      onTabCloseRequest={requestTabClose}
      nativeWindowMode={true}
      tabDragIdentity={tabDragIdentity}
      onExternalTabDrop={handleExternalTabDrop}
      onTabTearOff={handleTabTearOff}
      canStartTabDrag={canStartTabDrag}
    >
      <PanelLayoutLifecycle />
      <PanelWindowShortcuts descriptor={descriptor} ready={ready} />
      <AppRegionNavigation />
      <TextContextMenu />
      <WindowHeader title={clusterName} />
      <ErrorNotificationSystem />
      <div className="panel-window-content content">
        <DockablePanelLayer />
        {Array.from(openPanels.entries()).map(([panelId, objectRef]) => (
          <PanelErrorBoundary
            key={panelId}
            onClose={() => requestTabClose(panelId)}
            panelName="object-details"
          >
            <ObjectPanel
              panelId={panelId}
              objectRef={objectRef}
              defaultPosition="right"
              defaultGroupKey="right"
            />
          </PanelErrorBoundary>
        ))}
      </div>
      {children}
    </DockablePanelProvider>
  );
}

/**
 * Every panel-window provider and the panel surface, in production order.
 * PanelWindowApp renders it alone; the frontend test harness renders the
 * surface under test inside it.
 */
export function PanelWindowShell({
  descriptor,
  children,
}: Readonly<{ descriptor: PanelWindowDescriptor; children?: ReactNode }>) {
  useDocumentVisibilityEvents();
  const clusterWorkspace = useClusterWorkspaceSnapshot();
  const clusterName =
    clusterDisplayNames(clusterWorkspace.clusters).get(descriptor.clusterId) ?? '';
  // Match on the cluster's context name, not the display name above.
  useWindowTheme(clusterWorkspace.clusters.get(descriptor.clusterId)?.clusterName ?? null);
  return (
    <AppErrorBoundary>
      <ErrorProvider>
        <ZoomProvider>
          <KeyboardProvider>
            <AuthErrorProvider>
              <div
                className="app panel-window-app"
                data-native-panel-window={descriptor.windowName}
              >
                <PanelWindowRoleProvider descriptor={descriptor}>
                  <AppearanceModeProvider>
                    <FixedClusterProvider
                      clusterId={descriptor.clusterId}
                      clusterName={clusterName}
                    >
                      <ObjectPanelStateProvider initialGroup={descriptor.group}>
                        <ClusterLifecycleProvider>
                          <NamespaceProvider>
                            <PanelLifecycleGuardProvider>
                              <PanelWindowSurface descriptor={descriptor} clusterName={clusterName}>
                                {children}
                              </PanelWindowSurface>
                            </PanelLifecycleGuardProvider>
                          </NamespaceProvider>
                        </ClusterLifecycleProvider>
                      </ObjectPanelStateProvider>
                    </FixedClusterProvider>
                  </AppearanceModeProvider>
                </PanelWindowRoleProvider>
              </div>
            </AuthErrorProvider>
          </KeyboardProvider>
        </ZoomProvider>
      </ErrorProvider>
    </AppErrorBoundary>
  );
}

export default function PanelWindowApp({
  descriptor,
}: Readonly<{ descriptor: PanelWindowDescriptor }>) {
  return <PanelWindowShell descriptor={descriptor} />;
}
