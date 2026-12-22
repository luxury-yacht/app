/**
 * frontend/src/ui/settings/sections/CostDataSection.test.tsx
 *
 * The Cost Data providers list: a provider is added and edited in its row,
 * with the clusters that always use it picked from the kubeconfig contexts;
 * an edit leaves the saved access key alone unless a new one is typed; the
 * list reorders from the keyboard (the order automatic matching searches);
 * a provider is deleted after confirmation, and a failed save keeps the
 * editor open with the reason. An Azure provider reads public prices and asks
 * for no credentials. Runs inside the production shell over the
 * faked backend (test-utils/appState).
 */

import { backend } from '@core/backend-api/models';
import { act } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';
import { installAppStateHarness, type MountedApp } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import CostDataSection from './CostDataSection';

const app = installAppStateHarness();
let view: MountedApp;
let providers: backend.CostProvider[];

const AWS = backend.CostCloud.CostCloudAWS;
const PROFILE = backend.CostProviderMethod.CostProviderMethodAWSProfile;
const ACCESS_KEY = backend.CostProviderMethod.CostProviderMethodAWSAccessKey;
const AZURE = backend.CostCloud.CostCloudAzure;
const PUBLIC = backend.CostProviderMethod.CostProviderMethodAzurePublic;
const GCP = backend.CostCloud.CostCloudGCP;
const API_KEY = backend.CostProviderMethod.CostProviderMethodGCPAPIKey;

const setInputValue = (input: HTMLInputElement, value: string) => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value);
  input.dispatchEvent(new Event('input', { bubbles: true }));
};

const click = async (target: HTMLElement) => {
  await act(async () => target.click());
  await app.settle();
};

const press = async (target: HTMLElement, key: string) => {
  await act(async () => {
    target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
  });
  await app.settle();
};

// Searches the whole document: dropdown menus and dialogs render outside the section.
const buttonWithText = (text: string) =>
  requireValue(
    [...document.body.querySelectorAll<HTMLButtonElement>('button')].find(
      (button) => button.textContent?.trim() === text
    ),
    `expected the ${text} button`
  );

const labeled = (label: string) =>
  requireValue(
    view.container.querySelector<HTMLElement>(`[aria-label="${label}"]`),
    `expected ${label}`
  );

const field = (label: string) =>
  requireValue(
    [...view.container.querySelectorAll<HTMLLabelElement>('label')].find(
      (element) => element.textContent === label
    )?.control,
    `expected the ${label} field`
  ) as HTMLInputElement;

const fill = async (values: Record<string, string>) => {
  await act(async () => {
    for (const [label, value] of Object.entries(values)) {
      setInputValue(field(label), value);
    }
  });
};

const providerRow = (name: string) =>
  requireValue(
    [...view.container.querySelectorAll<HTMLElement>('.settings-list-row')].find(
      (row) => row.querySelector('.cost-provider-name')?.textContent === name
    ),
    `expected the ${name} provider row`
  );

const rowNames = () =>
  [...view.container.querySelectorAll('.settings-list-row .cost-provider-name')].map(
    (name) => name.textContent
  );

// Providers marked as their cloud's default: the first of that cloud in the list.
const defaultNames = () =>
  [...view.container.querySelectorAll<HTMLElement>('.settings-list-row')]
    .filter((row) => row.querySelector('.status-chip')?.textContent === 'Default')
    .map((row) => row.querySelector('.cost-provider-name')?.textContent);

const chooseOption = async (control: string, label: string) => {
  await click(labeled(control));
  await click(
    requireValue(
      [...document.querySelectorAll<HTMLElement>('.dropdown-option')].find(
        (option) => option.textContent?.trim() === label
      ),
      `expected the ${label} option`
    )
  );
};

// The editor's labelled fields, which hold its credentials.
const editorFields = () =>
  [...view.container.querySelectorAll('.cost-provider-fields label')].map(
    (label) => label.textContent
  );

const toggleCluster = async (label: string) => {
  await click(labeled('Clusters'));
  await click(
    requireValue(
      [...document.querySelectorAll<HTMLElement>('.dropdown-option')].find(
        (option) => option.textContent?.trim() === label
      ),
      `expected the ${label} cluster option`
    )
  );
  await press(labeled('Clusters'), 'Escape');
};

const savedRequests = () => app.backend.calls('SaveCostProvider').map(([request]) => request);

