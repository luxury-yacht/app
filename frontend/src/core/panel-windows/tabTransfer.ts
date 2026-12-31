import { panelTargetFromSnapshot, panelTargetId } from '@modules/object-panel/panelTarget';
import type { panelwindow } from '@/core/backend-api/models';
import { getObjectPanelLayoutDefaults } from '@/core/settings/appPreferences';
import type { TabDragPayload } from '@/shared/components/tabs/dragCoordinator';

export type DockableTabDragPayload = Extract<TabDragPayload, { kind: 'dockable-tab' }>;

export { panelTargetSnapshot as objectPanelTabSnapshot } from '@modules/object-panel/panelTarget';

const singleTabGroupSnapshot = (
  request: panelwindow.TabTransferRequest
): panelwindow.GroupSnapshot => ({
  schemaVersion: 1,
  transferId: request.transferId,
  sourceWindowName: request.sourceWindowName,
  clusterId: request.clusterId,
  groupId: request.targetGroupId,
  tabs: [request.tab],
  activePanelId: request.tab.panelId,
});

export const tornOffTabSnapshot = (
  request: panelwindow.TabTransferRequest,
  initialBounds?: panelwindow.WindowBounds
): panelwindow.GroupSnapshot => {
  const snapshot = singleTabGroupSnapshot(request);
  const { floatingWidth: width, floatingHeight: height } = getObjectPanelLayoutDefaults();
  snapshot.initialBounds = initialBounds ?? { x: 0, y: 0, width, height };
  if (request.cursorX !== 0 || request.cursorY !== 0) {
    snapshot.initialBounds.x = request.cursorX - 120;
    snapshot.initialBounds.y = request.cursorY - 24;
    snapshot.initialPositionAnchor = { x: request.cursorX, y: request.cursorY };
    snapshot.useInitialPosition = true;
  }
  return snapshot;
};

export const tabTransferRequestFromDragPayload = (
  payload: DockableTabDragPayload,
  target: {
    transferId: string;
    targetWindowName: string;
    targetGroupId: string;
    targetIndex: number;
    targetKind: panelwindow.TabTransferTarget;
    cursor?: { x: number; y: number };
  }
): panelwindow.TabTransferRequest | null => {
  if (!payload.sourceWindowName || !payload.clusterId || !payload.tab) {
    return null;
  }
  return {
    transferId: target.transferId,
    sourceWindowName: payload.sourceWindowName,
    targetWindowName: target.targetWindowName,
    clusterId: payload.clusterId,
    sourceGroupId: payload.sourceWindowGroupId ?? payload.sourceGroupId,
    targetGroupId: target.targetGroupId,
    targetIndex: target.targetIndex,
    targetKind: target.targetKind,
    cursorX: Math.round(target.cursor?.x ?? 0),
    cursorY: Math.round(target.cursor?.y ?? 0),
    tab: payload.tab as panelwindow.TabSnapshot,
  };
};

export function samePanelTab(
  left: panelwindow.TabSnapshot | null,
  right: panelwindow.TabSnapshot
): boolean {
  if (
    left?.kind !== right.kind ||
    left.panelId !== right.panelId ||
    left.activeView !== right.activeView
  ) {
    return false;
  }
  return (
    panelTargetId(panelTargetFromSnapshot(left)) === panelTargetId(panelTargetFromSnapshot(right))
  );
}

export function workspaceGroupsMounted(
  expected: panelwindow.WorkspaceGroup[],
  current: panelwindow.WorkspaceGroup[]
): boolean {
  return expected.every((group) => {
    const mounted = current.find(
      (candidate) => candidate.clusterId === group.clusterId && candidate.groupId === group.groupId
    );
    return (
      !!mounted &&
      (group.tabs ?? []).every((tab) =>
        samePanelTab(
          mounted.tabs?.find((candidate) => candidate.panelId === tab.panelId) ?? null,
          tab
        )
      )
    );
  });
}
