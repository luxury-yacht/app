import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import type { IconBarItem } from '@shared/components/IconBar/IconBar';
import { SettingsIcon } from '@shared/components/icons/SharedIcons';
import ModalHeader from '@shared/components/modals/ModalHeader';
import ModalSurface from '@shared/components/modals/ModalSurface';
import { useModalFocusTrap } from '@shared/components/modals/useModalFocusTrap';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AttentionIgnoreRules, ResourceRef } from '@/core/refresh/types';
import {
  loadClusterFindingIgnores,
  restoreClusterAttentionFindingType,
  restoreClusterAttentionObjectFinding,
  restoreGlobalAttentionFindingType,
} from '@/core/settings/clusterAttentionIgnores';
import './AttentionIgnoredModal.css';

interface AttentionIgnoredModalProps {
  clusterId: string;
  view: 'Attention' | 'BestPractice';
  onRestoreError: (error: unknown, action: string) => void;
  state: IgnoreState;
  retry: () => void;
  onRestored: (rules: AttentionIgnoreRules) => void;
  onClose: () => void;
}

const refKey = (ref: ResourceRef) =>
  [ref.clusterId, ref.group, ref.version, ref.kind, ref.namespace, ref.name, ref.uid].join('\0');

const objectLabel = (ref: ResourceRef) => {
  const name = ref.namespace ? `${ref.namespace}/${ref.name}` : ref.name;
  return `${ref.kind} ${name}`;
};

export function useIgnoredFindings(
  clusterId: string | null | undefined,
  view: AttentionIgnoredModalProps['view'],
  onRestoreError: AttentionIgnoredModalProps['onRestoreError']
) {
  const [dialog, setDialog] = useState<{ clusterId: string; state: IgnoreState } | null>(null);
  useEffect(() => {
    if (dialog && dialog.clusterId !== clusterId) {
      setDialog(null);
    }
  }, [clusterId, dialog]);

  const onClick = useCallback(() => {
    if (!clusterId) {
      return;
    }
    const pending = { clusterId, state: { status: 'loading' } as const };
    setDialog(pending);
    // A late read cannot reopen a closed dialog or replace a newer request.
    const finish = (state: IgnoreState) =>
      setDialog((current) => (current === pending ? { clusterId, state } : current));
    const domain = view === 'Attention' ? 'cluster-attention' : 'cluster-best-practices';
    void loadClusterFindingIgnores(clusterId, domain).then(
      (data) => finish({ status: 'ready', data }),
      (error: unknown) => finish({ status: 'error', error })
    );
  }, [clusterId, view]);

  const actions = useMemo(() => {
    const title = 'Manage ignored findings';
    const viewActions: IconBarItem[] = [
      {
        type: 'action',
        id: view === 'Attention' ? 'attention-ignored-findings' : 'best-practices-ignored-findings',
        icon: <SettingsIcon width={18} height={18} />,
        title,
        onClick,
      },
    ];
    const filteredEmptyState = {
      description: 'Items could be hidden due to filters or ignored findings',
      clearFiltersLabel: 'Clear filters',
      secondaryAction: { label: title, onClick },
    };
    return { viewActions, filteredEmptyState };
  }, [onClick, view]);

  const onRestored = (rules: AttentionIgnoreRules) => {
    if (dialog?.state.status !== 'ready') {
      return;
    }
    const data = { ...dialog.state.data, rules };
    setDialog((current) =>
      current === dialog ? { ...dialog, state: { status: 'ready', data } } : current
    );
  };
  const ignoredDialog =
    dialog && dialog.clusterId === clusterId ? (
      <AttentionIgnoredModal
        key={clusterId}
        clusterId={clusterId}
        view={view}
        state={dialog.state}
        retry={onClick}
        onRestored={onRestored}
        onRestoreError={onRestoreError}
        onClose={() => setDialog(null)}
      />
    ) : null;
  return { ...actions, ignoredDialog };
}

type IgnoreData = Awaited<ReturnType<typeof loadClusterFindingIgnores>>;
type IgnoreState =
  | { status: 'loading' }
  | { status: 'error'; error: unknown }
  | { status: 'ready'; data: IgnoreData };

