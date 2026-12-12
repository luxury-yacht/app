/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/ArgoCDOverview.test.tsx
 *
 * Renders the Argo CD Application, ApplicationSet, and AppProject overviews through the resolved
 * descriptor, beside the Details sections's Argo CD sections, inside the real app shell; object links open their
 * panels through the real panel owners and repository links open the browser. Only the backend
 * and desktop runtime boundaries are faked (test-utils/appState).
 */

import { Browser } from '@wailsio/runtime';
import { act } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { CustomResourceDetails } from '@/core/refresh/types';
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

const rowValue = (scope: ParentNode, label: string) =>
  [...scope.querySelectorAll('.overview-item')]
    .find((item) => item.querySelector('.overview-label')?.textContent === label)
    ?.querySelector('.overview-value')?.textContent;
// Each chip in a row as [text, variant], e.g. ['Enabled', 'healthy'].
const rowChips = (scope: ParentNode, label: string) =>
  [
    ...([...scope.querySelectorAll('.overview-item')]
      .find((item) => item.querySelector('.overview-label')?.textContent === label)
      ?.querySelectorAll('.status-chip') ?? []),
  ].map((chip) => [
    chip.textContent,
    [...chip.classList]
      .find((name) => name.startsWith('status-chip--'))
      ?.slice('status-chip--'.length),
  ]);
const sectionTitles = (dom: HTMLElement) =>
  [...dom.querySelectorAll('section[aria-label]')].map((titled) =>
    titled.getAttribute('aria-label')
  );
const cards = (scope: ParentNode) =>
  [...scope.querySelectorAll('.overview-card')].map((card) => ({
    title: card.querySelector('.overview-card-title')?.textContent,
    meta: card.querySelector('.overview-card-meta')?.textContent ?? '',
    tag: card.querySelector('.overview-card-tag')?.textContent ?? '',
    rows: [...card.querySelectorAll('.overview-item')].map((row) => [
      row.querySelector('.overview-label')?.textContent,
      row.querySelector('.overview-value')?.textContent,
    ]),
  }));
const section = (dom: HTMLElement, label: string) =>
  dom.querySelector(`section[aria-label="${label}"]`) ?? document.createElement('div');

