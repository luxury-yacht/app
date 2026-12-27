/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Yaml/yamlDraftLifetime.test.tsx
 *
 * An unsaved YAML edit is the user's work: it stays with its panel until they
 * save it, discard it, or close the panel. Runs in the full app with a Pod
 * panel docked by its layout; only the backend boundary is faked
 * (test-utils/appState). The CodeMirror editor is stubbed with a textarea.
 */

import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { requireValue } from '@/test-utils/requireValue';

vi.mock('@uiw/react-codemirror', () => ({
  __esModule: true,
  default: ({
    value,
    readOnly,
    onChange,
  }: {
    value: string;
    readOnly: boolean;
    onChange: (value: string) => void;
  }) => (
    <textarea
      data-testid="editor"
      value={value}
      readOnly={readOnly}
      onChange={(event) => onChange(event.target.value)}
    />
  ),
  ExternalChange: {},
}));

const app = installAppStateHarness();
const pod = { group: '', version: 'v1', kind: 'Pod', namespace: 'default', name: 'demo' };

const podYaml = ({ image = 'demo:v1', uid = 'uid-1', version = '123', extra = '' } = {}) =>
  `apiVersion: v1
kind: Pod
metadata:
  name: demo
  namespace: default
  uid: ${uid}
  resourceVersion: "${version}"
spec:
${extra}  containers:
    - name: demo
      image: ${image}
`;

let dev: TestCluster;
let staging: TestCluster;
let view: MountedApp;
let panel: ReturnType<typeof app.servePanel>;

// backend/refresh/snapshot/object_content.go: the object's YAML snapshot.
const serveYaml = (yaml: string) =>
  app.snapshots.serve('object-yaml', requireValue(panel.scopes.detailScope, 'pod scope'), {
    clusterId: dev.clusterId,
    clusterName: dev.clusterName,
    yaml,
  });

const servePod = () => {
  panel = app.servePanel(dev, pod);
};

const deletePod = () => {
  const gone = makeErrorStatus('NotFound', 'pods "demo" not found', {
    ref: { clusterId: dev.clusterId, ...pod },
  });
  const scope = requireValue(panel.scopes.detailScope, 'pod scope');
  app.snapshots.fail('object-details', scope, gone);
  app.snapshots.fail('object-yaml', scope, gone);
};

/** Runs the panel's polls, at most 10 s apart (core/refresh/types.generated.ts). */
const poll = async (ms = 11_000) => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
  await app.settle();
};

const click = async (element: HTMLElement | null | undefined, name: string) => {
  const target = requireValue(element, name);
  await act(async () => target.click());
  await app.settle();
};

const button = (name: string) =>
  Array.from(document.querySelectorAll<HTMLButtonElement>('button')).find(
    (candidate) =>
      candidate.getAttribute('aria-label') === name || candidate.textContent?.trim() === name
  );
const clickButton = (name: string) => click(button(name), name);

const panelTab = (label: string) =>
  Array.from(document.querySelectorAll<HTMLElement>('[role="tab"]')).find(
    (tab) => tab.textContent?.trim() === label && tab.closest('.object-panel-body')
  );

const editor = () => document.querySelector<HTMLTextAreaElement>('[data-testid="editor"]');
const isEditing = () => editor()?.readOnly === false;

