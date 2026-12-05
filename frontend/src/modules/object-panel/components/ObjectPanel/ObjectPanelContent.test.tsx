/**
 * frontend/src/modules/object-panel/components/ObjectPanel/ObjectPanelContent.test.tsx
 */

import type { DetailsTabProps } from '@modules/object-panel/components/ObjectPanel/Details/DetailsTab';
import { buildObjectDetailModel } from '@modules/object-panel/components/ObjectPanel/Details/objectDetailModel';
import { ObjectPanelContent } from '@modules/object-panel/components/ObjectPanel/ObjectPanelContent';
import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { objectDetailOf } from '@/test-utils/objectDetail';
import { requireValue } from '@/test-utils/requireValue';

const hoistedRefs = vi.hoisted(() => ({
  detailsTabProps: { current: null as DetailsTabProps | null },
  logViewerProps: { current: null as unknown },
  logViewerError: { current: null as Error | null },
  eventsTabProps: { current: null as unknown },
  eventsTabError: { current: null as Error | null },
  yamlTabProps: { current: null as unknown },
  manifestTabProps: { current: null as unknown },
  valuesTabProps: { current: null as unknown },
  shellTabProps: { current: null as unknown },
  nodeLogsTabProps: { current: null as unknown },
  nodeLogsError: { current: null as Error | null },
  podsTabProps: { current: null as unknown },
  metricsTabProps: { current: null as unknown },
  explainTabProps: { current: null as unknown },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Explain/ExplainTab', () => ({
  default: (props: unknown) => {
    hoistedRefs.explainTabProps.current = props;
    return <div data-testid="explain-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Details/DetailsTab', () => ({
  default: (props: DetailsTabProps) => {
    hoistedRefs.detailsTabProps.current = props;
    return <div data-testid="details-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Logs/LogViewer', () => ({
  default: (props: unknown) => {
    if (hoistedRefs.logViewerError.current) {
      throw hoistedRefs.logViewerError.current;
    }
    hoistedRefs.logViewerProps.current = props;
    return <div data-testid="logs-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Events/EventsTab', () => ({
  default: (props: unknown) => {
    if (hoistedRefs.eventsTabError.current) {
      throw hoistedRefs.eventsTabError.current;
    }
    hoistedRefs.eventsTabProps.current = props;
    return <div data-testid="events-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Yaml/YamlTab', () => ({
  default: (props: unknown) => {
    hoistedRefs.yamlTabProps.current = props;
    return <div data-testid="yaml-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Helm/ManifestTab', () => ({
  default: (props: unknown) => {
    hoistedRefs.manifestTabProps.current = props;
    return <div data-testid="manifest-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Helm/ValuesTab', () => ({
  default: (props: unknown) => {
    hoistedRefs.valuesTabProps.current = props;
    return <div data-testid="values-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Shell/ShellTab', () => ({
  default: (props: unknown) => {
    hoistedRefs.shellTabProps.current = props;
    return <div data-testid="shell-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/NodeLogs/NodeLogsTab', () => ({
  default: (props: unknown) => {
    if (hoistedRefs.nodeLogsError.current) {
      throw hoistedRefs.nodeLogsError.current;
    }
    hoistedRefs.nodeLogsTabProps.current = props;
    return <div data-testid="node-logs-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Pods/PodsTab', () => ({
  PodsTab: (props: unknown) => {
    hoistedRefs.podsTabProps.current = props;
    return <div data-testid="pods-tab" />;
  },
}));

vi.mock('@modules/object-panel/components/ObjectPanel/Metrics/MetricsTab', () => ({
  default: (props: unknown) => {
    hoistedRefs.metricsTabProps.current = props;
    return <div data-testid="metrics-tab" />;
  },
}));

describe('ObjectPanelContent', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;
  const objectData = {
    kind: 'Deployment',
    name: 'api',
    namespace: 'team-a',
    clusterId: 'cluster-1',
    group: 'apps',
    version: 'v1',
  };

  const baseProps: React.ComponentProps<typeof ObjectPanelContent> = {
    activeTab: 'details',
    detailTabProps: {
      objectData,
      detailModel: buildObjectDetailModel(objectData, null),
      isActive: true,
      detailsLoading: false,
      detailsError: null,
      finalizerRemovalCapabilities: {
        metadata: { allowed: true, pending: false },
        namespaceSpec: { allowed: false, pending: false },
      },
      resourceDeleted: false,
      deletedResourceName: '',
      onAfterDelete: vi.fn(),
      onAfterAction: vi.fn(),
    },
    isPanelOpen: true,
    capabilities: {
      hasObjPanelLogs: true,
      hasShell: false,
      shellPending: false,
      canEditYaml: true,
    },
    capabilityReasons: {},
    nodeLogsState: { allowed: false, pending: false, reason: undefined },
    nodeLogSources: [],
    detailScope: 'cluster-a|team-a:apps/v1:deployment:api',
    eventsScope: 'cluster-a|team-a:apps/v1:Deployment:api',
    containerLogsScope: 'cluster-a|team-a:apps/v1:deployment:api',
    mapScope: 'cluster-a|team-a:apps/v1:Deployment:api',
    helmScope: 'team-a:api',
    objectData: {
      kind: 'Deployment',
      group: 'apps',
      version: 'v1',
      name: 'api',
      namespace: 'team-a',
    },
    resourceDeleted: false,
    deletedResourceName: '',
    onClosePanel: vi.fn(),
    panelId: 'obj:test:deployment:team-a:api',
  };

  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
    Object.values(hoistedRefs).forEach((ref) => {
      if ('current' in ref) {
        ref.current = null;
      }
    });
  });

  afterEach(() => {
    act(() => {
      root.unmount();
    });
    container.remove();
  });

  const renderContent = async (
    props?: Partial<React.ComponentProps<typeof ObjectPanelContent>>
  ) => {
    await act(async () => {
      root.render(<ObjectPanelContent {...baseProps} {...props} />);
    });
  };

  it('renders details tab content when active', async () => {
    await renderContent();
    expect(hoistedRefs.detailsTabProps.current).toMatchObject(
      requireValue(baseProps.detailTabProps, 'expected test value in ObjectPanelContent.test.tsx')
    );
    expect(hoistedRefs.logViewerProps.current).toBeNull();
  });

  it.each(['constructor', 'toString'])('ignores unknown restored tab %s', async (tab) => {
    await renderContent({
      activeTab: tab as React.ComponentProps<typeof ObjectPanelContent>['activeTab'],
    });
    expect(container.querySelector('.object-panel-content')?.childElementCount).toBe(0);
  });

  it('resets a transient tab error after leaving it without discarding retained logs or YAML', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    try {
      await renderContent({ activeTab: 'logs', objectData });
      const logs = requireValue(
        container.querySelector('[data-testid="logs-tab"]'),
        'retained logs'
      );
      await renderContent({ activeTab: 'yaml', objectData });
      const yaml = requireValue(
        container.querySelector('[data-testid="yaml-tab"]'),
        'retained YAML'
      );
      hoistedRefs.eventsTabError.current = new Error('events render failed');
      await renderContent({ activeTab: 'events', objectData });
      expect(container.querySelector('[data-testid="events-tab"]')).toBeNull();
      expect(container.querySelector('button')?.textContent).toBe('Retry');
      await renderContent({ activeTab: 'pods', objectData });
      expect(container.querySelector('[data-testid="pods-tab"]')).not.toBeNull();
      hoistedRefs.eventsTabError.current = null;
      await renderContent({ activeTab: 'events', objectData });
      expect(container.querySelector('[data-testid="events-tab"]')).not.toBeNull();
      expect(container.querySelector('[data-testid="logs-tab"]')).toBe(logs);
      expect(container.querySelector('[data-testid="yaml-tab"]')).toBe(yaml);
    } finally {
      consoleError.mockRestore();
    }
  });

  it('renders logs viewer when logs tab is active and capability present', async () => {
    await renderContent({ activeTab: 'logs' });
    expect(hoistedRefs.logViewerProps.current).toMatchObject({
      target: 'owned-pods',
      resourceKind: 'Deployment',
      isActive: true,
    });
  });

  it('preserves the mounted log viewer while another object-panel tab is active', async () => {
    await renderContent({ activeTab: 'logs' });
    const mountedLogViewer = requireValue(
      container.querySelector<HTMLElement>('[data-testid="logs-tab"]'),
      'expected mounted log viewer'
    );

    await renderContent({ activeTab: 'details' });

    expect(mountedLogViewer.isConnected).toBe(true);
    expect(mountedLogViewer.closest('[aria-hidden="true"]')).not.toBeNull();
    expect(hoistedRefs.logViewerProps.current).toMatchObject({ isActive: false });

    await renderContent({ activeTab: 'logs' });

    expect(container.querySelector('[data-testid="logs-tab"]')).toBe(mountedLogViewer);
    expect(mountedLogViewer.closest('[aria-hidden="true"]')).toBeNull();
    expect(hoistedRefs.logViewerProps.current).toMatchObject({ isActive: true });
  });

  it('can retry the retained log viewer after its tab error boundary catches an error', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    hoistedRefs.logViewerError.current = new Error('render failed');

    await renderContent({ activeTab: 'logs' });
    expect(container.textContent).toContain('Failed to load Logs');

    hoistedRefs.logViewerError.current = null;
    const retryButton = requireValue(container.querySelector('button'), 'expected retry button');
    await act(async () => {
      retryButton.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });

    expect(container.querySelector('[data-testid="logs-tab"]')).not.toBeNull();
    consoleError.mockRestore();
  });

  it('renders node logs tab when logs tab is active for a node', async () => {
    const nodeProps: Partial<React.ComponentProps<typeof ObjectPanelContent>> = {
      activeTab: 'logs',
      capabilities: { ...baseProps.capabilities, hasObjPanelLogs: true },
      objectData: {
        kind: 'Node',
        group: '',
        version: 'v1',
        name: 'node-1',
        clusterId: 'alpha:ctx',
      },
      nodeLogsState: { allowed: false, pending: true, reason: undefined },
      nodeLogSources: [
        {
          id: 'journal/kubelet',
          label: 'journal / kubelet',
          kind: 'journal',
          path: 'journal/kubelet',
        },
      ],
    };
    await renderContent(nodeProps);

    expect(hoistedRefs.nodeLogsTabProps.current).toMatchObject({
      nodeName: 'node-1',
      clusterId: 'alpha:ctx',
      isActive: true,
      availability: { pending: true },
      sources: [{ path: 'journal/kubelet' }],
    });

    const mountedNodeLogs = requireValue(
      container.querySelector<HTMLElement>('[data-testid="node-logs-tab"]'),
      'expected mounted node logs'
    );
    await renderContent({ ...nodeProps, activeTab: 'details' });
    expect(mountedNodeLogs.isConnected).toBe(true);
    expect(mountedNodeLogs.closest('[aria-hidden="true"]')).not.toBeNull();
    expect(hoistedRefs.nodeLogsTabProps.current).toMatchObject({ isActive: false });
  });

  it('shows the retained node-log error boundary when node logs fail to render', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    hoistedRefs.nodeLogsError.current = new Error('node logs render failed');

    await renderContent({
      activeTab: 'logs',
      objectData: {
        kind: 'Node',
        group: '',
        version: 'v1',
        name: 'node-1',
        clusterId: 'alpha:ctx',
      },
    });

    expect(container.textContent).toContain('Failed to load Logs');
    consoleError.mockRestore();
  });

  it('does not render logs viewer when capability is missing', async () => {
    await renderContent({
      activeTab: 'logs',
      capabilities: { ...baseProps.capabilities, hasObjPanelLogs: false },
    });
    expect(hoistedRefs.logViewerProps.current).toBeNull();
  });

  it('renders shell tab when active and capability present', async () => {
    const pod = {
      clusterId: 'alpha:ctx',
      group: '',
      version: 'v1',
      kind: 'Pod',
      namespace: 'team-a',
      name: 'api',
    };
    await renderContent({
      activeTab: 'shell',
      objectData: { ...pod, clusterName: 'alpha' },
      capabilities: { ...baseProps.capabilities, hasShell: true },
      capabilityReasons: { shell: 'reason', debug: 'debug-reason' },
    });
    // The tab receives the object's complete identity, never a rebuilt Pod reference.
    expect(hoistedRefs.shellTabProps.current).toMatchObject({
      target: pod,
      isActive: true,
      disabledReason: 'reason',
      debugDisabledReason: 'debug-reason',
      availableContainers: [],
    });
  });

  it('does not render shell tab when capability is missing', async () => {
    await renderContent({
      activeTab: 'shell',
      capabilities: { ...baseProps.capabilities, hasShell: false },
    });
    expect(hoistedRefs.shellTabProps.current).toBeNull();
  });

  it('renders the active events tab with the panel scope', async () => {
    await renderContent({ activeTab: 'events' });

    expect(hoistedRefs.eventsTabProps.current).toMatchObject({
      objectData: baseProps.objectData,
      isActive: true,
      eventsScope: baseProps.eventsScope,
    });
  });

  it('passes capability information to YAML tab', async () => {
    await renderContent({
      activeTab: 'yaml',
      capabilityReasons: { editYaml: 'forbidden' },
      capabilities: { ...baseProps.capabilities, canEditYaml: false },
    });
    expect(hoistedRefs.yamlTabProps.current).toMatchObject({
      scope: baseProps.detailScope,
      canEdit: false,
      editDisabledReason: 'forbidden',
    });
  });

  it('keeps an opened YAML editor mounted while another tab is active', async () => {
    await renderContent({ activeTab: 'yaml' });
    const mountedYaml = requireValue(
      container.querySelector<HTMLElement>('[data-testid="yaml-tab"]'),
      'expected mounted YAML tab'
    );

    await renderContent({ activeTab: 'details' });

    expect(mountedYaml.isConnected).toBe(true);
    expect(mountedYaml.closest('[aria-hidden="true"]')).not.toBeNull();
    expect(hoistedRefs.yamlTabProps.current).toMatchObject({ isActive: false });

    await renderContent({ activeTab: 'yaml' });
    expect(container.querySelector('[data-testid="yaml-tab"]')).toBe(mountedYaml);
  });

  it('keeps a visited Metrics tab mounted but inactive while another tab is shown', async () => {
    const pod = {
      kind: 'Pod',
      name: 'api-1',
      namespace: 'team-a',
      clusterId: 'cluster-1',
      group: '',
      version: 'v1',
    };
    // The tab reads the panel's complete reference and its details from the details props.
    const podDetail = objectDetailOf('pod', { cpuUsage: '100m' });
    const detailTabProps = {
      ...requireValue(baseProps.detailTabProps, 'expected detail tab props'),
      objectData: pod,
      detailModel: buildObjectDetailModel(pod, podDetail),
    };
    const podProps = { objectData: pod, detailTabProps };
    await renderContent({ activeTab: 'details', ...podProps });
    expect(container.querySelector('[data-testid="metrics-tab"]')).toBeNull();

    await renderContent({ activeTab: 'metrics', ...podProps });
    const mountedMetrics = requireValue(
      container.querySelector<HTMLElement>('[data-testid="metrics-tab"]'),
      'expected mounted Metrics tab'
    );
    expect(hoistedRefs.metricsTabProps.current).toMatchObject({
      objectData: pod,
      detail: podDetail,
      isPanelOpen: true,
      panelId: baseProps.panelId,
    });

    // Its charts survive the tab switch, and collection continues while the panel is visible.
    await renderContent({ activeTab: 'details', ...podProps });
    expect(mountedMetrics.isConnected).toBe(true);
    expect(mountedMetrics.closest('[aria-hidden="true"]')).not.toBeNull();
    // Live collection continues while the panel itself is visible.
    expect(hoistedRefs.metricsTabProps.current).toMatchObject({ isPanelOpen: true });

    await renderContent({ activeTab: 'metrics', ...podProps });
    expect(container.querySelector('[data-testid="metrics-tab"]')).toBe(mountedMetrics);

    // A hidden panel (dock-group switch, closed) stops it too.
    await renderContent({
      activeTab: 'metrics',
      ...podProps,
      isPanelOpen: false,
    });
    expect(hoistedRefs.metricsTabProps.current).toMatchObject({ isPanelOpen: false });
  });

  it('renders helm manifest and values tabs with scope', async () => {
    await renderContent({ activeTab: 'manifest' });
    expect(hoistedRefs.manifestTabProps.current).toMatchObject({
      scope: baseProps.helmScope,
      isActive: true,
    });

    await renderContent({ activeTab: 'values' });
    expect(hoistedRefs.valuesTabProps.current).toMatchObject({
      scope: baseProps.helmScope,
      isActive: true,
      panelId: baseProps.panelId,
    });
  });

  // A CustomResourceDefinition's Explain tab explains the custom kind it
  // defines (not CustomResourceDefinition itself), read from its details.
  it('explains the kind a CustomResourceDefinition defines', async () => {
    const definition = {
      kind: 'CustomResourceDefinition',
      group: 'apiextensions.k8s.io',
      version: 'v1',
      name: 'certificates.cert-manager.io',
      clusterId: 'cluster-1',
    };
    const detailTabProps = requireValue(baseProps.detailTabProps, 'expected detail tab props');
    await renderContent({
      activeTab: 'explain',
      objectData: definition,
      detailTabProps: {
        ...detailTabProps,
        objectData: definition,
        detailModel: buildObjectDetailModel(
          definition,
          objectDetailOf('customresourcedefinition', {
            group: 'cert-manager.io',
            preferredVersion: 'v1',
            versions: [
              { name: 'v1beta1', served: true, storage: true },
              { name: 'v1', served: true, storage: false },
            ],
            names: { plural: 'certificates', kind: 'Certificate' },
          })
        ),
      },
    });

    expect(hoistedRefs.explainTabProps.current).toMatchObject({
      isActive: true,
      kind: {
        clusterId: 'cluster-1',
        group: 'cert-manager.io',
        version: 'v1',
        kind: 'Certificate',
        resource: 'certificates',
      },
    });
  });

  it('shows the details failure when Explain cannot identify the defined kind', async () => {
    const definition = {
      kind: 'CustomResourceDefinition',
      group: 'apiextensions.k8s.io',
      version: 'v1',
      name: 'certificates.cert-manager.io',
      clusterId: 'cluster-1',
    };
    const detailTabProps = requireValue(baseProps.detailTabProps, 'expected detail tab props');
    await renderContent({
      activeTab: 'explain',
      objectData: definition,
      detailTabProps: {
        ...detailTabProps,
        objectData: definition,
        detailModel: buildObjectDetailModel(definition, null),
        detailsLoading: false,
        detailsError: 'CRD request was forbidden',
      },
    });

    expect(container.querySelector('[role="alert"]')?.textContent).toContain('forbidden');
  });

  it('renders pods tab when active', async () => {
    await renderContent({ activeTab: 'pods' });
    expect(hoistedRefs.podsTabProps.current).toMatchObject({
      isActive: true,
    });
  });

  it('renders a close button when the object is deleted and closes the tab', async () => {
    const onClosePanel = vi.fn();
    await renderContent({
      resourceDeleted: true,
      deletedResourceName: 'api',
      onClosePanel,
    });

    const closeButton = container.querySelector('button');
    expect(closeButton?.textContent).toBe('Close');

    act(() => {
      closeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });

    expect(onClosePanel).toHaveBeenCalledTimes(1);
    expect(container.textContent).toContain('Object not found');
    expect(container.textContent).toContain('api is no longer available.');
  });
});