describe('Argo CD overview', () => {
  let view: MountedApp;
  let dev: TestCluster;
  let base: CustomResourceDetails;

  // Shows both places an Argo CD object appears: the Details Overview the registry resolves for
  // `data` (status and single-value rows) and the Details sections's Argo CD sections after it.
  const mount = async (data: CustomResourceDetails) => {
    const descriptor = requireValue(
      resolveOverviewDescriptor({ detailType: 'customresource', details: data }),
      'Argo CD overview missing'
    );
    await view.show(
      <>
        <div data-testid="argocd-overview">
          <OverviewRenderer descriptor={descriptor} data={data} />
        </div>
        <div data-testid="argocd-sections">
          <FamilySections details={data} />
        </div>
      </>
    );
    const part = (testId: string) =>
      requireValue(
        view.container.querySelector<HTMLElement>(`[data-testid="${testId}"]`),
        `${testId} did not render`
      );
    return { overview: part('argocd-overview'), sections: part('argocd-sections') };
  };
  const render = async (data: CustomResourceDetails) => {
    const { overview, sections } = await mount(data);
    return { overview: overview.textContent ?? '', sections: sections.textContent ?? '' };
  };

  beforeEach(async () => {
    dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['team-a']);
    base = {
      ref: {
        clusterId: dev.clusterId,
        group: 'argoproj.io',
        version: 'v1alpha1',
        kind: 'Application',
        namespace: 'team-a',
        name: 'shop',
      },
      resourceFamily: 'argocd',
      kind: 'Application',
      name: 'shop',
      status: 'Degraded',
      statusState: 'Degraded',
      statusPresentation: 'error',
    };
    view = await app.render(null);
  });

  it('keeps omitted ApplicationSet policy unknown and preserves explicit false', async () => {
    const data: CustomResourceDetails = {
      ...base,
      kind: 'ApplicationSet',
      argoCD: { applicationSet: { template: { destination: {} } } },
    };
    const { sections: absent } = await mount(data);
    for (const label of ['Applications Sync', 'Preserve on Delete', 'Strategy']) {
      expect(rowValue(absent, label)).toBeUndefined();
    }
    const { sections: explicit } = await mount({
      ...data,
      argoCD: {
        applicationSet: { template: { destination: {} }, preserveResourcesOnDeletion: false },
      },
    });
    expect(rowValue(explicit, 'Preserve on Delete')).toBe('No');
  });
  it('shows independent sync and health, multiple sources, disabled automation and the namespaced owner', async () => {
    const { overview, sections } = await mount({
      ...base,
      argoCD: {
        application: {
          spec: {
            project: 'production',
            destination: {
              server: 'https://prod.example.com',
              resolvedName: 'remote-prod',
              namespace: 'store',
            },
            sources: [
              {
                repoURL: 'https://git.example.com/config',
                path: 'apps/shop',
                targetRevision: 'main',
              },
              { repoURL: 'https://charts.example.com', chart: 'store', targetRevision: '2.1.0' },
            ],
            syncPolicy: {
              automated: { enabled: false, prune: true, selfHeal: false, allowEmpty: false },
            },
          },
          sync: 'Synced',
          syncPresentation: 'ready',
          health: 'Degraded',
          healthPresentation: 'error',
          revisions: ['abc123', '2.1.0'],
          operation: {
            phase: 'Failed',
            message: 'Apply failed',
            startedAt: '2026-09-01T00:00:00Z',
          },
          applicationSet: { ref: { ...base.ref, kind: 'ApplicationSet', name: 'shops' } },
        },
      },
    });
    for (const value of ['remote-prod', 'store']) {
      expect(overview.textContent).toContain(value);
    }
    for (const value of ['Synced', 'Degraded', 'apps/shop', '2.1.0', 'Disabled']) {
      expect(sections.textContent).toContain(value);
    }
    // The owning ApplicationSet opens in its own namespace.
    const owner = overview.querySelector<HTMLElement>('.object-panel-link');
    expect(owner?.textContent).toBe('shops');
    await act(async () => {
      owner?.click();
    });
    await app.settle();
    expect(view.openPanels()).toEqual([
      {
        clusterId: dev.clusterId,
        clusterName: dev.clusterName,
        group: 'argoproj.io',
        version: 'v1alpha1',
        kind: 'ApplicationSet',
        namespace: 'team-a',
        name: 'shops',
      },
    ]);
  });
  it('renders ApplicationSet template and generation errors, then project policy without application placeholders', async () => {
    const set = await render({
      ...base,
      kind: 'ApplicationSet',
      argoCD: {
        applicationSet: {
          template: { project: '{{project}}', destination: { name: '{{cluster}}' } },
          generators: [
            { type: 'matrix' },
            { type: 'git', repoURL: 'https://git.example.com/config' },
          ],
        },
        conditions: [
          {
            type: 'ErrorOccurred',
            status: 'True',
            presentation: 'error',
            message: 'Invalid template',
          },
        ],
      },
    });
    expect(set.sections).toContain('matrix');
    expect(set.overview).toContain('{{project}}');
    expect(set.overview).toContain('ErrorOccurred');
    const project = await render({
      ...base,
      kind: 'AppProject',
      argoCD: {
        project: {
          sourceRepos: ['https://git.example.com/*'],
          sourceNamespaces: ['team-*'],
          syncWindows: [
            {
              kind: 'deny',
              schedule: '0 22 * * *',
              duration: '8h',
              manualSync: true,
              andOperator: false,
              applications: ['store'],
              namespaces: ['store-*'],
              clusters: ['prod'],
            },
          ],
          destinations: [{ server: 'https://prod.example.com', namespace: 'store-*' }],
          roles: [
            {
              name: 'reader',
              groups: ['team-readers'],
              policies: ['p, proj:production:reader, applications, get, production/*, allow'],
            },
          ],
          clusterResourceWhitelist: [{ group: '', kind: 'Namespace' }],
        },
      },
    });
    expect(project.sections).toContain('store-*');
    expect(project.sections).toContain('reader');
    expect(project.sections).toContain('Namespace');
    expect(project.overview + project.sections).not.toContain('Sync Policy');
  });
  const managedApplication = (
    resources: NonNullable<
      NonNullable<CustomResourceDetails['argoCD']>['application']
    >['resources'],
    operation?: NonNullable<
      NonNullable<CustomResourceDetails['argoCD']>['application']
    >['operation']
  ): CustomResourceDetails => ({
    ...base,
    argoCD: {
      application: {
        spec: {
          project: 'default',
          destination: { server: 'https://kubernetes.default.svc', namespace: 'store' },
        },
        sync: 'OutOfSync',
        syncPresentation: 'warning',
        resources,
        operation,
      },
    },
  });

  it('groups managed resources by kind in the order given and opens the ones that resolve here', async () => {
    const ref = (kind: string, resource: string, name: string) => ({
      ref: {
        clusterId: dev.clusterId,
        group: '',
        version: 'v1',
        kind,
        resource,
        namespace: 'store',
        name,
      },
    });
    const display = (group: string, namespace: string, name: string) => ({
      display: { clusterId: dev.clusterId, group, version: 'v1', kind: 'Widget', namespace, name },
    });
    const { sections } = await mount(
      managedApplication([
        {
          resource: ref('Service', 'services', 'api'),
          sync: 'Synced',
          syncPresentation: 'ready',
          health: 'Degraded',
          healthPresentation: 'error',
          healthMessage: 'no endpoints',
        },
        {
          resource: ref('ConfigMap', 'configmaps', 'stale'),
          sync: 'OutOfSync',
          syncPresentation: 'warning',
          requiresPruning: true,
        },
        { resource: display('example.com', 'monitoring', 'gadget'), sync: 'Synced' },
        { resource: ref('Service', 'services', 'web'), sync: 'Synced' },
        { resource: display('toys.io', 'store', 'gizmo'), sync: 'Synced' },
      ])
    );
    const managed = section(sections, 'Managed Resources');
    const groups = [...managed.querySelectorAll('fieldset')].map((group) => [
      group.getAttribute('aria-label'),
      [...group.querySelectorAll('.object-panel-link')].map((link) => link.textContent),
    ]);
    // Groups follow the backend's problems-first order and keep it within each kind; objects in
    // the destination namespace drop the repeated prefix, and same-named kinds stay apart.
    expect(groups).toEqual([
      ['Service', ['api', 'web']],
      ['ConfigMap', ['stale']],
      ['Widget (example.com)', []],
      ['Widget (toys.io)', []],
    ]);
    // A degraded object explains itself in place.
    expect(managed.textContent).toContain('no endpoints');
    // Unresolved objects stay plain text, with the namespace shown only outside the destination.
    expect(managed.textContent).toContain('monitoring/gadget');
    expect(managed.textContent).not.toContain('store/gizmo');
    const api = managed.querySelector<HTMLElement>('.object-panel-link');
    await act(async () => {
      api?.click();
    });
    await app.settle();
    expect(view.openPanels()).toEqual([
      {
        clusterId: dev.clusterId,
        clusterName: dev.clusterName,
        group: '',
        version: 'v1',
        kind: 'Service',
        namespace: 'store',
        name: 'api',
      },
    ]);
  });

  // The Managed Resources heading links to the Application in Argo CD, where
  // the out-of-sync ones can be inspected and synced.
  it('opens the Application in Argo CD from the Managed Resources heading', async () => {
    const page = 'https://argo.example.com/applications/team-a/shop';
    vi.mocked(Browser.OpenURL).mockClear().mockResolvedValue(undefined);
    const resources = [
      {
        resource: {
          display: {
            clusterId: dev.clusterId,
            group: '',
            version: 'v1',
            kind: 'ConfigMap',
            namespace: 'store',
            name: 'stale',
          },
        },
        sync: 'OutOfSync',
        syncPresentation: 'warning',
      },
    ];
    const linked = section(
      (
        await mount({
          ...managedApplication(resources),
          familyWebLinks: [{ id: 'argocd-open', url: page }],
        })
      ).sections,
      'Managed Resources'
    );

    const links = [
      ...linked.querySelectorAll<HTMLAnchorElement>('a[aria-label="Open in Argo CD"]'),
    ];
    expect(links.map((link) => link.closest('.object-panel-section-title') !== null)).toEqual([
      true,
    ]);
    await act(async () => links[0].click());
    expect(vi.mocked(Browser.OpenURL)).toHaveBeenCalledWith(page);

    // Without Argo CD's address there is nowhere to go.
    const unlinked = section(
      (await mount(managedApplication(resources))).sections,
      'Managed Resources'
    );
    expect(unlinked.querySelector('a[aria-label="Open in Argo CD"]')).toBeNull();
  });

  it('shows the last operation as a Last Sync subsection of Sync, with who started it', async () => {
    const lastSync = (dom: HTMLElement) =>
      section(dom, 'Sync').querySelector<HTMLElement>('fieldset[aria-label="Last Sync"]');
    const { sections: manual } = await mount(
      managedApplication([], {
        phase: 'Failed',
        phasePresentation: 'error',
        message: 'Apply failed',
        startedAt: '2026-12-02T11:00:00Z',
        finishedAt: '2026-12-02T11:00:04Z',
        initiatedBy: 'alice',
      })
    );
    const failed = requireValue(lastSync(manual), 'expected the Last Sync subsection');
    expect(rowChips(failed, 'Status')).toEqual([['Failed', 'unhealthy']]);
    expect(rowValue(failed, 'Time')).toBe(formatFullDate('2026-12-02T11:00:04Z'));
    expect(rowValue(failed, 'Synced By')).toBe('alice');
    expect(rowValue(failed, 'Message')).toBe('Apply failed');
    // The subsection replaces the Sync section's own Last Synced and Synced By rows.
    const labels = [...section(manual, 'Sync').querySelectorAll('.overview-label')].map(
      (label) => label.textContent
    );
    expect(labels).not.toContain('Last Synced');
    expect(labels.filter((label) => label === 'Synced By')).toHaveLength(1);

    // A sync still running has no finish time yet, so it shows when it started.
    const { sections: running } = await mount(
      managedApplication([], {
        phase: 'Running',
        phasePresentation: 'progressing',
        startedAt: '2026-12-04T08:00:00Z',
        automated: true,
      })
    );
    const inProgress = requireValue(lastSync(running), 'expected the Last Sync subsection');
    expect(rowValue(inProgress, 'Time')).toBe(formatFullDate('2026-12-04T08:00:00Z'));
    expect(rowValue(inProgress, 'Synced By')).toBe('Automated');

    // Never synced: no subsection, and no separate history section either way.
    const { sections: unsynced } = await mount(managedApplication([]));
    expect(lastSync(unsynced)).toBeNull();
    expect(sectionTitles(unsynced)).not.toContain('Sync History');
  });

  it('keeps unrelated custom resources on their existing fallback', () => {
    expect(
      resolveOverviewDescriptor({
        detailType: 'customresource',
        details: { ...base, resourceFamily: '' },
      })
    ).toBeUndefined();
  });

  it('shows health, sync status and the last sync in the Sync section, before sources', async () => {
    const { overview: dom, sections } = await mount({
      ...base,
      argoCD: {
        application: {
          spec: {
            project: 'production',
            destination: {
              server: 'https://prod.example.com',
              resolvedName: 'remote-prod',
              namespace: 'store',
            },
            source: { repoURL: 'https://git.example.com/config.git', path: 'apps/shop' },
          },
          sync: 'OutOfSync',
          syncPresentation: 'warning',
          health: 'Degraded',
          healthPresentation: 'error',
          healthMessage: 'Deployment "shop" has 0/3 available replicas',
          operation: {
            phase: 'Failed',
            phasePresentation: 'error',
            message: 'Apply failed',
            startedAt: '2026-09-01T00:00:00Z',
            finishedAt: '2026-09-01T00:00:04Z',
          },
        },
        conditions: [{ type: 'SyncError', presentation: 'error', message: 'apply failed' }],
      },
    });
    const sync = section(sections, 'Sync');
    const health = rowValue(sync, 'Health');
    expect(health).toContain('Degraded');
    expect(health).toContain('Deployment "shop" has 0/3 available replicas');
    // The sync state stands alone; the last operation's phase and message are its Last Sync.
    expect(rowChips(sync, 'Status')).toEqual([['OutOfSync', 'warning']]);
    expect(rowValue(sync, 'Status')).toBe('OutOfSync');
    const lastSync = requireValue(
      sync.querySelector<HTMLElement>('fieldset[aria-label="Last Sync"]'),
      'expected the Last Sync subsection'
    );
    expect(rowChips(lastSync, 'Status')).toEqual([['Failed', 'unhealthy']]);
    expect(rowValue(lastSync, 'Message')).toBe('Apply failed');
    for (const label of [
      'Health',
      'Sync',
      'Status',
      'Conditions',
      'Last Sync',
      'Managed Resources',
    ]) {
      expect(rowValue(dom, label)).toBeUndefined();
    }
    expect(rowValue(sync, 'Last Sync')).toBeUndefined();
    // Conditions such as SyncError sit with the sync state they explain, right after it.
    expect(rowValue(sync, 'Conditions')).toContain('SyncError');
    expect(
      [...sync.querySelectorAll('.overview-label')].map((label) => label.textContent).slice(0, 3)
    ).toEqual(['Health', 'Status', 'Conditions']);
    expect(rowValue(dom, 'Project')).toBe('production');
    expect(rowValue(dom, 'Destination')).toContain('remote-prod');
    expect(rowValue(dom, 'Destination')).toContain('https://prod.example.com');
    expect(rowValue(dom, 'Namespace')).toBe('store');
    // The Overview holds only rows; the rest are the Details tab's own sections.
    expect(sectionTitles(dom)).toEqual([]);
    expect(sectionTitles(sections)).toEqual(['Sync', 'Sources']);
  });
  it.each([
    [
      'trailing slashes',
      'https://git.example.com/platform/deploy-config.git///',
      'platform/deploy-config',
    ],
    [
      'long internal slash runs',
      `https://git.example.com/${'/'.repeat(10_000)}deploy-config.git`,
      'deploy-config',
    ],
  ])(
    'names a source by its repository path when the address has %s',
    async (_case, repoURL, name) => {
      const { sections } = await mount({
        ...base,
        argoCD: { application: { spec: { destination: {}, source: { repoURL } } } },
      });
      const source = cards(section(sections, 'Sources'))[0];
      expect(source.title).toBe(name);
      expect(source.meta).toBe('git.example.com');
    }
  );

  it('heads each source with its repository and pairs its target revision with the one Argo CD resolved', async () => {
    const application = {
      spec: {
        project: 'production',
        destination: { server: 'https://prod.example.com', namespace: 'store' },
        sources: [
          {
            repoURL: 'https://git.example.com/platform/deploy-config.git',
            path: 'apps/shop',
            targetRevision: 'main',
          },
          { repoURL: 'https://charts.example.com', chart: 'shop', targetRevision: '2.1.0' },
          { repoURL: 'https://git.example.com/platform/values.git', ref: 'values', name: 'values' },
        ],
        syncPolicy: {
          automated: { prune: true, selfHeal: true, allowEmpty: false },
          syncOptions: ['CreateNamespace=true'],
        },
      },
      // Argo CD records one resolved revision per source, in the sources' order.
      revisions: ['9f3c2a1d7b8e4f5a6c9d0e1f2a3b4c5d6e7f8a9b', '2.1.0', 'def456'],
    };
    const { sections: dom } = await mount({ ...base, argoCD: { application } });
    const sources = section(dom, 'Sources');
    expect(cards(sources)).toEqual([
      {
        title: 'platform/deploy-config',
        meta: 'git.example.com',
        tag: '',
        rows: [
          ['Path', 'apps/shop'],
          ['Revision', 'main → 9f3c2a1d'],
        ],
      },
      {
        title: 'charts.example.com',
        meta: '',
        tag: '',
        rows: [
          ['Chart', 'shop'],
          ['Revision', '2.1.0'],
        ],
      },
      {
        title: 'platform/values',
        meta: 'git.example.com',
        tag: '',
        rows: [
          ['Name', 'values'],
          ['Revision', 'def456'],
          ['Ref', 'values'],
        ],
      },
    ]);
    expect(
      [...sources.querySelectorAll('.overview-card .status-chip')].map((chip) => chip.textContent)
    ).toEqual(['Git', 'Helm', 'Git']);
    // Automation reads as chips: on or off, then each active option.
    expect(rowChips(dom, 'Auto Sync')).toEqual([
      ['Enabled', 'healthy'],
      ['Prune', 'info'],
      ['Self Heal', 'info'],
    ]);
    expect(rowValue(dom, 'Sync Options')).toBe('CreateNamespace=true');
    const { sections: manual } = await mount({
      ...base,
      argoCD: {
        application: { ...application, spec: { ...application.spec, syncPolicy: undefined } },
      },
    });
    // Manual sync is a deliberate choice, not a fault, so it is not red.
    expect(rowChips(manual, 'Auto Sync')).toEqual([['Disabled', 'info']]);
  });
  it('opens a web repository address in the browser and keeps other addresses as text', async () => {
    const web = 'https://git.example.com/platform/deploy-config.git';
    const ssh = 'git@git.example.com:platform/values.git';
    vi.mocked(Browser.OpenURL).mockClear().mockResolvedValue(undefined);
    const { sections } = await mount({
      ...base,
      argoCD: {
        application: {
          spec: { destination: {}, sources: [{ repoURL: web }, { repoURL: ssh }] },
        },
      },
    });
    const sources = section(sections, 'Sources');

    expect([...sources.querySelectorAll('a')].map((link) => link.getAttribute('href'))).toEqual([
      web,
    ]);
    expect(cards(sources).map((card) => card.title)).toEqual([
      'platform/deploy-config',
      'platform/values',
    ]);
    await act(async () => {
      requireValue(
        sources.querySelector<HTMLAnchorElement>('a'),
        'expected the repository link'
      ).click();
    });
    expect(vi.mocked(Browser.OpenURL)).toHaveBeenCalledWith(web);
  });

  // The backend builds the Application's Argo CD page from Argo's own settings; the
  // Sync status links to it, where a sync can be started.
  it('opens the Application in Argo CD from its Sync status', async () => {
    const page = 'https://argo.example.com/applications/team-a/shop';
    vi.mocked(Browser.OpenURL).mockClear().mockResolvedValue(undefined);
    const syncRow = (scope: ParentNode) =>
      requireValue(
        [...scope.querySelectorAll('.overview-item')].find(
          (item) => item.querySelector('.overview-label')?.textContent === 'Status'
        ),
        'expected the Status row'
      );
    const outOfSync: CustomResourceDetails = {
      ...base,
      argoCD: {
        application: {
          spec: { destination: {} },
          sync: 'OutOfSync',
          syncPresentation: 'warning',
        },
      },
    };
    const linked = await mount({
      ...outOfSync,
      familyWebLinks: [{ id: 'argocd-open', url: page }],
    });

    const open = requireValue(
      syncRow(linked.sections).querySelector<HTMLAnchorElement>('a[aria-label="Open in Argo CD"]'),
      'expected the Open in Argo CD link'
    );
    await act(async () => open.click());
    expect(vi.mocked(Browser.OpenURL)).toHaveBeenCalledWith(page);

    // Without an address the backend offers no link, so there is nothing to open.
    const unlinked = await mount(outOfSync);
    expect(syncRow(unlinked.sections).querySelector('a')).toBeNull();
  });

  it('folds the ApplicationSet template into rows and summarises generators as cards', async () => {
    const { overview: dom, sections } = await mount({
      ...base,
      kind: 'ApplicationSet',
      argoCD: {
        applicationSet: {
          templateName: '{{.cluster}}-shop',
          goTemplate: true,
          template: {
            project: 'production',
            destination: { name: '{{.cluster}}', namespace: 'shop' },
          },
          generators: [
            { type: 'matrix' },
            { type: 'git', repoURL: 'https://git.example.com/config', revision: 'main' },
          ],
          strategy: 'RollingSync',
          applicationsSync: 'create-update',
          preserveResourcesOnDeletion: true,
        },
        conditions: [{ type: 'ResourcesUpToDate', status: 'True', presentation: 'ready' }],
      },
    });
    expect(rowValue(dom, 'Status')).toContain('Degraded');
    // An ApplicationSet has no Sync section, so its conditions stay in the Overview.
    expect(rowValue(dom, 'Conditions')).toContain('ResourcesUpToDate');
    expect(rowValue(dom, 'Template')).toBe('{{.cluster}}-shop');
    expect(rowValue(dom, 'Project')).toBe('production');
    expect(rowValue(dom, 'Destination')).toBe('{{.cluster}}');
    expect(rowValue(dom, 'Namespace')).toBe('shop');
    expect(rowValue(dom, 'Go Template')).toBe('Yes');
    expect(cards(section(sections, 'Generators'))).toEqual([
      { title: 'matrix', meta: '', tag: '', rows: [] },
      { title: 'git', meta: 'https://git.example.com/config', tag: 'main', rows: [] },
    ]);
    expect(rowValue(sections, 'Applications Sync')).toBe('create-update');
    expect(rowValue(sections, 'Preserve on Delete')).toBe('Yes');
    expect(rowValue(sections, 'Strategy')).toBe('RollingSync');
    expect(sectionTitles(dom)).toEqual([]);
    expect(sectionTitles(sections)).toEqual(['Generators', 'Application Management']);
  });
  it('renders AppProject destinations, permissions and sync windows as compact cards', async () => {
    const { overview, sections: dom } = await mount({
      ...base,
      kind: 'AppProject',
      status: '',
      statusPresentation: '',
      argoCD: {
        project: {
          destinations: [
            { name: 'prod-eu', server: 'https://prod-eu.example.com', namespace: 'shop' },
            { server: 'https://kubernetes.default.svc', namespace: 'shop-*' },
          ],
          clusterResourceWhitelist: [{ group: '', kind: 'Namespace' }],
          namespaceResourceBlacklist: [
            { group: 'networking.k8s.io', kind: 'NetworkPolicy', name: 'deny' },
          ],
          roles: [{ name: 'reader', groups: ['storefront'], policies: ['p, proj:x, get, allow'] }],
          syncWindows: [
            {
              kind: 'deny',
              schedule: '0 22 * * *',
              duration: '8h',
              timeZone: 'Europe/Berlin',
              manualSync: true,
              andOperator: false,
              applications: ['shop'],
            },
          ],
        },
      },
    });
    expect(cards(section(dom, 'Destinations'))).toEqual([
      { title: 'prod-eu', meta: 'shop', tag: 'https://prod-eu.example.com', rows: [] },
      { title: 'https://kubernetes.default.svc', meta: 'shop-*', tag: '', rows: [] },
    ]);
    expect(cards(section(dom, 'Resource Permissions'))).toEqual([
      { title: 'Cluster Resources', meta: '', tag: '', rows: [['Allowed', 'core/Namespace']] },
      {
        title: 'Namespaced Resources',
        meta: '',
        tag: '',
        rows: [['Denied', 'networking.k8s.io/NetworkPolicy (deny)']],
      },
    ]);
    expect(cards(section(dom, 'Roles'))).toEqual([
      {
        title: 'reader',
        meta: '',
        tag: '',
        rows: [
          ['Groups', 'storefront'],
          ['Policies', 'p, proj:x, get, allow'],
        ],
      },
    ]);
    expect(cards(section(dom, 'Sync Windows'))).toEqual([
      {
        title: 'deny',
        meta: '0 22 * * * · 8h',
        tag: 'Europe/Berlin',
        rows: [
          ['Manual Sync', 'Yes'],
          ['Selector Match', 'Any'],
          ['Applications', 'shop'],
        ],
      },
    ]);
    expect(rowValue(overview, 'Status')).toBeUndefined();
  });

  it('adds no sections for an AppProject without rules', async () => {
    const { overview, sections } = await mount({
      ...base,
      kind: 'AppProject',
      argoCD: { project: { description: 'Storefront team' } },
    });

    expect(overview.textContent).toContain('Storefront team');
    expect(sections.textContent).toBe('');
  });
});
