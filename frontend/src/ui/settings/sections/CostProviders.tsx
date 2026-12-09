/**
 * frontend/src/ui/settings/sections/CostProviders.tsx
 *
 * Cost Data's providers. A cluster's costs use the provider assigned to it;
 * otherwise the first provider in this list for the cluster's cloud;
 * otherwise none, and the cost views ask for one. Providers are added and
 * edited in their row, reordered by drag or the arrow keys, and deleted
 * after confirmation.
 */

import { readCostProviders, requestAppState } from '@core/app-state-access';
import type { backend } from '@core/backend-api/models';
import {
  deleteCostProvider,
  onCostProvidersChanged,
  reorderCostProviders,
  saveCostProvider,
} from '@core/settings/costProviders';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { resolveClusterMeta } from '@modules/kubernetes/config/kubeconfigSelection';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import { DeleteIcon, EditIcon, PlusIcon } from '@shared/components/icons/SharedIcons';
import ConfirmationModal from '@shared/components/modals/ConfirmationModal';
import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  CLOUD_LABELS,
  type ClusterOption,
  CostProviderEditor,
  METHOD_LABELS,
} from './CostProviderEditor';
import { SettingRow } from './SettingsControls';
import {
  type ListReorder,
  listRowClassName,
  ReorderHandle,
  SettingsList,
  useListReorder,
} from './SettingsReorderList';

function useCostProviderSettings() {
  const [generation, setGeneration] = useState(0);
  const [loaded, setLoaded] = useState<{
    generation: number;
    settings: backend.CostProviderSettings;
  } | null>(null);
  const [readFailure, setReadFailure] = useState<{ error: unknown } | null>(null);
  const reload = useCallback(() => setGeneration((value) => value + 1), []);

  useEffect(() => onCostProvidersChanged(reload), [reload]);
  useEffect(() => {
    let current = true;
    setReadFailure(null);
    requestAppState({ resource: 'cost-providers', read: readCostProviders })
      .then((settings) => {
        if (current) {
          setLoaded({ generation, settings });
        }
      })
      .catch((error: unknown) => {
        if (current) {
          setReadFailure({ error });
        }
      });
    return () => {
      current = false;
    };
  }, [generation]);

  return {
    settings: loaded?.settings,
    current: loaded?.generation === generation,
    readFailure,
    reload,
  };
}

/** Each kubeconfig context's cluster ID and name. */
function useClusterNames(): Map<string, string> {
  const { kubeconfigs } = useKubeconfig();
  return useMemo(
    () =>
      new Map(
        kubeconfigs.map((config) => {
          const meta = resolveClusterMeta(`${config.path}:${config.context}`, kubeconfigs);
          return [meta.id, meta.name];
        })
      ),
    [kubeconfigs]
  );
}

// Every context, then assigned clusters whose context no longer exists.
const clusterOptionsFor = (
  names: Map<string, string>,
  provider: backend.CostProvider | undefined
): ClusterOption[] => [
  ...[...names].map(([value, label]) => ({ value, label })),
  ...(provider?.clusterIds ?? [])
    .filter((id) => !names.has(id))
    .map((id) => ({ value: id, label: id })),
];

const describeProvider = (provider: backend.CostProvider) =>
  [CLOUD_LABELS[provider.cloud], METHOD_LABELS[provider.method], provider.profile]
    .filter(Boolean)
    .join(' · ');

/** What the list is doing: nothing, adding a provider, or editing one. */
type Editing = { kind: 'none' } | { kind: 'new' } | { kind: 'edit'; id: string };

interface ProviderRowProps {
  provider: backend.CostProvider;
  editing: Editing;
  reorder: ListReorder;
  clusterNames: Map<string, string>;
  onEdit: (id: string) => void;
  onDelete: (id: string) => void;
  editor: (provider: backend.CostProvider) => React.ReactNode;
}

function ProviderRow({
  provider,
  editing,
  reorder,
  clusterNames,
  onEdit,
  onDelete,
  editor,
}: ProviderRowProps) {
  const edited = editing.kind === 'edit' && editing.id === provider.id;
  const clusters = (provider.clusterIds ?? []).map((id) => clusterNames.get(id) ?? id).join(', ');
  return (
    <div
      className={listRowClassName(provider.id, reorder, {
        selected: edited,
        dimmed: editing.kind !== 'none' && !edited,
      })}
    >
      <ReorderHandle id={provider.id} name={provider.name} reorder={reorder} />
      {edited ? (
        editor(provider)
      ) : (
        <>
          <div className="cost-provider-summary">
            <span className="cost-provider-name">{provider.name}</span>
            <span className="cost-provider-detail">{describeProvider(provider)}</span>
            <span className="cost-provider-clusters" title={clusters}>
              {clusters}
            </span>
          </div>
          <button
            type="button"
            className="settings-list-action"
            onClick={() => onEdit(provider.id)}
            aria-label="Edit provider"
            title="Edit provider"
          >
            <EditIcon width={16} height={16} />
          </button>
          <button
            type="button"
            className="settings-list-action settings-list-action--delete"
            onClick={() => onDelete(provider.id)}
            aria-label="Delete provider"
            title="Delete provider"
          >
            <DeleteIcon width={16} height={16} />
          </button>
        </>
      )}
    </div>
  );
}

