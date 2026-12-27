/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/ClusterResourceOverview.test.tsx
 *
 * Renders the cluster-scoped config kinds through the descriptor-driven OverviewRenderer (X1).
 * Fixtures are DTO-shaped (raw backend field names) rather than the flattened props the legacy
 * ClusterResourceOverview component consumed.
 */

import type { admission } from '@core/backend-api/models';
import type React from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import {
  crdDescriptor,
  ingressClassDescriptor,
  mutatingWebhookDescriptor,
  namespaceDescriptor,
  validatingWebhookDescriptor,
} from './descriptors/clusterresource';
import { OverviewRenderer } from './OverviewRenderer';
import type { OverviewDescriptor } from './schema';

const app = installAppStateHarness();

type DeepPartial<T> = T extends (...args: never[]) => unknown
  ? T
  : T extends readonly (infer Item)[]
    ? DeepPartial<Item>[]
    : T extends object
      ? { [Key in keyof T]?: DeepPartial<T[Key]> }
      : T;

vi.mock('@shared/components/kubernetes/ResourceHeader', () => ({
  ResourceHeader: (props: { kind: string; name: string }) => (
    <div data-testid="resource-header">
      {props.kind}:{props.name}
    </div>
  ),
}));

vi.mock('@shared/components/kubernetes/ResourceStatus', () => ({
  ResourceStatus: (props: { status?: string }) => (
    <div data-testid="resource-status">{props.status}</div>
  ),
}));

vi.mock('@shared/components/ObjectPanelLink', () => ({
  ObjectPanelLink: ({ children }: React.PropsWithChildren) => <a href="/object">{children}</a>,
}));

vi.mock('@shared/components/Tooltip', () => ({
  __esModule: true,
  default: ({ children }: React.PropsWithChildren) => <>{children}</>,
}));

const getValueForLabel = (container: HTMLElement, label: string) => {
  const labelElement = Array.from(container.querySelectorAll<HTMLElement>('.overview-label')).find(
    (el) => el.textContent?.trim() === label
  );
  return labelElement?.parentElement?.querySelector<HTMLElement>('.overview-value') ?? null;
};

