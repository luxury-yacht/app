/**
 * frontend/src/ui/settings/sections/CostProviderEditor.tsx
 *
 * A cost provider's row editor: its name, cloud, kind of credentials and
 * their fields, and the clusters that always use it. The backend lists
 * each cloud's methods; an edit leaves a saved access key or API key alone
 * unless a new one is typed. Azure's public prices need no credentials, so
 * that method has no fields.
 */

import { backend } from '@core/backend-api/models';
import { Dropdown } from '@shared/components/dropdowns/Dropdown';
import { CheckIcon, CloseIcon } from '@shared/components/icons/SharedIcons';
import SegmentedButton from '@shared/components/SegmentedButton';
import { assertNever } from '@shared/utils/assertNever';
import {
  type Dispatch,
  type KeyboardEvent as ReactKeyboardEvent,
  type Ref,
  type SetStateAction,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react';
import { handleRowEditorKeyDown, useRowEditor } from './SettingsReorderList';

const PROFILE = backend.CostProviderMethod.CostProviderMethodAWSProfile;
const ACCESS_KEY = backend.CostProviderMethod.CostProviderMethodAWSAccessKey;
const PUBLIC = backend.CostProviderMethod.CostProviderMethodAzurePublic;
const API_KEY = backend.CostProviderMethod.CostProviderMethodGCPAPIKey;

// The generated enums include an empty value the backend never saves.
export const CLOUD_LABELS: Record<backend.CostCloud, string> = {
  [backend.CostCloud.CostCloudAWS]: 'AWS',
  [backend.CostCloud.CostCloudAzure]: 'Azure',
  [backend.CostCloud.CostCloudGCP]: 'GCP',
  [backend.CostCloud.$zero]: '',
};

export const METHOD_LABELS: Record<backend.CostProviderMethod, string> = {
  [PROFILE]: 'AWS profile',
  [ACCESS_KEY]: 'Access key',
  [PUBLIC]: 'Public',
  [API_KEY]: 'API key',
  [backend.CostProviderMethod.$zero]: '',
};

export interface ClusterOption {
  value: string;
  label: string;
}

interface ProviderDraft {
  name: string;
  cloud: backend.CostCloud;
  method: backend.CostProviderMethod;
  profile: string;
  accessKey: backend.CostProviderAccessKey;
  apiKey: string;
  clusterIds: string[];
}

type SetDraft = Dispatch<SetStateAction<ProviderDraft>>;
type FieldKeyDown = (event: ReactKeyboardEvent<HTMLInputElement>) => void;

const EMPTY_KEY: backend.CostProviderAccessKey = {
  accessKeyId: '',
  secretAccessKey: '',
  sessionToken: '',
};

const draftFor = (
  provider: backend.CostProvider | undefined,
  clouds: backend.CostCloudMethods[]
): ProviderDraft =>
  provider
    ? {
        name: provider.name,
        cloud: provider.cloud,
        method: provider.method,
        profile: provider.profile ?? '',
        accessKey: EMPTY_KEY,
        apiKey: '',
        clusterIds: provider.clusterIds ?? [],
      }
    : {
        name: '',
        cloud: clouds[0]?.cloud ?? backend.CostCloud.CostCloudAWS,
        method: clouds[0]?.methods?.[0] ?? PROFILE,
        profile: '',
        accessKey: EMPTY_KEY,
        apiKey: '',
        clusterIds: [],
      };

// Whether the draft types a key for its method.
const keyTyped = ({ method, accessKey, apiKey }: ProviderDraft) =>
  method === API_KEY
    ? Boolean(apiKey)
    : Boolean(accessKey.accessKeyId || accessKey.secretAccessKey || accessKey.sessionToken);

// An edit that keeps a key-storing method and types no key keeps the saved key.
const keepsSavedKey = (provider: backend.CostProvider | undefined, draft: ProviderDraft) =>
  provider?.method === draft.method &&
  (draft.method === ACCESS_KEY || draft.method === API_KEY) &&
  !keyTyped(draft);

const methodReady = (provider: backend.CostProvider | undefined, draft: ProviderDraft) => {
  switch (draft.method) {
    case PROFILE:
      return Boolean(draft.profile.trim());
    case ACCESS_KEY:
      return (
        keepsSavedKey(provider, draft) ||
        Boolean(draft.accessKey.accessKeyId.trim() && draft.accessKey.secretAccessKey.trim())
      );
    case API_KEY:
      return keepsSavedKey(provider, draft) || Boolean(draft.apiKey.trim());
    case PUBLIC:
      return true;
    case backend.CostProviderMethod.$zero:
      return false;
    default:
      return assertNever(draft.method);
  }
};

const requestFor = (
  provider: backend.CostProvider | undefined,
  draft: ProviderDraft
): backend.SaveCostProviderRequest => ({
  id: provider?.id ?? '',
  name: draft.name.trim(),
  cloud: draft.cloud,
  method: draft.method,
  profile: draft.method === PROFILE ? draft.profile.trim() : '',
  ...(draft.method === ACCESS_KEY && keyTyped(draft) ? { accessKey: draft.accessKey } : {}),
  ...(draft.method === API_KEY && keyTyped(draft) ? { apiKey: draft.apiKey } : {}),
  clusterIds: draft.clusterIds,
});

function TextField({
  id,
  label,
  value,
  onChange,
  onKeyDown,
  secret = false,
  placeholder,
  inputRef,
}: Readonly<{
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  onKeyDown: FieldKeyDown;
  secret?: boolean;
  placeholder?: string;
  inputRef?: Ref<HTMLInputElement>;
}>) {
  return (
    <>
      <label htmlFor={id}>{label}</label>
      <input
        ref={inputRef}
        id={id}
        className="settings-list-input"
        type={secret ? 'password' : 'text'}
        autoComplete={secret ? 'new-password' : 'off'}
        value={value}
        placeholder={placeholder}
        onChange={(event) => onChange(event.target.value)}
        onKeyDown={onKeyDown}
      />
    </>
  );
}

const ACCESS_KEY_FIELDS = [
  { key: 'accessKeyId', label: 'Access key ID', secret: false, optional: false },
  { key: 'secretAccessKey', label: 'Secret access key', secret: true, optional: false },
  { key: 'sessionToken', label: 'Session token', secret: true, optional: true },
] as const;

/** An access-key field's hint: a saved key it keeps when left empty, or that it is optional. */
function accessKeyPlaceholder(keepsKey: boolean, optional: boolean) {
  if (keepsKey) {
    return 'Saved';
  }
  return optional ? 'Optional' : undefined;
}

/** The fields for the draft's kind of credentials. */
function MethodFields({
  idPrefix,
  draft,
  setDraft,
  keepsKey,
  onKeyDown,
}: Readonly<{
  idPrefix: string;
  draft: ProviderDraft;
  setDraft: SetDraft;
  keepsKey: boolean;
  onKeyDown: FieldKeyDown;
}>) {
  switch (draft.method) {
    case PROFILE:
      return (
        <TextField
          id={`${idPrefix}-profile`}
          label="AWS profile"
          value={draft.profile}
          onChange={(profile) => setDraft((current) => ({ ...current, profile }))}
          onKeyDown={onKeyDown}
        />
      );
    case ACCESS_KEY:
      return ACCESS_KEY_FIELDS.map(({ key, label, secret, optional }) => (
        <TextField
          key={key}
          id={`${idPrefix}-${key}`}
          label={label}
          secret={secret}
          value={draft.accessKey[key] ?? ''}
          // Left empty, an edited provider keeps its saved key.
          placeholder={accessKeyPlaceholder(keepsKey, optional)}
          onChange={(value) =>
            setDraft((current) => ({
              ...current,
              accessKey: { ...current.accessKey, [key]: value },
            }))
          }
          onKeyDown={onKeyDown}
        />
      ));
    case API_KEY:
      return (
        <TextField
          id={`${idPrefix}-api-key`}
          label="API key"
          secret
          value={draft.apiKey}
          // Left empty, an edited provider keeps its saved key.
          placeholder={keepsKey ? 'Saved' : undefined}
          onChange={(apiKey) => setDraft((current) => ({ ...current, apiKey }))}
          onKeyDown={onKeyDown}
        />
      );
    case PUBLIC:
    case backend.CostProviderMethod.$zero:
      return null;
    default:
      return assertNever(draft.method);
  }
}

export function CostProviderEditor({
  provider,
  clouds,
  clusterOptions,
  saving,
  onSave,
  onCancel,
}: Readonly<{
  /** The provider being edited; none adds one. */
  provider?: backend.CostProvider;
  clouds: backend.CostCloudMethods[];
  clusterOptions: ClusterOption[];
  saving: boolean;
  onSave: (request: backend.SaveCostProviderRequest) => void;
  onCancel: () => void;
}>) {
  const idPrefix = useId();
  const nameRef = useRef<HTMLInputElement>(null);
  const fieldsRef = useRowEditor(onCancel);
  const [draft, setDraft] = useState(() => draftFor(provider, clouds));
  const ready = Boolean(draft.name.trim()) && methodReady(provider, draft);
  const methods = clouds.find(({ cloud }) => cloud === draft.cloud)?.methods ?? [];
  const save = () => {
    if (ready && !saving) {
      onSave(requestFor(provider, draft));
    }
  };
  const onKeyDown: FieldKeyDown = (event) => handleRowEditorKeyDown(event, save);
  const chooseCloud = (value: string | string[]) => {
    const next = clouds.find(({ cloud }) => cloud === value);
    if (next && next.cloud !== draft.cloud) {
      setDraft((current) => ({
        ...current,
        cloud: next.cloud,
        method: next.methods?.[0] ?? current.method,
      }));
    }
  };

  useEffect(() => nameRef.current?.focus(), []);

  return (
    <>
      <div ref={fieldsRef} className="cost-provider-fields">
        <TextField
          id={`${idPrefix}-name`}
          label="Name"
          value={draft.name}
          inputRef={nameRef}
          onChange={(name) => setDraft((current) => ({ ...current, name }))}
          onKeyDown={onKeyDown}
        />
        <span>Cloud</span>
        <Dropdown
          ariaLabel="Cloud"
          value={draft.cloud}
          options={clouds.map(({ cloud }) => ({ value: cloud, label: CLOUD_LABELS[cloud] }))}
          onChange={chooseCloud}
        />
        <span>Credentials</span>
        <SegmentedButton
          ariaLabel="Credentials"
          value={draft.method}
          options={methods.map((method) => ({ value: method, label: METHOD_LABELS[method] }))}
          onChange={(method) => setDraft((current) => ({ ...current, method }))}
        />
        <MethodFields
          idPrefix={idPrefix}
          draft={draft}
          setDraft={setDraft}
          keepsKey={provider?.method === draft.method}
          onKeyDown={onKeyDown}
        />
        <span>Clusters</span>
        <Dropdown
          ariaLabel="Clusters"
          className="cost-provider-clusters-dropdown"
          multiple
          placeholder="None"
          value={draft.clusterIds}
          options={clusterOptions}
          onChange={(value) =>
            setDraft((current) => ({ ...current, clusterIds: Array.isArray(value) ? value : [] }))
          }
        />
      </div>
      <button
        type="button"
        className="settings-list-action"
        onClick={save}
        disabled={!ready || saving}
        aria-label="Save provider"
        title="Save provider"
      >
        <CheckIcon width={16} height={16} />
      </button>
      <button
        type="button"
        className="settings-list-action"
        onClick={onCancel}
        aria-label="Cancel"
        title="Cancel"
      >
        <CloseIcon width={14} height={14} />
      </button>
    </>
  );
}