const deleteMessage = (provider: backend.CostProvider | undefined) =>
  provider?.clusterIds?.length
    ? `Delete "${provider.name}"? Its clusters will use the first provider for their cloud.`
    : `Delete "${provider?.name ?? 'this provider'}"?`;

export function CostProviders() {
  const { settings, current, readFailure, reload } = useCostProviderSettings();
  const clusterNames = useClusterNames();
  const [editing, setEditing] = useState<Editing>({ kind: 'none' });
  const [saving, setSaving] = useState(false);
  const [saveFailure, setSaveFailure] = useState<{ error: unknown } | null>(null);
  const [deleteId, setDeleteId] = useState<string | null>(null);
  const providers = settings?.providers ?? [];
  const clouds = settings?.clouds ?? [];

  const run = async (change: () => Promise<void>): Promise<boolean> => {
    setSaving(true);
    setSaveFailure(null);
    try {
      await change();
      reload();
      return true;
    } catch (error) {
      setSaveFailure({ error });
      return false;
    } finally {
      setSaving(false);
    }
  };
  const reorder = useListReorder(
    providers.map(({ id }) => id),
    (ids) => void run(() => reorderCostProviders(ids))
  );
  const save = async (request: backend.SaveCostProviderRequest) => {
    if (await run(() => saveCostProvider(request))) {
      setEditing({ kind: 'none' });
    }
  };
  const confirmDelete = async () => {
    if (deleteId && !saving) {
      await run(() => deleteCostProvider(deleteId));
      setDeleteId(null);
    }
  };
  const editor = (provider?: backend.CostProvider) => (
    <CostProviderEditor
      provider={provider}
      clouds={clouds}
      clusterOptions={clusterOptionsFor(clusterNames, provider)}
      saving={saving}
      onSave={(request) => void save(request)}
      onCancel={() => setEditing({ kind: 'none' })}
    />
  );

  return (
    <SettingRow
      title="Providers"
      help={
        <>
          Cost data reads prices with a provider for the cluster&apos;s cloud.
          <ul className="settings-help-list">
            <li>A provider assigned to a cluster is always used for it.</li>
            <li>Otherwise the first provider for the cluster&apos;s cloud is used.</li>
            <li>Use the drag handles to change order.</li>
            <li>Access keys are saved in the system credential store.</li>
          </ul>
        </>
      }
    >
      <div className="settings-list-section">
        <SettingsList loading={!settings && !readFailure} loadingText="Loading providers...">
          {providers.map((provider) => (
            <ProviderRow
              key={provider.id}
              provider={provider}
              editing={editing}
              reorder={reorder}
              clusterNames={clusterNames}
              onEdit={(id) => {
                setSaveFailure(null);
                setEditing({ kind: 'edit', id });
              }}
              onDelete={setDeleteId}
              editor={editor}
            />
          ))}
          {editing.kind === 'new' ? (
            <div className="setting-item setting-item-surface settings-list-row settings-list-row--new">
              <span className="settings-list-drag-handle settings-list-drag-handle--placeholder" />
              {editor()}
            </div>
          ) : (
            <button
              type="button"
              className="button generic settings-add-button"
              disabled={!current || clouds.length === 0}
              onClick={() => {
                setSaveFailure(null);
                setEditing({ kind: 'new' });
              }}
            >
              <PlusIcon width={12} height={12} />
              Add provider
            </button>
          )}
        </SettingsList>
        {readFailure ? (
          <div role="alert">
            <ErrorSurface
              kind="operational"
              error={readFailure.error}
              customMessage="Could not load cost providers."
            />
            <button className="button generic" type="button" onClick={reload}>
              Retry
            </button>
          </div>
        ) : null}
        {saveFailure ? (
          <p role="alert">
            <ErrorSurface
              kind="operational"
              error={saveFailure.error}
              customMessage="Could not update cost providers."
            />
          </p>
        ) : null}
      </div>
      <ConfirmationModal
        isOpen={deleteId !== null}
        title="Delete Cost Provider"
        message={deleteMessage(providers.find(({ id }) => id === deleteId))}
        confirmText="Confirm"
        confirmButtonClass="danger"
        busy={saving}
        onConfirm={() => void confirmDelete()}
        onCancel={() => setDeleteId(null)}
      />
    </SettingRow>
  );
}
