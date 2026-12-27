/**
 * frontend/src/ui/settings/sections/CostProviders.tsx
 *
 * Cost Data's providers, grouped by cloud. A cluster's costs use the provider
 * assigned to it; otherwise its cloud's default, the first provider of that
 * cloud in the saved list; otherwise none, and the cost views ask for one.
 * Providers are added and edited in their row, reordered within their cloud
 * by drag or the arrow keys, and deleted after confirmation.
 */

import { readCostProviders, requestAppState } from '@core/app-state-access';
import type { backend } from '@core/backend-api/models';
import {
  deleteCostProvider,
  onCostProvidersChanged,
  reorderCostProviders,
  saveCostProvider,
} from '@core/settings/costProviders';
import { useKubeconfigsByClusterId } from '@modules/kubernetes/config/KubeconfigContext';
import {
  clusterLabels,
  kubeconfigSelectionText,
} from '@modules/kubernetes/config/kubeconfigSelection';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import { DeleteIcon, EditIcon, PlusIcon } from '@shared/components/icons/SharedIcons';
import ConfirmationModal from '@shared/components/modals/ConfirmationModal';
import { StatusChip } from '@shared/components/StatusChip';
import { type ReactNode, useCallback, useEffect, useMemo, useState } from 'react';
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
  const kubeconfigs = useKubeconfigsByClusterId();
  return useMemo(() => {
    const selections = [...kubeconfigs.values()].map(kubeconfigSelectionText);
    const labels = [...clusterLabels(selections).values()];
    return new Map([...kubeconfigs.keys()].map((clusterId, index) => [clusterId, labels[index]]));
  }, [kubeconfigs]);
}

const clusterNameFor = (names: Map<string, string>, id: string): string =>
  names.get(id) ?? `Unavailable cluster (${id})`;

// Every context, then assigned clusters whose context no longer exists.
const clusterOptionsFor = (
  names: Map<string, string>,
  provider: backend.CostProvider | undefined
): ClusterOption[] => [
  ...[...names].map(([value, label]) => ({ value, label })),
  ...(provider?.clusterIds ?? [])
    .filter((id) => !names.has(id))
    .map((id) => ({ value: id, label: clusterNameFor(names, id) })),
];

/** Each cloud's providers in list order, so the first is the cloud's default. */
export function groupProvidersByCloud<P extends { cloud: string }>(
  providers: readonly P[],
  clouds: readonly P['cloud'][]
): { cloud: P['cloud']; providers: P[] }[] {
  return clouds
    .map((cloud) => ({
      cloud,
      providers: providers.filter((provider) => provider.cloud === cloud),
    }))
    .filter((group) => group.providers.length > 0);
}

/** The full list's order after one cloud is reordered: its providers keep their cloud's slots. */
export function reorderWithinCloud<P extends { id: string; cloud: string }>(
  providers: readonly P[],
  cloud: string,
  ids: readonly string[]
): string[] {
  let next = 0;
  return providers.map((provider) => {
    if (provider.cloud !== cloud) {
      return provider.id;
    }
    const id = ids[next] ?? provider.id;
    next += 1;
    return id;
  });
}

/** What the list is doing: nothing, adding a provider, or editing one. */
type Editing = { kind: 'none' } | { kind: 'new' } | { kind: 'edit'; id: string };

const ROW_CLASS = 'cost-provider-row';

function ProviderCard({
  provider,
  isDefault,
  clusterNames,
}: Readonly<{
  provider: backend.CostProvider;
  isDefault: boolean;
  clusterNames: Map<string, string>;
}>) {
  const clusters = (provider.clusterIds ?? []).map((id) => clusterNameFor(clusterNames, id));
  return (
    <div className="cost-provider-card">
      <div className="cost-provider-title">
        <span className="cost-provider-name">{provider.name}</span>
        {isDefault ? <StatusChip variant="info">Default</StatusChip> : null}
      </div>
      <dl className="cost-provider-facts">
        <dt>Credentials</dt>
        <dd>
          {METHOD_LABELS[provider.method]}
          {provider.profile ? (
            <span className="cost-provider-credential"> {provider.profile}</span>
          ) : null}
        </dd>
        {clusters.length > 0 ? (
          <>
            <dt>Clusters</dt>
            <dd className="cost-provider-clusters">
              {clusters.map((name) => (
                <span key={name} className="cost-provider-cluster" title={name}>
                  {name}
                </span>
              ))}
            </dd>
          </>
        ) : null}
      </dl>
    </div>
  );
}