const type = async (yaml: string) => {
  const field = requireValue(editor(), 'YAML editor');
  await act(async () => {
    const setValue = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set;
    setValue?.call(field, yaml);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await app.settle();
};

const openPanel = async () => {
  view = await app.mountApp();
  await act(async () => view.owners().objectPanel.openWithObject(panel.ref));
  await app.settle();
  await click(panelTab('YAML'), 'YAML tab');
};

const editImage = async () => {
  await clickButton('Edit YAML');
  await type(podYaml({ image: 'demo:mine' }));
};

const closeDev = async () => {
  await act(async () => {
    await view.owners().kubeconfig.closeKubeconfig(dev.selection);
  });
  await app.settle();
};

beforeEach(async () => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  staging = app.cluster({ name: 'dev', context: 'staging' });
  for (const cluster of [dev, staging]) {
    app.namespaces(cluster, ['default']);
    app.startScreen(cluster);
  }
  app.backend.answer('IsWorkloadHPAManaged', () => false);
  app.backend.answer('AppendPanelMetricSample', () => undefined);
  app.backend.answer('CloseClusterView', () => true);
  servePod();
  serveYaml(podYaml());
});

afterEach(() => {
  vi.useRealTimers();
});

describe('an unsaved YAML edit', () => {
  it('is still there after another cluster was shown', async () => {
    await openPanel();
    await editImage();

    await view.selectCluster(staging);
    expect(editor()).toBeNull();
    await view.selectCluster(dev);

    expect(isEditing()).toBe(true);
    expect(editor()?.value).toContain('demo:mine');

    await clickButton('Cancel edit');
    await view.selectCluster(staging);
    await view.selectCluster(dev);
    expect(editor()?.value).toContain('demo:v1');
  });

  it('keeps its cluster open, and is brought forward, when that cluster is closed from the background', async () => {
    await openPanel();
    await editImage();
    await click(panelTab('Details'), 'Details tab');
    await view.selectCluster(staging);

    await closeDev();

    expect(app.backend.calls('CloseClusterView')).toEqual([]);
    expect(view.owners().kubeconfig.selectedClusterId).toBe(dev.clusterId);
    expect(isEditing()).toBe(true);
    expect(editor()?.value).toContain('demo:mine');
    app.errors.take(() => true);

    await clickButton('Cancel edit');
    await view.selectCluster(staging);
    await closeDev();
    expect(app.backend.calls('CloseClusterView')).toHaveLength(1);
  });

  it('is still there, with the reason, when its save fails while another cluster is shown', async () => {
    app.backend.answer('CheckObjectYamlOwnership', () => ({ conflicts: [] }));
    app.backend.answer('ApplyObjectYaml', () => {
      throw makeErrorStatus('Forbidden', 'admission webhook denied the request', {});
    });
    await openPanel();
    await editImage();
    const applied = app.backend.hold('ApplyObjectYaml');
    await clickButton('Save YAML');

    await view.selectCluster(staging);
    await act(async () => applied());
    await app.settle();
    await view.selectCluster(dev);

    expect(isEditing()).toBe(true);
    expect(editor()?.value).toContain('demo:mine');
    expect(document.body.textContent).toContain('admission webhook denied the request');
    app.errors.take(() => true);
  });

  it('stays in the editor when its object is deleted, and is offered for copying once it is recreated', async () => {
    vi.useFakeTimers();
    await openPanel();
    await editImage();

    deletePod();
    await poll();
    expect(isEditing()).toBe(true);
    expect(editor()?.value).toContain('demo:mine');
    expect(document.body.textContent).toContain('pods "demo" not found');

    servePod();
    serveYaml(podYaml({ uid: 'uid-2', version: '200' }));
    await poll();
    expect(editor()?.value).toContain('demo:mine');
    expect(button('Copy draft')).toBeDefined();
    app.errors.take(() => true);
  });

  it('stays in the editor when a background refresh fails', async () => {
    vi.useFakeTimers();
    await openPanel();
    await editImage();

    app.snapshots.fail(
      'object-yaml',
      requireValue(panel.scopes.detailScope, 'pod scope'),
      makeErrorStatus('ServiceUnavailable', 'etcd leader changed', {})
    );
    await poll();

    expect(isEditing()).toBe(true);
    expect(editor()?.value).toContain('demo:mine');
    app.errors.take(() => true);
  });

  it('keeps text that cannot be read, and says why, also when the object changes', async () => {
    vi.useFakeTimers();
    await openPanel();
    await clickButton('Edit YAML');
    const unreadable = podYaml({ extra: '  hostname: *.example.com\n' });

    await type(unreadable);
    await poll(1_000);
    expect(document.body.textContent).toContain('line 9');
    expect(button('Save YAML')?.disabled).toBe(true);

    serveYaml(podYaml({ version: '456', image: 'demo:theirs' }));
    await poll();
    expect(isEditing()).toBe(true);
    expect(editor()?.value).toBe(unreadable);
    expect(document.body.textContent).toContain('line 9');

    await type(podYaml({ extra: '  hostname: "*.example.com"\n' }));
    await poll(1_000);
    expect(document.body.textContent).not.toContain('line 9');
    expect(document.body.textContent).toContain('demo:theirs');
  });

  it('cannot be typed into while a merge that replaces it is running', async () => {
    vi.useFakeTimers();
    await openPanel();
    await editImage();
    const live = podYaml({ version: '456', extra: '  hostname: theirs\n' });
    serveYaml(live);
    await poll();
    app.backend.answer('MergeObjectYamlWithLatest', () => ({
      currentYAML: live,
      mergedYAML: podYaml({ image: 'demo:mine', version: '456', extra: '  hostname: theirs\n' }),
      resourceVersion: '456',
    }));
    const merged = app.backend.hold('MergeObjectYamlWithLatest');

    await clickButton('Merge changes and continue editing');
    expect(isEditing()).toBe(false);
    expect(button('Save YAML')?.disabled).toBe(true);

    await act(async () => merged());
    await app.settle();
    expect(isEditing()).toBe(true);
    expect(editor()?.value).toContain('demo:mine');
    expect(editor()?.value).toContain('hostname: theirs');
  });
});

describe('a deleted object’s panel', () => {
  it('shows the object again once it is recreated', async () => {
    vi.useFakeTimers();
    await openPanel();
    deletePod();
    await poll();
    expect(document.body.textContent).toContain('demo is no longer available.');

    // The NotFound repeats while the object is gone.
    await poll();
    expect(document.body.textContent).toContain('demo is no longer available.');

    servePod();
    serveYaml(podYaml({ uid: 'uid-2', version: '200' }));
    await poll();
    expect(document.body.textContent).not.toContain('demo is no longer available.');
    expect(editor()?.value).toContain('uid-2');
    app.errors.take(() => true);
  });
});

describe('after a save', () => {
  const saved = (version: string, phase: string, uid = 'uid-1') =>
    `${podYaml({ image: 'demo:mine', version, uid })}status:\n  phase: ${phase}\n`;

  beforeEach(() => {
    app.backend.answer('CheckObjectYamlOwnership', () => ({ conflicts: [] }));
    app.backend.answer('ApplyObjectYaml', () => ({ resourceVersion: '456' }));
    app.backend.answer('GetObjectYAMLByGVK', () => saved('456', 'Pending'));
  });

  it('keeps following the object, and the one that replaces it', async () => {
    vi.useFakeTimers();
    await openPanel();
    await editImage();
    serveYaml(saved('457', 'Running'));
    await clickButton('Save YAML');
    await poll();
    expect(editor()?.value).toContain('phase: Running');

    deletePod();
    await poll();
    servePod();
    serveYaml(saved('900', 'Pending', 'uid-2'));
    await poll();
    expect(editor()?.value).toContain('uid-2');
    app.errors.take(() => true);
  });

  it('shows the saved YAML until the watched object catches up', async () => {
    await openPanel();
    await editImage();
    await clickButton('Save YAML');

    expect(isEditing()).toBe(false);
    expect(editor()?.value).toContain('demo:mine');
  });

  it('keeps showing the saved YAML when an older version of the object arrives late', async () => {
    vi.useFakeTimers();
    await openPanel();
    await editImage();
    const applied = app.backend.hold('ApplyObjectYaml');
    await clickButton('Save YAML');
    // Changes made to the object before the save, delivered while it runs and after it.
    serveYaml(`${podYaml({ version: '124' })}status:\n  phase: Pending\n`);
    await poll();
    serveYaml(`${podYaml({ version: '125' })}status:\n  phase: Running\n`);
    await act(async () => applied());
    await app.settle();
    await poll();

    expect(editor()?.value).toContain('demo:mine');
    expect(document.body.textContent).not.toContain('changed again after save');
  });

  // A cluster rebuilt under the same context starts its versions over.
  it('shows the object that replaced it, even with a lower version', async () => {
    vi.useFakeTimers();
    await openPanel();
    await editImage();
    app.backend.answer('GetObjectYAMLByGVK', () => {
      throw makeErrorStatus('ServiceUnavailable', 'etcd leader changed', {});
    });
    await clickButton('Save YAML');
    servePod();
    serveYaml(podYaml({ uid: 'uid-2', version: '50' }));
    await poll();

    expect(editor()?.value).toContain('uid-2');
    app.errors.take(() => true);
  });

  it('locks a second save until it finishes, whenever the first one’s refresh lands', async () => {
    await openPanel();
    await editImage();
    let refreshed: (() => void) | undefined;
    const firstRefresh = new Promise<undefined>((resolve) => {
      refreshed = () => resolve(undefined);
    });
    app.snapshots.respond(({ domain }) => (domain === 'object-yaml' ? firstRefresh : undefined));
    await clickButton('Save YAML');
    await clickButton('Edit YAML');
    await type(podYaml({ image: 'demo:second', version: '456' }));
    const applied = app.backend.hold('ApplyObjectYaml');
    await clickButton('Save YAML');

    await act(async () => refreshed?.());
    await app.settle();
    expect(isEditing()).toBe(false);

    await act(async () => applied());
    await app.settle();
  });
});

describe('after a merge', () => {
  it('keeps following the object', async () => {
    vi.useFakeTimers();
    await openPanel();
    await editImage();
    const theirs = '  hostname: theirs\n';
    serveYaml(podYaml({ version: '456', extra: theirs }));
    await poll();
    app.backend.answer('MergeObjectYamlWithLatest', () => ({
      currentYAML: podYaml({ version: '457', extra: theirs }),
      mergedYAML: podYaml({ image: 'demo:mine', version: '457', extra: theirs }),
      resourceVersion: '457',
    }));
    // The object moves on before the panel reads the version it merged.
    serveYaml(podYaml({ version: '458', extra: theirs }));
    await clickButton('Merge changes and continue editing');
    await clickButton('Cancel edit');

    serveYaml(podYaml({ image: 'demo:v2', version: '500', extra: theirs }));
    await poll();
    expect(editor()?.value).toContain('demo:v2');
  });

  it('does not report the merged changes as new when an older version arrives late', async () => {
    vi.useFakeTimers();
    await openPanel();
    await editImage();
    const theirs = '  hostname: theirs\n';
    serveYaml(podYaml({ version: '200', extra: theirs }));
    await poll();
    const later = '  hostname: later\n';
    app.backend.answer('MergeObjectYamlWithLatest', () => ({
      currentYAML: podYaml({ version: '300', extra: later }),
      mergedYAML: podYaml({ image: 'demo:mine', version: '300', extra: later }),
      resourceVersion: '300',
    }));
    const merged = app.backend.hold('MergeObjectYamlWithLatest');
    await clickButton('Merge changes and continue editing');
    serveYaml(`${podYaml({ version: '201', extra: theirs })}status:\n  phase: Running\n`);
    await poll();
    await act(async () => merged());
    await app.settle();

    expect(button('Merge changes and continue editing')).toBeUndefined();
  });
});

describe('an object replaced while its edit is being saved', () => {
  it('cannot be switched to until the save settles', async () => {
    vi.useFakeTimers();
    app.backend.answer('CheckObjectYamlOwnership', () => ({ conflicts: [] }));
    app.backend.answer('ApplyObjectYaml', () => {
      throw makeErrorStatus('Forbidden', 'denied', {});
    });
    await openPanel();
    await editImage();
    const applied = app.backend.hold('ApplyObjectYaml');
    await clickButton('Save YAML');
    servePod();
    serveYaml(podYaml({ uid: 'uid-2', version: '900' }));
    await poll();
    expect(button('Edit the new object')?.disabled).toBe(true);

    await act(async () => applied());
    await app.settle();
    expect(button('Edit the new object')?.disabled).toBe(false);
    app.errors.take(() => true);
  });
});