beforeEach(async () => {
  providers = [];
  app.cluster({ name: 'prod', context: 'alpha', open: false });
  app.cluster({ name: 'staging', context: 'beta', open: false });
  app.cluster({ name: 'work', context: 'shared', open: false });
  app.cluster({ name: 'home', context: 'shared', open: false });
  app.backend.answer('GetCostProviders', () => ({
    providers: providers.map((provider) => ({ ...provider })),
    clouds: [
      { cloud: AWS, methods: [PROFILE, ACCESS_KEY] },
      { cloud: AZURE, methods: [PUBLIC] },
      { cloud: GCP, methods: [API_KEY] },
    ],
  }));
  app.backend.answer('SaveCostProvider', (request) => {
    const { accessKey: _accessKey, apiKey: _apiKey, ...fields } = request;
    const saved = { ...fields, id: request.id || `id-${request.name}` };
    const index = providers.findIndex((provider) => provider.id === saved.id);
    providers.splice(index < 0 ? providers.length : index, index < 0 ? 0 : 1, saved);
  });
  app.backend.answer('ReorderCostProviders', (ids) => {
    providers = (ids ?? []).map((id) =>
      requireValue(
        providers.find((p) => p.id === id),
        id
      )
    );
  });
  app.backend.answer('DeleteCostProvider', (id) => {
    providers = providers.filter((provider) => provider.id !== id);
  });
  view = await app.render(null);
  await view.show(<CostDataSection />);
  await app.settle();
});