interface ProviderRowProps {
  provider: backend.CostProvider;
  isDefault: boolean;
  editing: Editing;
  reorder: ListReorder;
  clusterNames: Map<string, string>;
  onEdit: (id: string) => void;
  onDelete: (id: string) => void;
  editor: (provider: backend.CostProvider) => ReactNode;
}

function ProviderRow({
  provider,
  isDefault,
  editing,
  reorder,
  clusterNames,
  onEdit,
  onDelete,
  editor,
}: Readonly<ProviderRowProps>) {
  const edited = editing.kind === 'edit' && editing.id === provider.id;
  return (
    <div
      className={`${listRowClassName(provider.id, reorder, {
        selected: edited,
        dimmed: editing.kind !== 'none' && !edited,
      })} ${ROW_CLASS}`}
    >
      <ReorderHandle id={provider.id} name={provider.name} reorder={reorder} />
      {edited ? (
        editor(provider)
      ) : (
        <>
          <ProviderCard provider={provider} isDefault={isDefault} clusterNames={clusterNames} />
          <button
            type="button"
            className="settings-list-action"
            data-row-editor-opener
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

type GroupRowProps = Omit<ProviderRowProps, 'provider' | 'isDefault' | 'reorder'>;

/** One cloud's providers; its rows reorder among themselves. */
function ProviderGroup({
  cloud,
  providers,
  onReorder,
  ...rowProps
}: GroupRowProps & {
  cloud: backend.CostCloud;
  providers: backend.CostProvider[];
  onReorder: (ids: string[]) => void;
}) {
  const reorder = useListReorder(
    providers.map(({ id }) => id),
    onReorder
  );
  const label = CLOUD_LABELS[cloud];
  return (
    <section className="cost-provider-group" aria-label={`${label} providers`}>
      <div className="cost-provider-group-title">
        {label}
        <span className="cost-provider-group-note">
          Unassigned {label} clusters use the default.
        </span>
      </div>
      <div className="settings-list">
        {providers.map((provider, index) => (
          <ProviderRow
            key={provider.id}
            provider={provider}
            isDefault={index === 0}
            reorder={reorder}
            {...rowProps}
          />
        ))}
      </div>
    </section>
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
  const groups = groupProvidersByCloud(
    providers,
    clouds.map(({ cloud }) => cloud)
  );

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
          Cost calculation requires authentication to your cloud provider to fetch pricing data.
          <ul className="settings-help-list">
            <li>An auth provider may be assigned to specific clusters.</li>
            <li>
              Unassigned clusters use the Default provider. The default is the first provider in the
              list. Drag and drop to reorder.
            </li>
            <li>Secret data such as API keys are saved in the OS default credential store.</li>
          </ul>
        </>
      }
    >
      <div className="settings-list-section">
        <SettingsList loading={!settings && !readFailure} loadingText="Loading providers...">
          {groups.map((group) => (
            <ProviderGroup
              key={group.cloud}
              cloud={group.cloud}
              providers={group.providers}
              onReorder={(ids) =>
                void run(() =>
                  reorderCostProviders(reorderWithinCloud(providers, group.cloud, ids))
                )
              }
              editing={editing}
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
            <div
              className={`setting-item setting-item-surface settings-list-row settings-list-row--new ${ROW_CLASS}`}
            >
              <span className="settings-list-drag-handle settings-list-drag-handle--placeholder" />
              {editor()}
            </div>
          ) : (
            <button
              type="button"
              className="button generic settings-add-button"
              data-row-editor-opener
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
