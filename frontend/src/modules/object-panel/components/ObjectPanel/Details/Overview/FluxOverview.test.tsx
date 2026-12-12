/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/FluxOverview.test.tsx
 *
 * Renders the Flux Kustomization, HelmRelease and source overviews through the resolved
 * descriptor, beside the Details tab's Flux sections, inside the real app shell; references open
 * their objects through the real panel owners. Only the backend and desktop runtime boundaries are faked (test-utils/appState).
 */

import { act } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { CustomResourceDetails, ResourceLink } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import { formatFullDate } from '@/utils/ageFormatter';
import FamilySections from '../FamilySections';
import { resolveOverviewDescriptor } from './descriptorRegistry';
import { OverviewRenderer } from './OverviewRenderer';

const app = installAppStateHarness();

vi.mock('@shared/components/kubernetes/ResourceHeader', () => ({ ResourceHeader: () => null }));
vi.mock('@shared/components/kubernetes/ResourceMetadata', () => ({ ResourceMetadata: () => null }));

const item = (scope: ParentNode, label: string) =>
  [...scope.querySelectorAll('.overview-item')].find(
    (row) => row.querySelector('.overview-label')?.textContent === label
  );
const rowValue = (scope: ParentNode, label: string) =>
  item(scope, label)?.querySelector('.overview-value')?.textContent;
// Each chip in a row as [text, variant], e.g. ['Active', 'healthy'].
const rowChips = (scope: ParentNode, label: string) =>
  [...(item(scope, label)?.querySelectorAll('.status-chip') ?? [])].map((chip) => [
    chip.textContent,
    [...chip.classList]
      .find((name) => name.startsWith('status-chip--'))
      ?.slice('status-chip--'.length),
  ]);