describe('CostDataSection providers', () => {
  it('assigns the chosen one of two clusters that share a name', async () => {
    await click(buttonWithText('Add provider'));
    await fill({ Name: 'billing', 'AWS profile': 'billing-sso' });
    await toggleCluster('home:shared');
    await click(labeled('Save provider'));

    expect(savedRequests()[0]?.clusterIds).toEqual(['id-home-shared']);
  });

  it('adds providers in their rows, with the clusters that always use them', async () => {
    await click(buttonWithText('Add provider'));
    await fill({ Name: 'billing', 'AWS profile': 'billing-sso' });
    await toggleCluster('alpha');
    await click(labeled('Save provider'));

    await click(buttonWithText('Add provider'));
    await click(buttonWithText('Access key'));
    await fill({
      Name: 'keys',
      'Access key ID': 'fixture-id',
      'Secret access key': 'fixture-secret',
    });
    await click(labeled('Save provider'));

    expect(savedRequests()).toEqual([
      {
        id: '',
        name: 'billing',
        cloud: AWS,
        method: PROFILE,
        profile: 'billing-sso',
        clusterIds: ['id-prod-alpha'],
      },
      {
        id: '',
        name: 'keys',
        cloud: AWS,
        method: ACCESS_KEY,
        profile: '',
        accessKey: {
          accessKeyId: 'fixture-id',
          secretAccessKey: 'fixture-secret',
          sessionToken: '',
        },
        clusterIds: [],
      },
    ]);
    expect(rowNames()).toEqual(['billing', 'keys']);
    // A row names the clusters assigned to it by context.
    expect(providerRow('billing').textContent).toContain('alpha');
    expect(view.container.querySelector('input[type="password"]')).toBeNull();
  });

  it('adds an Azure provider that reads public prices with no credentials', async () => {
    await click(buttonWithText('Add provider'));
    await chooseOption('Cloud', 'Azure');
    // Public prices need no sign-in, so the editor asks only for a name.
    expect(editorFields()).toEqual(['Name']);
    await fill({ Name: 'public' });
    await toggleCluster('alpha');
    await click(labeled('Save provider'));

    expect(savedRequests()).toEqual([
      {
        id: '',
        name: 'public',
        cloud: AZURE,
        method: PUBLIC,
        profile: '',
        clusterIds: ['id-prod-alpha'],
      },
    ]);
    const group = labeled('Azure providers');
    expect(group.textContent).toContain('public');
    expect(providerRow('public').textContent).toContain('Public');
    expect(defaultNames()).toEqual(['public']);
  });

  it('adds a GCP provider with a masked API key, and keeps the saved key when an edit types none', async () => {
    await click(buttonWithText('Add provider'));
    await chooseOption('Cloud', 'GCP');
    expect(editorFields()).toEqual(['Name', 'API key']);
    expect(field('API key').type).toBe('password');
    await fill({ Name: 'pricing', 'API key': 'AIza-fixture-api-key' });
    await click(labeled('Save provider'));
    expect(savedRequests()).toEqual([
      {
        id: '',
        name: 'pricing',
        cloud: GCP,
        method: API_KEY,
        profile: '',
        apiKey: 'AIza-fixture-api-key',
        clusterIds: [],
      },
    ]);
    expect(labeled('GCP providers').textContent).toContain('pricing');
    expect(providerRow('pricing').textContent).toContain('API key');

    await click(
      requireValue(
        providerRow('pricing').querySelector<HTMLButtonElement>('[aria-label="Edit provider"]'),
        'expected the edit button'
      )
    );
    expect(field('API key').value).toBe('');
    await fill({ Name: 'pricing-renamed' });
    await click(labeled('Save provider'));
    expect(savedRequests()[1]).toEqual({
      id: 'id-pricing',
      name: 'pricing-renamed',
      cloud: GCP,
      method: API_KEY,
      profile: '',
      clusterIds: [],
    });
  });

  it('edits a provider without resending its saved access key, and cancels without saving', async () => {
    providers = [
      { id: 'keys', name: 'keys', cloud: AWS, method: ACCESS_KEY, clusterIds: ['id-removed'] },
    ];
    await view.show(<CostDataSection key="reloaded" />);
    await app.settle();
    // An assigned cluster whose context no longer exists is still listed.
    expect(providerRow('keys').textContent).toContain('id-removed');

    await click(
      requireValue(
        providerRow('keys').querySelector<HTMLButtonElement>('[aria-label="Edit provider"]'),
        'expected the edit button'
      )
    );
    expect(field('Secret access key').value).toBe('');
    await fill({ Name: 'keys-renamed' });
    await toggleCluster('beta');
    await click(labeled('Save provider'));
    expect(savedRequests()).toEqual([
      {
        id: 'keys',
        name: 'keys-renamed',
        cloud: AWS,
        method: ACCESS_KEY,
        profile: '',
        clusterIds: ['id-removed', 'id-staging-beta'],
      },
    ]);

    await click(
      requireValue(
        providerRow('keys-renamed').querySelector<HTMLButtonElement>(
          '[aria-label="Edit provider"]'
        ),
        'expected the edit button'
      )
    );
    await fill({ Name: 'do not save' });
    await press(field('Name'), 'Escape');
    expect(savedRequests()).toHaveLength(1);
    expect(rowNames()).toEqual(['keys-renamed']);
  });

  it('reorders providers from the keyboard, moving the default, and deletes one after confirmation', async () => {
    providers = [
      { id: 'one', name: 'one', cloud: AWS, method: PROFILE, profile: 'one', clusterIds: [] },
      { id: 'two', name: 'two', cloud: AWS, method: PROFILE, profile: 'two', clusterIds: [] },
    ];
    await view.show(<CostDataSection key="reloaded" />);
    await app.settle();
    expect(defaultNames()).toEqual(['one']);

    await press(labeled('Reorder two. Use Up and Down Arrow keys.'), 'ArrowUp');
    expect(app.backend.calls('ReorderCostProviders')).toEqual([[['two', 'one']]]);
    expect(rowNames()).toEqual(['two', 'one']);
    expect(defaultNames()).toEqual(['two']);
    // The first provider cannot move further up.
    await press(labeled('Reorder two. Use Up and Down Arrow keys.'), 'ArrowUp');
    expect(app.backend.calls('ReorderCostProviders')).toHaveLength(1);

    await click(
      requireValue(
        providerRow('one').querySelector<HTMLButtonElement>('[aria-label="Delete provider"]'),
        'expected the delete button'
      )
    );
    expect(app.backend.calls('DeleteCostProvider')).toEqual([]);
    await click(buttonWithText('Confirm'));
    expect(app.backend.calls('DeleteCostProvider')).toEqual([['one']]);
    expect(rowNames()).toEqual(['two']);
  });

  it('keeps the editor open with the reason when a save fails', async () => {
    app.backend.answer('SaveCostProvider', () => {
      throw new Error('cost provider "billing" is already saved');
    });
    await click(buttonWithText('Add provider'));
    await fill({ Name: 'billing', 'AWS profile': 'billing-sso' });
    await click(labeled('Save provider'));

    expect(view.container.querySelector('[role="alert"]')?.textContent).toContain('already saved');
    expect(field('Name').value).toBe('billing');
    expect(rowNames()).toEqual([]);
    // The reason is shown inline, which reports it once.
    expect(
      app.errors.take((record) => String(record.error).includes('already saved'))
    ).toHaveLength(1);
  });
});