function AttentionIgnoredModal({
  clusterId,
  view,
  state,
  retry,
  onRestored,
  onRestoreError,
  onClose,
}: Readonly<AttentionIgnoredModalProps>) {
  const modalRef = useRef<HTMLDivElement>(null);
  const [restoring, setRestoring] = useState(false);

  useModalFocusTrap({
    ref: modalRef,
    onEscape: () => {
      if (restoring) {
        return false;
      }
      onClose();
      return true;
    },
  });

  const restore = async (action: string, request: () => Promise<AttentionIgnoreRules>) => {
    setRestoring(true);
    try {
      onRestored(await request());
    } catch (error) {
      onRestoreError(error, action);
    } finally {
      setRestoring(false);
    }
  };

  return (
    <ModalSurface
      modalRef={modalRef}
      labelledBy="attention-ignored-title"
      onClose={onClose}
      containerClassName="attention-ignored-modal"
      closeOnBackdrop
    >
      <ModalHeader
        title="Ignored findings"
        titleId="attention-ignored-title"
        icon={SettingsIcon}
        onClose={onClose}
        closeDisabled={restoring}
      />
      <div className="attention-ignored-body">
        {state.status === 'loading' && <p role="status">Loading ignored findings…</p>}
        {state.status === 'error' && (
          <>
            <p role="alert">
              <ErrorSurface
                kind="operational"
                error={state.error}
                context={{ action: 'loadFindingIgnores', clusterId }}
              />
            </p>
            <button type="button" className="button generic" onClick={retry}>
              Retry
            </button>
          </>
        )}
        {state.status === 'ready' && (
          <IgnoredRules
            clusterId={clusterId}
            view={view}
            data={state.data}
            restoring={restoring}
            restore={restore}
          />
        )}
      </div>
      <div className="attention-ignored-footer">
        <button type="button" className="button generic" onClick={onClose} data-modal-initial-focus>
          Close
        </button>
      </div>
    </ModalSurface>
  );
}

function IgnoredRules({
  clusterId,
  view,
  data,
  restoring,
  restore,
}: Readonly<{
  clusterId: string;
  view: AttentionIgnoredModalProps['view'];
  data: IgnoreData;
  restoring: boolean;
  restore: (action: string, request: () => Promise<AttentionIgnoreRules>) => Promise<void>;
}>) {
  const { rules: currentRules, findingTypes } = data;
  const labels = useMemo(
    () => new Map(findingTypes.map((definition) => [definition.id, definition.label])),
    [findingTypes]
  );

  // One ignore store holds every view's rules; each view lists only its own types.
  const ownType = (findingType: string) => labels.has(findingType);
  const clusterTypes = (currentRules.clusterFindingTypes ?? []).filter(ownType);
  const globalTypes = (currentRules.globalFindingTypes ?? []).filter(ownType);
  const objectFindings = (currentRules.objectFindings ?? []).filter(
    (ignore) => ignore.ref.clusterId === clusterId && ownType(ignore.findingType)
  );
  const empty =
    clusterTypes.length === 0 && globalTypes.length === 0 && objectFindings.length === 0;

  return (
    <>
      {!!empty && <p className="attention-ignored-empty">No findings are ignored.</p>}
      {objectFindings.length > 0 && (
        <section className="attention-ignored-section">
          <h3 className="attention-ignored-section-title">Object-Specific</h3>
          <ul>
            {objectFindings.map((ignore) => (
              <li key={`${refKey(ignore.ref)}:${ignore.findingType}`}>
                <span>
                  {labels.get(ignore.findingType)} — {objectLabel(ignore.ref)}
                </span>
                <button
                  type="button"
                  className="button cancel"
                  disabled={restoring}
                  onClick={() =>
                    void restore(`restore${view}ObjectFinding`, () =>
                      restoreClusterAttentionObjectFinding(
                        ignore.ref.clusterId,
                        ignore.ref,
                        ignore.findingType
                      )
                    )
                  }
                >
                  Restore
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {[
        {
          title: 'This Cluster',
          types: clusterTypes,
          onRestore: restoreClusterAttentionFindingType,
          action: `restore${view}FindingType`,
        },
        {
          title: 'All Clusters',
          types: globalTypes,
          onRestore: restoreGlobalAttentionFindingType,
          action: `restoreGlobal${view}FindingType`,
        },
      ].map(({ title, types, onRestore, action }) =>
        types.length > 0 ? (
          <section key={title} className="attention-ignored-section">
            <h3 className="attention-ignored-section-title">{title}</h3>
            <ul>
              {types.map((findingType) => (
                <li key={findingType}>
                  <span>{labels.get(findingType)}</span>
                  <button
                    type="button"
                    className="button cancel"
                    disabled={restoring}
                    onClick={() => void restore(action, () => onRestore(clusterId, findingType))}
                  >
                    Restore
                  </button>
                </li>
              ))}
            </ul>
          </section>
        ) : null
      )}
    </>
  );
}
