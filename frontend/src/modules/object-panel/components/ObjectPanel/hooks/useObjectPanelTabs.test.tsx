/**
 * frontend/src/modules/object-panel/components/ObjectPanel/hooks/useObjectPanelTabs.test.tsx
 *
 * The object panel's tab list and its number-key shortcuts, inside the app
 * shell with the real keyboard provider and shortcut routing. Only the backend
 * boundary is faked (test-utils/appState). The probe owns the active tab as
 * ObjectPanel's panel state does, and keys are pressed on the document.
 */

import { useObjectPanelTabs } from '@modules/object-panel/components/ObjectPanel/hooks/useObjectPanelTabs';
import type {
  ComputedCapabilities,
  PanelObjectData,
  ViewType,
} from '@modules/object-panel/components/ObjectPanel/types';
import { act, useState } from 'react';
import { describe, expect, it } from 'vitest';
import {
  installAppStateHarness,
  type MountedApp,
  type ObjectIdentity,
  type TestCluster,
} from '@/test-utils/appState/harness';

const app = installAppStateHarness();

const baseCapabilities: ComputedCapabilities = {
  hasObjPanelLogs: true,
  hasShell: false,
  shellPending: false,
  canEditYaml: true,
};

const deployment: ObjectIdentity = {
  group: 'apps',
  version: 'v1',
  kind: 'Deployment',
  namespace: 'team-a',
  name: 'api',
};
const helmRelease: ObjectIdentity = {
  group: 'helm.sh',
  version: 'v3',
  kind: 'HelmRelease',
  namespace: 'team-a',
  name: 'shop',
};
const node: ObjectIdentity = {
  group: '',
  version: 'v1',
  kind: 'Node',
  namespace: '',
  name: 'node-1',
};
const pod: ObjectIdentity = {
  group: '',
  version: 'v1',
  kind: 'Pod',
  namespace: 'team-a',
  name: 'api-123',
};

interface TabsProbeProps {
  objectData: PanelObjectData | null;
  capabilities?: ComputedCapabilities;
  isHelmRelease?: boolean;
  isOpen?: boolean;
  initialTab?: ViewType;
}

let shownLabels: string[] = [];

function TabsProbe({
  objectData,
  capabilities = baseCapabilities,
  isHelmRelease = false,
  isOpen = true,
  initialTab = 'details',
}: Readonly<TabsProbeProps>) {
  const [activeTab, setActiveTab] = useState<ViewType>(initialTab);
  const { availableTabs } = useObjectPanelTabs({
    capabilities,
    objectData,
    isHelmRelease,
    isOpen,
    setActiveTab,
    currentTab: activeTab,
  });
  shownLabels = availableTabs.map((tab) => tab.label);
  return <output data-active-tab={activeTab} />;
}