describe('ClusterResourceOverview', () => {
  let view: MountedApp;
  let dev: TestCluster;
  let container: HTMLElement;

  const renderOverview = async <T,>(descriptor: OverviewDescriptor<T>, fixture: DeepPartial<T>) => {
    const data = fixture as T;
    await view.show(
      <OverviewRenderer<T>
        descriptor={descriptor}
        data={data}
        context={{ clusterId: dev.clusterId, clusterName: dev.clusterName }}
      />
    );
  };

  beforeEach(async () => {
    dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['default', 'team', 'prod', 'infra']);
    view = await app.render(null);
    container = view.container;
  });

  it('renders namespace workload summary and status', async () => {
    await renderOverview(namespaceDescriptor, {
      kind: 'Namespace',
      name: 'prod',
      status: 'Active',
      hasWorkloads: true,
    });

    expect(container.textContent).toContain('Active');
    expect(getValueForLabel(container, 'Has Workloads')?.textContent).toBe('Yes');
  });

  it('projects CRD versions and their deprecation state', async () => {
    // Realistic multi-version shape: v1 is the primary (storage) version,
    // v1beta1 is served-only, v1alpha1 is served but deprecated.
    await renderOverview(crdDescriptor, {
      kind: 'CustomResourceDefinition',
      name: 'widgets.example.com',
      group: 'example.com',
      scope: 'Namespaced',
      versions: [
        { name: 'v1', served: true, storage: true },
        { name: 'v1beta1', served: true, storage: false },
        { name: 'v1alpha1', served: true, storage: false, deprecated: true },
      ],
      names: { kind: 'Widget', plural: 'widgets' },
      labels: { team: 'platform' },
      annotations: { owner: 'crd-admins' },
    });

    expect(getValueForLabel(container, 'Group')?.textContent).toBe('example.com');

    const versionsCell = getValueForLabel(container, 'Versions');
    expect(versionsCell).toBeTruthy();
    // Primary first (bare name), then non-primary in input order.
    const rows = Array.from(versionsCell?.querySelectorAll<HTMLDivElement>('div > div') ?? []);
    expect(rows.length).toBe(3);
    expect(rows[0].textContent).toBe('v1');
    // v1beta1 has no flags: the row is just the version name, no parens.
    expect(rows[1].textContent).toBe('v1beta1');
    expect(rows[2].textContent).toContain('v1alpha1');
    expect(rows[2].textContent).toContain('deprecated');

    expect(getValueForLabel(container, 'Plural')?.textContent).toBe('widgets');
    expect(container.textContent).toContain('platform');
    expect(container.textContent).toContain('crd-admins');
  });

  it('hoists the primary version to the top regardless of spec order', async () => {
    // Non-primary versions first in the input; primary in the middle.
    // The UI should reorder so the primary renders at the top while the
    // relative order of the non-primary versions is preserved.
    await renderOverview(crdDescriptor, {
      kind: 'CustomResourceDefinition',
      name: 'hoist.example.com',
      group: 'example.com',
      scope: 'Namespaced',
      versions: [
        { name: 'v1alpha1', served: true, storage: false, deprecated: true },
        { name: 'v1beta1', served: true, storage: false },
        { name: 'v1', served: true, storage: true }, // primary — was last, should render first
        { name: 'v2alpha1', served: true, storage: false },
      ],
      names: { kind: 'Hoist', plural: 'hoists' },
    });

    const versionsCell = getValueForLabel(container, 'Versions');
    const rows = Array.from(versionsCell?.querySelectorAll<HTMLDivElement>('div > div') ?? []);
    expect(rows.length).toBe(4);

    // Primary row is first, rendered as just the bare version name.
    expect(rows[0].textContent).toBe('v1');

    // Non-primary versions retain their original order.
    expect(rows[1].textContent).toContain('v1alpha1');
    expect(rows[2].textContent).toBe('v1beta1');
    expect(rows[3].textContent).toBe('v2alpha1');
  });

  it('flags a version that is defined but not currently served', async () => {
    // Rare/transient state: a version that has been removed from the
    // served set during a migration but still appears in spec.versions.
    await renderOverview(crdDescriptor, {
      kind: 'CustomResourceDefinition',
      name: 'legacy.example.com',
      group: 'example.com',
      scope: 'Namespaced',
      versions: [
        { name: 'v1', served: true, storage: true },
        { name: 'v1alpha1', served: false, storage: false },
      ],
      names: { kind: 'Legacy', plural: 'legacies' },
    });

    const versionsCell = getValueForLabel(container, 'Versions');
    const rows = Array.from(versionsCell?.querySelectorAll<HTMLDivElement>('div > div') ?? []);
    expect(rows.length).toBe(2);
    expect(rows[0].textContent).toBe('v1');
    expect(rows[1].textContent).toContain('v1alpha1');
    expect(rows[1].textContent).toContain('not served');
  });

  it('preserves both not-served and deprecated warnings for a retiring version', async () => {
    await renderOverview(crdDescriptor, {
      kind: 'CustomResourceDefinition',
      name: 'retiring.example.com',
      group: 'example.com',
      scope: 'Namespaced',
      versions: [
        { name: 'v1', served: true, storage: true },
        { name: 'v1alpha1', served: false, storage: false, deprecated: true },
      ],
      names: { kind: 'Retiring', plural: 'retirings' },
    });

    const versionsCell = getValueForLabel(container, 'Versions');
    const rows = Array.from(versionsCell?.querySelectorAll<HTMLDivElement>('div > div') ?? []);
    expect(rows.length).toBe(2);
    expect(rows[0].textContent).toBe('v1');
    expect(rows[1].textContent).toContain('v1alpha1');
    expect(rows[1].textContent).toContain('not served');
    expect(rows[1].textContent).toContain('deprecated');
  });

  it('hides the Versions row when the list is empty', async () => {
    // Defensive: a malformed or partially-loaded CRD with no versions
    // should not crash or show "undefined". OverviewItem collapses rows
    // whose value is undefined/null, so the Versions row is absent
    // entirely rather than showing a stray placeholder.
    await renderOverview(crdDescriptor, {
      kind: 'CustomResourceDefinition',
      name: 'empty.example.com',
      group: 'example.com',
      scope: 'Namespaced',
      versions: [],
      names: { kind: 'Empty', plural: 'empties' },
    });

    expect(getValueForLabel(container, 'Versions')).toBeNull();
    // Other CRD fields still render normally.
    expect(getValueForLabel(container, 'Group')?.textContent).toBe('example.com');
    expect(getValueForLabel(container, 'Scope')?.textContent).toBe('Namespaced');
  });

  describe('webhook configurations', () => {
    // Each webhook is a card; a row's value is one line per listed item, or its text.
    const webhookRows = (name: string): Record<string, string | string[]> => {
      const card = Array.from(container.querySelectorAll<HTMLElement>('.overview-card')).find(
        (element) => element.querySelector('.overview-card-title')?.textContent === name
      );
      return Object.fromEntries(
        Array.from(card?.querySelectorAll<HTMLElement>('.overview-item') ?? []).map((row) => {
          const value = row.querySelector<HTMLElement>('.overview-value');
          const items = Array.from(value?.querySelectorAll('.overview-ref-item') ?? []);
          return [
            row.querySelector('.overview-label')?.textContent ?? '',
            items.length ? items.map((item) => item.textContent ?? '') : (value?.textContent ?? ''),
          ];
        })
      );
    };

    it('says what each webhook checks, where, what it calls and what happens if that fails', async () => {
      await renderOverview(mutatingWebhookDescriptor, {
        kind: 'MutatingWebhookConfiguration',
        name: 'policy-webhooks',
        webhooks: [
          {
            name: 'pods.policy.example.com',
            clientConfig: { service: { namespace: 'policy', name: 'policy-webhook' } },
            rules: [
              { apiGroups: [''], resources: ['pods'], operations: ['UPDATE', 'CREATE'] },
              { apiGroups: ['apps'], resources: ['deployments'], operations: ['CREATE', 'UPDATE'] },
              { apiGroups: [''], resources: ['secrets'], operations: ['DELETE'] },
            ],
            failurePolicy: 'Fail',
            timeoutSeconds: 10,
            namespaceSelector: {
              matchLabels: { tier: 'gold' },
              matchExpressions: [{ key: 'env', operator: 'NotIn', values: ['dev', 'test'] }],
            },
            objectSelector: { matchLabels: { app: 'web' } },
          },
          {
            name: 'audit.policy.example.com',
            clientConfig: { url: 'https://audit.example.com/validate' },
            rules: [{ apiGroups: [''], resources: ['services'], operations: ['*'] }],
            failurePolicy: 'Ignore',
            timeoutSeconds: 5,
            namespaceSelector: {},
            objectSelector: {},
          },
        ],
      });

      expect(webhookRows('pods.policy.example.com')).toEqual({
        'On Create, Update': ['pods', 'deployments.apps'],
        'On Delete': ['secrets'],
        Namespaces: ['tier=gold', 'env NotIn dev, test'],
        Objects: ['app=web'],
        Calls: 'policy-webhook in policy',
        'If It Fails': 'Request is rejected',
        Timeout: '10s',
      });
      // An empty filter excludes nothing.
      expect(webhookRows('audit.policy.example.com')).toEqual({
        'On Any Operation': ['services'],
        Namespaces: ['All namespaces'],
        Calls: 'https://audit.example.com/validate',
        'If It Fails': 'Request is allowed',
        Timeout: '5s',
      });
    });

    it('names wildcard and subresource rules without narrowing or widening them', async () => {
      await renderOverview(validatingWebhookDescriptor, {
        kind: 'ValidatingWebhookConfiguration',
        name: 'wildcards',
        webhooks: [
          {
            name: 'wildcards.example.com',
            clientConfig: { url: 'https://example.com' },
            rules: [
              { apiGroups: ['*'], resources: ['*'], operations: ['CREATE'] },
              { apiGroups: ['*'], resources: ['*/*', 'widgets'], operations: ['UPDATE'] },
              { apiGroups: ['', 'apps'], resources: ['*'], operations: ['DELETE'] },
              { apiGroups: ['apps'], resources: ['deployments/scale'], operations: ['CONNECT'] },
              { apiGroups: [''], resources: ['pods/exec', 'pods/exec'], operations: ['CONNECT'] },
              { apiGroups: ['apps'], resources: ['*/scale'], operations: ['CONNECT'] },
            ],
          },
        ],
      });

      expect(webhookRows('wildcards.example.com')).toEqual({
        'On Create': ['all resources'],
        'On Update': ['all resources and subresources', 'widgets in any API group'],
        'On Delete': ['all core resources', 'all apps resources'],
        'On Connect': ['deployments.apps/scale', 'pods/exec', '*.apps/scale'],
        Namespaces: ['All namespaces'],
        Calls: 'https://example.com',
      });
    });

    const renderRules = (webhook: DeepPartial<admission.WebhookDetails>) =>
      renderOverview(validatingWebhookDescriptor, {
        kind: 'ValidatingWebhookConfiguration',
        name: 'policy',
        webhooks: [{ name: 'policy', clientConfig: { url: 'https://example.com' }, ...webhook }],
      });

    it('says when a rule covers only namespaced or only cluster-scoped objects', async () => {
      await renderRules({
        rules: [
          { apiGroups: ['*'], resources: ['*'], operations: ['CREATE'], scope: 'Cluster' },
          { apiGroups: [''], resources: ['pods'], operations: ['CREATE'], scope: 'Namespaced' },
          { apiGroups: ['*'], resources: ['*'], operations: ['DELETE'], scope: 'Namespaced' },
          { apiGroups: ['*'], resources: ['*'], operations: ['UPDATE'], scope: '*' },
          // Neither can match: a Namespace is cluster-scoped and a Pod is not.
          {
            apiGroups: [''],
            resources: ['namespaces'],
            operations: ['CONNECT'],
            scope: 'Namespaced',
          },
          { apiGroups: [''], resources: ['pods'], operations: ['CONNECT'], scope: 'Cluster' },
        ],
      });

      expect(webhookRows('policy')).toMatchObject({
        'On Create': ['all resources (cluster-scoped only)', 'pods'],
        'On Delete': ['all resources (namespaced only)'],
        'On Update': ['all resources'],
        'On Connect': ['namespaces (namespaced only)', 'pods (cluster-scoped only)'],
      });
    });

    // The API server never skips a cluster-scoped object because of a namespace filter, and
    // matches a Namespace on its own labels. The note is left out only when nothing it could be
    // about is covered; a custom resource's scope is unknown here.
    it.each([
      { resources: ['clusterroles'], group: 'rbac.authorization.k8s.io', scope: '*', noted: true },
      { resources: ['priorityclasses'], group: 'scheduling.k8s.io', scope: '*', noted: true },
      { resources: ['widgets'], group: 'example.com', scope: '*', noted: true },
      { resources: ['*'], group: '*', scope: '*', noted: true },
      { resources: ['pods', 'nodes/proxy'], group: '', scope: '*', noted: true },
      { resources: ['*'], group: '*', scope: 'Namespaced', noted: false },
      { resources: ['pods', 'pods/exec'], group: '', scope: '*', noted: false },
      { resources: ['pods'], group: '', scope: 'Cluster', noted: false },
      { resources: ['namespaces/finalize'], group: '', scope: '*', noted: false },
      { resources: ['namespaces'], group: '*', scope: 'Cluster', noted: false },
    ])(
      'says what a namespace filter leaves out for $resources in scope $scope',
      async ({ resources, group, scope, noted }) => {
        await renderRules({
          rules: [
            { apiGroups: [''], resources: ['secrets'], operations: ['CREATE'], scope: '*' },
            { apiGroups: [group], resources, operations: ['CREATE'], scope },
          ],
          namespaceSelector: { matchLabels: { env: 'prod' } },
        });

        expect(webhookRows('policy').Namespaces).toEqual(
          noted
            ? ['env=prod', 'Any cluster-scoped objects are checked regardless, except Namespaces']
            : ['env=prod']
        );
      }
    );

    it.each([
      // Requests in other versions are converted and checked, unless the policy is Exact.
      { resource: 'cronjobs', versions: ['v1'], matchPolicy: 'Exact', limit: ' (v1 only)' },
      { resource: 'cronjobs', versions: ['v1'], matchPolicy: 'Equivalent', limit: '' },
      { resource: 'cronjobs', versions: ['*'], matchPolicy: 'Exact', limit: '' },
      // A resource not served in the listed version has nothing to convert to.
      { resource: '*', versions: ['v1'], matchPolicy: 'Equivalent', limit: ' (served in v1)' },
      { resource: '*', versions: ['*'], matchPolicy: 'Equivalent', limit: '' },
    ])(
      'says which API versions of $resource $versions are checked with $matchPolicy matching',
      async ({ resource, versions, matchPolicy, limit }) => {
        await renderRules({
          rules: [
            {
              apiGroups: ['batch'],
              apiVersions: versions,
              resources: [resource],
              operations: ['CREATE'],
            },
          ],
          matchPolicy,
        });

        const name = resource === '*' ? 'all batch resources' : 'cronjobs.batch';
        expect(webhookRows('policy')['On Create']).toEqual([`${name}${limit}`]);
      }
    );

    it('says a webhook without rules checks nothing', async () => {
      await renderRules({ rules: null, failurePolicy: 'Fail' });

      expect(webhookRows('policy').Checks).toBe('Nothing (no rules)');
    });

    it('shows the match conditions that make a webhook skip requests', async () => {
      await renderOverview(validatingWebhookDescriptor, {
        kind: 'ValidatingWebhookConfiguration',
        name: 'conditional',
        webhooks: [
          {
            name: 'conditional.example.com',
            clientConfig: { url: 'https://example.com' },
            rules: [{ apiGroups: ['*'], resources: ['*'], operations: ['CREATE'] }],
            matchConditions: [
              { name: 'skip-nodes', expression: '!("system:nodes" in request.userInfo.groups)' },
            ],
          },
        ],
      });

      expect(webhookRows('conditional.example.com')['Match Conditions']).toEqual([
        'skip-nodes: !("system:nodes" in request.userInfo.groups)',
      ]);
    });

    it('says when a configuration has no webhooks', async () => {
      await renderOverview(validatingWebhookDescriptor, {
        kind: 'ValidatingWebhookConfiguration',
        name: 'empty',
        webhooks: [],
      });

      expect(getValueForLabel(container, 'Webhooks')?.textContent).toBe('None');
    });
  });

  it('renders ingress class controller information', async () => {
    await renderOverview(ingressClassDescriptor, {
      kind: 'IngressClass',
      name: 'nginx',
      controller: 'k8s.io/ingress-nginx',
      isDefault: true,
      labels: { app: 'ingress' },
      annotations: { owner: 'platform' },
    });

    expect(getValueForLabel(container, 'Controller')?.textContent).toBe('k8s.io/ingress-nginx');
    const defaultRow = getValueForLabel(container, 'Default');
    expect(defaultRow?.textContent).toBe('True');
    expect(defaultRow?.querySelector('.status-chip--healthy')).toBeTruthy();
    expect(container.textContent).toContain('ingress');
    expect(container.textContent).toContain('platform');
  });

  it('renders the IngressClass parameters reference', async () => {
    await renderOverview(ingressClassDescriptor, {
      kind: 'IngressClass',
      name: 'nginx',
      controller: 'k8s.io/ingress-nginx',
      isDefault: false,
      parameters: {
        kind: 'IngressParameters',
        name: 'nginx-config',
        scope: 'Cluster',
      },
    });

    // CRD-backed parameter kinds can't build a strict object ref (no
    // apiVersion on the wire), so they render as plain text rather than as
    // a link.
    const params = getValueForLabel(container, 'Parameters');
    expect(params?.textContent).toContain('nginx-config');
    expect(params?.querySelector('a')).toBeNull();
  });

  it('does not link custom IngressClass parameters to a same-kind built-in object', async () => {
    for (const apiGroup of [undefined, 'custom.example.com']) {
      await renderOverview(ingressClassDescriptor, {
        kind: 'IngressClass',
        name: 'nginx',
        parameters: {
          apiGroup,
          kind: 'ConfigMap',
          name: 'nginx-config',
          scope: 'Namespace',
          namespace: 'config',
        },
      });
      const params = getValueForLabel(container, 'Parameters');
      expect(params?.textContent).toBe('ConfigMap/nginx-config');
      expect(Boolean(params?.querySelector('a'))).toBe(apiGroup === undefined);
    }
  });
});