describe('Flux overview', () => {
  let view: MountedApp;
  let dev: TestCluster;

  const link = (group: string, kind: string, resource: string, name: string): ResourceLink => ({
    ref: {
      clusterId: dev.clusterId,
      group,
      version: 'v1',
      kind,
      resource,
      namespace: 'flux-system',
      name,
    },
  });
  const details = (
    group: string,
    kind: string,
    flux: CustomResourceDetails['flux']
  ): CustomResourceDetails => ({
    ref: {
      clusterId: dev.clusterId,
      group,
      version: 'v1',
      kind,
      namespace: 'flux-system',
      name: 'shop',
    },
    resourceFamily: 'flux',
    kind,
    name: 'shop',
    status: 'Ready',
    statusState: 'True',
    statusPresentation: 'ready',
    flux,
  });
  const mount = async (data: CustomResourceDetails) => {
    const descriptor = requireValue(
      resolveOverviewDescriptor({ detailType: 'customresource', details: data }),
      'Flux overview missing'
    );
    await view.show(
      <>
        <OverviewRenderer descriptor={descriptor} data={data} />
        <FamilySections details={data} />
      </>
    );
    return view.container;
  };
  const click = async (element: HTMLElement | null | undefined) => {
    await act(async () => {
      element?.click();
    });
    await app.settle();
  };

  beforeEach(async () => {
    dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['flux-system']);
    view = await app.render(null);
  });

  it('shows what a Kustomization applies, from where, and opens its source', async () => {
    const commit = '0123456789abcdef0123456789abcdef01234567';
    const source = link('source.toolkit.fluxcd.io', 'GitRepository', 'gitrepositories', 'platform');
    const dom = await mount(
      details('kustomize.toolkit.fluxcd.io', 'Kustomization', {
        reconcile: 'Active',
        interval: '10m',
        revision: `main@sha1:${commit}`,
        kustomization: {
          source,
          path: './apps/shop',
          targetNamespace: 'shop',
          prune: true,
          serviceAccountName: 'deployer',
          dependsOn: [
            link('kustomize.toolkit.fluxcd.io', 'Kustomization', 'kustomizations', 'infra'),
          ],
          lastAttemptedRevision: 'main@sha1:fedcba9876543210fedcba9876543210fedcba98',
        },
      })
    );

    expect(rowChips(dom, 'Status')).toEqual([['Ready', 'healthy']]);
    expect(rowChips(dom, 'Reconcile')).toEqual([['Active', 'healthy']]);
    expect(rowValue(dom, 'Path')).toBe('./apps/shop');
    expect(rowValue(dom, 'Target Namespace')).toBe('shop');
    expect(rowValue(dom, 'Prune')).toBe('Yes');
    expect(rowValue(dom, 'Service Account')).toBe('deployer');
    expect(rowValue(dom, 'Interval')).toBe('10m');
    expect(rowValue(dom, 'Depends On')).toBe('infra');
    // Commits shorten as git does; an attempt that differs from what was applied shows too.
    expect(rowValue(dom, 'Applied Revision')).toBe('main@sha1:01234567');
    expect(rowValue(dom, 'Attempted Revision')).toBe('main@sha1:fedcba98');

    await click(item(dom, 'Source')?.querySelector<HTMLElement>('.object-panel-link'));
    expect(view.openPanels()).toEqual([
      {
        clusterId: dev.clusterId,
        clusterName: dev.clusterName,
        group: 'source.toolkit.fluxcd.io',
        version: 'v1',
        kind: 'GitRepository',
        namespace: 'flux-system',
        name: 'platform',
      },
    ]);
  });

  it('leaves out an attempted revision that matches what was applied, and says when Flux is suspended', async () => {
    const dom = await mount(
      details('kustomize.toolkit.fluxcd.io', 'Kustomization', {
        reconcile: 'Suspended',
        revision: 'v1.2.0@sha1:0123456789abcdef0123456789abcdef01234567',
        kustomization: {
          prune: false,
          remote: true,
          lastAttemptedRevision: 'v1.2.0@sha1:0123456789abcdef0123456789abcdef01234567',
        },
      })
    );

    expect(rowChips(dom, 'Reconcile')).toEqual([['Suspended', 'info']]);
    expect(rowValue(dom, 'Attempted Revision')).toBeUndefined();
    expect(rowValue(dom, 'Prune')).toBe('No');
    // A Kustomization with spec.kubeConfig applies to another cluster.
    expect(rowValue(dom, 'Target Cluster')).toBe('Remote (kubeConfig)');
  });

  it('shows a HelmRelease’s chart and its latest release', async () => {
    const dom = await mount(
      details('helm.toolkit.fluxcd.io', 'HelmRelease', {
        reconcile: 'Active',
        interval: '5m',
        revision: '6.7.1',
        helmRelease: {
          chart: 'podinfo',
          version: '>=6.0.0',
          source: link('source.toolkit.fluxcd.io', 'HelmRepository', 'helmrepositories', 'podinfo'),
          releaseName: 'shop',
          targetNamespace: 'store',
          upgradeFailures: 2,
          lastRelease: {
            name: 'shop',
            namespace: 'store',
            version: 3,
            status: 'failed',
            statusPresentation: 'error',
            chartVersion: '6.7.1',
            appVersion: '6.7.1',
            lastDeployed: '2026-12-01T10:00:00Z',
          },
        },
      })
    );

    expect(rowValue(dom, 'Chart')).toBe('podinfo');
    expect(rowValue(dom, 'Version')).toBe('>=6.0.0');
    expect(rowValue(dom, 'Source')).toBe('podinfo');
    expect(rowValue(dom, 'Release Name')).toBe('shop');
    expect(rowValue(dom, 'Target Namespace')).toBe('store');
    expect(rowValue(dom, 'Upgrade Failures')).toBe('2');
    expect(rowChips(dom, 'Last Release')).toEqual([['failed', 'unhealthy']]);
    expect(rowValue(dom, 'Last Release')).toContain('Revision 3');
    expect(rowValue(dom, 'Last Release')).toContain('6.7.1');
    expect(rowValue(dom, 'Last Deployed')).toBe(formatFullDate('2026-12-01T10:00:00Z'));
  });

  it('shows where a source fetches from and what it last fetched', async () => {
    const dom = await mount(
      details('source.toolkit.fluxcd.io', 'GitRepository', {
        reconcile: 'Active',
        interval: '1m',
        revision: 'main@sha1:0123456789abcdef0123456789abcdef01234567',
        source: {
          url: 'https://github.com/example/shop',
          ref: { branch: 'main' },
          artifactUpdated: '2026-12-01T10:00:00Z',
        },
      })
    );

    expect(rowValue(dom, 'URL')).toBe('https://github.com/example/shop');
    expect(rowValue(dom, 'Branch')).toBe('main');
    expect(rowValue(dom, 'Revision')).toBe('main@sha1:01234567');
    expect(rowValue(dom, 'Fetched')).toBe(formatFullDate('2026-12-01T10:00:00Z'));
  });

  // Flux keeps no reconciler for an OCI HelmRepository, so it is neither active nor suspended.
  it('shows no reconcile state for a source Flux does not reconcile', async () => {
    const dom = await mount(
      details('source.toolkit.fluxcd.io', 'HelmRepository', {
        source: { url: 'oci://ghcr.io/example/charts', type: 'oci' },
      })
    );

    expect(rowValue(dom, 'URL')).toBe('oci://ghcr.io/example/charts');
    expect(item(dom, 'Reconcile')).toBeUndefined();
  });

  it('opens the source a HelmChart is built from', async () => {
    const dom = await mount(
      details('source.toolkit.fluxcd.io', 'HelmChart', {
        reconcile: 'Active',
        revision: '6.7.1',
        source: {
          chart: 'podinfo',
          chartVersion: '6.x',
          chartSource: link(
            'source.toolkit.fluxcd.io',
            'HelmRepository',
            'helmrepositories',
            'podinfo'
          ),
        },
      })
    );

    expect(rowValue(dom, 'Chart')).toBe('podinfo');
    expect(rowValue(dom, 'Version')).toBe('6.x');
    await click(item(dom, 'Source')?.querySelector<HTMLElement>('.object-panel-link'));
    expect(view.openPanels()).toEqual([
      expect.objectContaining({
        kind: 'HelmRepository',
        namespace: 'flux-system',
        name: 'podinfo',
      }),
    ]);
  });

  it('lists a deployer’s managed resources by kind and opens those this cluster holds', async () => {
    const service = (name: string, namespace = 'shop'): ResourceLink => ({
      display: {
        clusterId: dev.clusterId,
        group: '',
        version: 'v1',
        kind: 'Service',
        namespace,
        name,
      },
    });
    const dom = await mount(
      details('kustomize.toolkit.fluxcd.io', 'Kustomization', {
        reconcile: 'Active',
        kustomization: { prune: true, targetNamespace: 'shop' },
        managedResources: [
          {
            ref: {
              clusterId: dev.clusterId,
              group: 'apps',
              version: 'v1',
              kind: 'Deployment',
              resource: 'deployments',
              namespace: 'shop',
              name: 'api',
            },
          },
          service('api'),
          service('metrics', 'monitoring'),
        ],
      })
    );

    const section = requireValue(
      dom.querySelector<HTMLElement>('section[aria-label="Managed Resources"]'),
      'expected the Managed Resources section'
    );
    expect([...section.querySelectorAll('legend')].map((legend) => legend.textContent)).toEqual([
      'Deployment (1)',
      'Service (2)',
    ]);
    // Objects outside the target namespace name their namespace.
    expect(section.textContent).toContain('monitoring/metrics');
    // Only objects the backend found in this cluster open.
    expect(
      [...section.querySelectorAll('.object-panel-link')].map((anchor) => anchor.textContent)
    ).toEqual(['api']);
    await click(section.querySelector<HTMLElement>('.object-panel-link'));
    expect(view.openPanels()).toEqual([
      expect.objectContaining({ kind: 'Deployment', namespace: 'shop', name: 'api' }),
    ]);
  });

  it('has no Managed Resources section without an inventory', async () => {
    const dom = await mount(
      details('source.toolkit.fluxcd.io', 'GitRepository', { reconcile: 'Active', source: {} })
    );
    expect(dom.querySelector('section[aria-label="Managed Resources"]')).toBeNull();
  });
});