describe('useObjectPanelTabs', () => {
  let dev: TestCluster;
  let view: MountedApp;

  const start = async () => {
    shownLabels = [];
    dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['team-a']);
    view = await app.render(null);
  };

  /** The object in the test cluster, with complete identity. */
  const inCluster = (identity: ObjectIdentity): PanelObjectData => app.object(dev, identity).ref;

  const activeTab = () =>
    view.container.querySelector('[data-active-tab]')?.getAttribute('data-active-tab');

  const press = async (key: string) => {
    await act(async () => {
      document.body.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
    });
  };

  it('returns workload tabs excluding manifest/values for non-Helm resources', async () => {
    await start();
    await view.show(<TabsProbe objectData={inCluster(deployment)} />);

    expect(shownLabels).toEqual(['Details', 'Map', 'Pods', 'Logs', 'Metrics', 'Events', 'YAML']);
  });

  it.each([
    node,
    deployment,
    { ...deployment, kind: 'StatefulSet' },
    { ...deployment, kind: 'DaemonSet' },
  ])('offers the Metrics tab for a $kind, which has live metrics', async (identity) => {
    await start();
    await view.show(<TabsProbe objectData={inCluster(identity)} />);

    expect(shownLabels).toContain('Metrics');
  });

  it.each([
    { ...deployment, kind: 'ReplicaSet' },
    { ...deployment, group: 'batch', kind: 'Job' },
    { ...deployment, group: '', kind: 'ConfigMap' },
    // A custom resource that shares a built-in kind name has no metrics-server data.
    { ...deployment, group: 'example.com', version: 'v1alpha1' },
  ])(
    'omits the Metrics tab for a $kind in "$group", which has no live metrics',
    async (identity) => {
      await start();
      await view.show(<TabsProbe objectData={inCluster(identity)} />);

      expect(shownLabels).not.toContain('Metrics');
    }
  );

  // A custom resource whose kind name matches a built-in kind (here a Volcano Job)
  // is not that kind: it gets none of the built-in kind's tabs.
  // A CustomResourceDefinition defines a kind; its panel explains that kind's schema.
  it('offers Explain for a CustomResourceDefinition and for no other kind', async () => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster({
          group: 'apiextensions.k8s.io',
          version: 'v1',
          kind: 'CustomResourceDefinition',
          namespace: '',
          name: 'certificates.cert-manager.io',
        })}
      />
    );
    // Explain follows Details; the probe's capabilities add the generic tabs after it.
    expect(shownLabels.slice(0, 2)).toEqual(['Details', 'Explain']);

    await view.show(<TabsProbe objectData={inCluster(deployment)} />);
    expect(shownLabels).not.toContain('Explain');
  });

  it('gives a custom resource named like a built-in kind no Pods tab', async () => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster({
          ...deployment,
          group: 'batch.volcano.sh',
          version: 'v1alpha1',
          kind: 'Job',
        })}
      />
    );

    expect(shownLabels).not.toContain('Pods');
  });

  it('lists a ReplicaSet’s pods but offers no metrics for it', async () => {
    await start();
    await view.show(<TabsProbe objectData={inCluster({ ...deployment, kind: 'ReplicaSet' })} />);

    expect(shownLabels).toEqual(['Details', 'Map', 'Pods', 'Logs', 'Events', 'YAML']);
  });

  it('lists a CronJob’s jobs, not its pods', async () => {
    await start();
    await view.show(
      <TabsProbe objectData={inCluster({ ...deployment, group: 'batch', kind: 'CronJob' })} />
    );

    expect(shownLabels).toEqual(['Details', 'Map', 'Jobs', 'Logs', 'Events', 'YAML']);
  });

  it('omits the Shell tab when capability is disabled', async () => {
    await start();
    await view.show(<TabsProbe objectData={inCluster(pod)} />);

    expect(shownLabels).toEqual(['Details', 'Map', 'Logs', 'Metrics', 'Events', 'YAML']);
  });

  it('includes the Shell tab for pods when capability is available', async () => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster(pod)}
        capabilities={{ ...baseCapabilities, hasShell: true }}
      />
    );

    expect(shownLabels).toEqual(['Details', 'Map', 'Logs', 'Metrics', 'Events', 'YAML', 'Shell']);
  });

  it('includes the Shell tab for nodes when the node shell is available', async () => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster(node)}
        capabilities={{ ...baseCapabilities, hasObjPanelLogs: false, hasShell: true }}
      />
    );

    expect(shownLabels).toEqual(['Details', 'Map', 'Pods', 'Metrics', 'Events', 'YAML', 'Shell']);
  });

  it('uses the Logs tab for node objects rather than a separate node logs tab', async () => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster(node)}
        capabilities={{ ...baseCapabilities, hasObjPanelLogs: true }}
      />
    );

    expect(shownLabels).toEqual(['Details', 'Map', 'Pods', 'Logs', 'Metrics', 'Events', 'YAML']);
  });

  it('includes map/manifest/values and omits events/yaml for Helm releases', async () => {
    await start();
    await view.show(<TabsProbe isHelmRelease objectData={inCluster(helmRelease)} />);

    expect(shownLabels).toEqual(['Details', 'Map', 'Logs', 'Manifest', 'Values']);
  });

  it('hides events and YAML tabs for Event objects', async () => {
    await start();
    await view.show(
      <TabsProbe objectData={inCluster({ ...pod, kind: 'Event', name: 'warning' })} />
    );

    expect(shownLabels).toEqual(['Details', 'Logs']);
  });

  it.each(['ValidatingWebhookConfiguration', 'MutatingWebhookConfiguration'])(
    'hides the Map tab for a %s, which the object map does not support',
    async (kind) => {
      await start();
      await view.show(
        <TabsProbe
          objectData={inCluster({
            group: 'admissionregistration.k8s.io',
            version: 'v1',
            kind,
            namespace: '',
            name: 'admission-webhooks',
          })}
        />
      );

      expect(shownLabels).toEqual(['Details', 'Logs', 'Events', 'YAML']);
    }
  );

  it('hides the Map tab for custom resources', async () => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster({
          group: 'example.com',
          version: 'v1',
          kind: 'Widget',
          namespace: 'team-a',
          name: 'gadget',
        })}
      />
    );

    expect(shownLabels).toEqual(['Details', 'Logs', 'Events', 'YAML']);
  });

  // An add-on family with its own tab shows it right after Details, named for the family; the
  // family is known from the object's identity, so the tab is there before details load.
  it.each([
    ['Application', 'applications'],
    ['ApplicationSet', 'applicationsets'],
    ['AppProject', 'appprojects'],
  ])('offers an Argo CD tab right after Details for an Argo CD %s', async (kind) => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster({
          group: 'argoproj.io',
          version: 'v1alpha1',
          kind,
          namespace: 'team-a',
          name: 'shop',
        })}
      />
    );

    expect(shownLabels).toEqual(['Details', 'Argo CD', 'Logs', 'Events', 'YAML']);
  });

  it('offers no family tab to an add-on family without one or to other Argo products', async () => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster({
          group: 'cert-manager.io',
          version: 'v1',
          kind: 'Certificate',
          namespace: 'team-a',
          name: 'web-tls',
        })}
      />
    );
    expect(shownLabels).toEqual(['Details', 'Logs', 'Events', 'YAML']);

    await view.show(
      <TabsProbe
        objectData={inCluster({
          group: 'argoproj.io',
          version: 'v1alpha1',
          kind: 'Workflow',
          namespace: 'team-a',
          name: 'build',
        })}
      />
    );
    expect(shownLabels).toEqual(['Details', 'Logs', 'Events', 'YAML']);
  });

  // Representative cluster-scoped, RBAC, and core kinds; objectPanelRef.test.ts owns the table.
  it.each([
    { group: 'networking.k8s.io', version: 'v1', kind: 'IngressClass', namespace: '' },
    { group: 'rbac.authorization.k8s.io', version: 'v1', kind: 'RoleBinding', namespace: 'team-a' },
    { group: '', version: 'v1', kind: 'ConfigMap', namespace: 'team-a' },
  ])('keeps the Map tab for a $kind, which the object map supports', async (identity) => {
    await start();
    await view.show(<TabsProbe objectData={inCluster({ ...identity, name: 'public' })} />);

    expect(shownLabels).toContain('Map');
  });

  // Kind facets need the complete identity too, so no kind-dependent tab shows.
  it('hides the Map and kind tabs for supported kinds when the object reference is incomplete', async () => {
    await start();
    await view.show(
      <TabsProbe objectData={{ kind: 'Deployment', name: 'api', namespace: 'team-a' }} />
    );

    expect(shownLabels).toEqual(['Details', 'Logs', 'Events', 'YAML']);
  });

  it('falls back to details when the active tab becomes unavailable', async () => {
    await start();
    await view.show(
      <TabsProbe
        objectData={inCluster(deployment)}
        capabilities={{ ...baseCapabilities, hasObjPanelLogs: false }}
        initialTab="logs"
      />
    );

    expect(activeTab()).toBe('details');
  });

  // Open Shell opens a fresh panel on its Shell tab, whose pods/exec check has
  // not answered yet; the view must survive until the check decides the tab.
  it('keeps a requested Shell view while its permission check runs, then falls back once denied', async () => {
    await start();
    const probe = (shellPending: boolean) => (
      <TabsProbe
        objectData={inCluster(pod)}
        capabilities={{ ...baseCapabilities, shellPending }}
        initialTab="shell"
      />
    );

    await view.show(probe(true));
    expect(shownLabels).not.toContain('Shell');
    expect(activeTab()).toBe('shell');

    await view.show(probe(false));
    expect(activeTab()).toBe('details');
  });

  describe('number-key shortcuts', () => {
    it('switch to the visible tab at each position', async () => {
      await start();
      await view.show(<TabsProbe objectData={inCluster(deployment)} />);

      // Deployment tabs: Details, Map, Pods, Logs, Metrics, Events, YAML.
      await press('4');
      expect(activeTab()).toBe('logs');
      await press('5');
      expect(activeTab()).toBe('metrics');
      await press('7');
      expect(activeTab()).toBe('yaml');
      await press('1');
      expect(activeTab()).toBe('details');
    });

    it('leave no gap where a tab is hidden', async () => {
      await start();
      await view.show(
        <TabsProbe
          objectData={inCluster(deployment)}
          capabilities={{ ...baseCapabilities, hasObjPanelLogs: false }}
        />
      );

      // Without Logs: Details, Map, Pods, Metrics, Events, YAML.
      await press('4');
      expect(activeTab()).toBe('metrics');
      await press('7');
      expect(activeTab()).toBe('metrics');
    });

    it("follow a Helm release's own tabs", async () => {
      await start();
      await view.show(<TabsProbe isHelmRelease objectData={inCluster(helmRelease)} />);

      // Details, Map, Logs, Manifest, Values.
      await press('4');
      expect(activeTab()).toBe('manifest');
      await press('5');
      expect(activeTab()).toBe('values');
    });

    it('are ignored while the panel is closed', async () => {
      await start();
      await view.show(<TabsProbe objectData={inCluster(deployment)} isOpen={false} />);

      await press('2');

      expect(activeTab()).toBe('details');
    });
  });
});
