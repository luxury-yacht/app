import type { backend } from '@core/backend-api/models';
import { addAWSAccessKeyProfile, addAWSProfile } from '@core/settings/awsProfiles';
import { type FormEvent, useId, useState } from 'react';
import { SettingRow, SettingsChoiceButtons } from './SettingsControls';

const AUTH_METHODS = [
  { value: 'profile', label: 'AWS profile' },
  { value: 'access-key', label: 'Access key' },
] as const;

const EMPTY_KEY = { accessKeyId: '', secretAccessKey: '', sessionToken: '' };

function AccessKeyFields({
  id,
  keyFields,
  setKeyFields,
  disabled,
}: {
  id: string;
  keyFields: typeof EMPTY_KEY;
  setKeyFields: (value: typeof EMPTY_KEY) => void;
  disabled: boolean;
}) {
  const fields = [
    { key: 'accessKeyId', label: 'Access key ID', type: 'text' },
    { key: 'secretAccessKey', label: 'Secret access key', type: 'password' },
    {
      key: 'sessionToken',
      label: 'Session token',
      type: 'password',
      help: 'Optional for temporary credentials.',
    },
  ] as const;
  return fields.map(({ key, label, type, ...options }) => (
    <SettingRow
      key={key}
      title={label}
      controlId={`${id}-${key}`}
      help={'help' in options ? options.help : undefined}
    >
      <input
        id={`${id}-${key}`}
        type={type}
        value={keyFields[key]}
        disabled={disabled}
        autoComplete={type === 'password' ? 'new-password' : 'off'}
        onChange={(event) => setKeyFields({ ...keyFields, [key]: event.target.value })}
      />
    </SettingRow>
  ));
}

export function AddAWSProvider({
  disabled,
  profiles,
  save,
}: {
  disabled: boolean;
  profiles: backend.AWSProfileEntry[];
  save: (change: () => Promise<void>) => Promise<void>;
}) {
  const id = useId();
  const [method, setMethod] = useState<(typeof AUTH_METHODS)[number]['value']>('profile');
  const [draft, setDraft] = useState('');
  const [keyFields, setKeyFields] = useState(EMPTY_KEY);
  const keyAuth = method === 'access-key';
  const name = draft.trim();
  const hasKeys = Boolean(keyFields.accessKeyId.trim() && keyFields.secretAccessKey.trim());
  const canAdd =
    !disabled &&
    !!name &&
    (!keyAuth || hasKeys) &&
    !profiles.some((profile) => profile.name === name);

  const add = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (canAdd) {
      void save(async () => {
        if (keyAuth) {
          await addAWSAccessKeyProfile({ name, ...keyFields });
        } else {
          await addAWSProfile(name);
        }
        setDraft('');
        setKeyFields(EMPTY_KEY);
      });
    }
  };

  return (
    <form onSubmit={add}>
      <SettingRow title="Authentication" help={undefined}>
        <SettingsChoiceButtons
          value={method}
          options={AUTH_METHODS}
          onChange={setMethod}
          ariaLabel="AWS authentication"
          disabled={disabled}
        />
      </SettingRow>
      <SettingRow
        title={keyAuth ? 'Provider name' : 'AWS profile name'}
        controlId={id}
        help={
          keyAuth
            ? 'Access keys are saved in the system credential store.'
            : 'Add a named profile from your AWS configuration.'
        }
      >
        <input
          id={id}
          type="text"
          value={draft}
          disabled={disabled}
          onChange={(event) => setDraft(event.target.value)}
        />
        {!keyAuth && (
          <button type="submit" className="button generic" disabled={!canAdd}>
            Add provider
          </button>
        )}
      </SettingRow>
      {keyAuth ? (
        <>
          <AccessKeyFields
            id={id}
            keyFields={keyFields}
            setKeyFields={setKeyFields}
            disabled={disabled}
          />
          <button type="submit" className="button generic" disabled={!canAdd}>
            Add provider
          </button>
        </>
      ) : null}
    </form>
  );
}
