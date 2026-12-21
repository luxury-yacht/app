/**
 * frontend/src/shared/components/kubernetes/ActionsMenu.integration.test.tsx
 *
 * The permission pipeline behind an object panel's Actions menu, end to end:
 * the panel queries its namespace's permissions on open, and the menu looks
 * them up under the same keys. Pins the spec-emit ↔ lookup key agreement for
 * pod actions — the contract behind "pod Details menu is missing Port Forward
 * / Delete" regressions — and the Helm release rollback and delete the menu
 * leads to.
 * Runs the full app with real panels and the real permission store over a
 * faked backend (test-utils/appState).
 */

import { OBJECT_ACTION_IDS } from '@shared/actions/objectActionContract';
import { act } from 'react';
import { describe, expect, it } from 'vitest';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { objectDetailOf } from '@/test-utils/objectDetail';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();

const buttonNamed = (scope: ParentNode, name: string): HTMLButtonElement =>
  requireValue(
    Array.from(scope.querySelectorAll<HTMLButtonElement>('button')).find(
      (button) => button.textContent?.trim() === name
    ),
    `expected a ${name} button`
  );

describe('ActionsMenu + real permission store', () => {
  it('offers an enabled Port Forward and Delete for a pod once its namespace permissions load', async () => {
    const dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['team-a']);
    app.startScreen(dev);
    const pod = app.servePanel(
      dev,
      { group: '', version: 'v1', kind: 'Pod', namespace: 'team-a', name: 'api-123' },
      objectDetailOf('pod', {
        name: 'api-123',
        namespace: 'team-a',
        status: 'Running',
        ready: '1/1',
        containers: [{ name: 'api', image: 'api:1', ports: ['8080/TCP'] }],
      })
    );
    const view = await app.mountApp();
    await act(async () => {
      view.owners().objectPanel.openWithObject(pod.ref);
    });
    await app.settle();

    expect(
      app.backend.calls('QueryPermissions').flatMap(([queries]) => queries ?? [])
    ).toContainEqual(expect.objectContaining({ clusterId: dev.clusterId, namespace: 'team-a' }));
    await act(async () => {
      requireValue(
        view.container.querySelector<HTMLButtonElement>('.object-panel-body .actions-menu-button'),
        'expected the panel’s Actions menu'
      ).click();
    });
    const item = (id: string) =>
      requireValue(
        document.body.querySelector<HTMLButtonElement>(
          `[role="menu"] .context-menu-item[data-context-action-id="${id}"]`
        ),
        `expected the ${id} menu item`
      );

    expect(item(OBJECT_ACTION_IDS.portForward).disabled).toBe(false);
    expect(item(OBJECT_ACTION_IDS.delete).disabled).toBe(false);
  });

  // Copy Files runs commands in the pod's containers, so the menu offers it on
  // the exec grant the backend checks: either verb on pods/exec is enough.
  describe('Copy Files', () => {
    const podIdentity = {
      group: '',
      version: 'v1',
      kind: 'Pod',
      namespace: 'team-a',
      name: 'api-123',
    };

    /** Opens a pod's panel and its Actions menu; returns the menu's action ids in order. */
    const openPodActions = async (denials: Parameters<typeof app.denyPermissions>[0] = []) => {
      const dev = app.cluster({ name: 'dev', context: 'alpha' });
      app.namespaces(dev, ['team-a']);
      app.startScreen(dev);
      app.denyPermissions(denials);
      const pod = app.servePanel(
        dev,
        podIdentity,
        objectDetailOf('pod', {
          name: 'api-123',
          namespace: 'team-a',
          status: 'Running',
          ready: '1/1',
          containers: [{ name: 'api', image: 'api:1', ports: ['8080/TCP'] }],
        })
      );
      const view = await app.mountApp();
      await act(async () => {
        view.owners().objectPanel.openWithObject(pod.ref);
      });
      await app.settle();
      await act(async () => {
        requireValue(
          view.container.querySelector<HTMLButtonElement>(
            '.object-panel-body .actions-menu-button'
          ),
          'expected the panel’s Actions menu'
        ).click();
      });
      const actionIds = Array.from(
        document.body.querySelectorAll<HTMLElement>('[role="menu"] [data-context-action-id]')
      ).map((item) => item.dataset.contextActionId);
      return { dev, actionIds };
    };
    const execDenial = (verb: 'get' | 'create') => ({
      verb,
      resourceKind: 'Pod',
      namespace: 'team-a',
      subresource: 'exec',
    });

    it('opens the Copy Files dialog for exactly the pod, in its cluster', async () => {
      app.backend.answer('GetPodContainers', () => [
        { name: 'api', isInit: false, isEphemeral: false },
      ]);
      app.backend.answer('ListLocalDirectory', () => ({
        path: '/Users/me/Downloads',
        parent: '/Users/me',
        home: '/Users/me',
        entries: [],
      }));
      app.backend.answer('ListContainerDirectory', (request) => ({
        path: request.path,
        parent: '',
        entries: [],
        truncated: false,
        detailsAvailable: true,
      }));
      const { dev, actionIds } = await openPodActions();

      // Directly after Port Forward.
      expect(actionIds[actionIds.indexOf(OBJECT_ACTION_IDS.portForward) + 1]).toBe(
        OBJECT_ACTION_IDS.copyFiles
      );
      await act(async () => {
        requireValue(
          document.body.querySelector<HTMLButtonElement>(
            `[role="menu"] .context-menu-item[data-context-action-id="${OBJECT_ACTION_IDS.copyFiles}"]`
          ),
          'expected the Copy Files menu item'
        ).click();
      });
      await app.settle();

      const target = { clusterId: dev.clusterId, ...podIdentity };
      expect(app.backend.calls('GetPodContainers')).not.toHaveLength(0);
      for (const [pod] of app.backend.calls('GetPodContainers')) {
        expect(pod).toEqual(target);
      }
      expect(app.backend.calls('ListContainerDirectory')).not.toHaveLength(0);
      for (const [request] of app.backend.calls('ListContainerDirectory')) {
        expect(request).toEqual({ target, container: 'api', path: '' });
      }
    });

    it('is offered when only one of the exec verbs is granted', async () => {
      // Websocket-only clusters grant `get`; SPDY-era roles grant `create`.
      const { actionIds } = await openPodActions([execDenial('create')]);

      expect(actionIds).toContain(OBJECT_ACTION_IDS.copyFiles);
    });

    it('is withheld when exec is denied, while the pod’s other actions stay', async () => {
      const { actionIds } = await openPodActions([execDenial('get'), execDenial('create')]);

      expect(actionIds).toContain(OBJECT_ACTION_IDS.portForward);
      expect(actionIds).not.toContain(OBJECT_ACTION_IDS.copyFiles);
    });
  });

  // Helm releases roll back as workloads do: the release panel's Actions menu
  // offers Rollback, the dialog diffs the chosen revision's manifest, and
  // confirming sends the rollback for the release's helm.sh/v3 identity.
  it('rolls a Helm release back to the revision chosen from its Actions menu', async () => {
    const dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['team-a']);
    app.startScreen(dev);
    const release = app.servePanel(
      dev,
      { group: 'helm.sh', version: 'v3', kind: 'HelmRelease', namespace: 'team-a', name: 'shop' },
      objectDetailOf('helmrelease', { name: 'shop', namespace: 'team-a', revision: 3 })
    );
    const deployedAt = (hoursAgo: number) =>
      new Date(Date.now() - hoursAgo * 3_600_000).toISOString();
    app.backend.answer('GetRevisionHistory', () => [
      {
        revision: 3,
        createdAt: deployedAt(1),
        changeCause: 'Upgrade complete',
        current: true,
        content: 'image: shop:3',
      },
      {
        revision: 2,
        createdAt: deployedAt(5),
        changeCause: 'Upgrade complete',
        current: false,
        content: 'image: shop:2',
      },
    ]);
    app.backend.answer('RunObjectAction', () => ({}));
    const view = await app.mountApp();
    await act(async () => {
      view.owners().objectPanel.openWithObject(release.ref);
    });
    await app.settle();

    await act(async () => {
      requireValue(
        view.container.querySelector<HTMLButtonElement>('.object-panel-body .actions-menu-button'),
        'expected the release panel’s Actions menu'
      ).click();
    });
    await act(async () => {
      requireValue(
        document.body.querySelector<HTMLButtonElement>(
          `[role="menu"] .context-menu-item[data-context-action-id="${OBJECT_ACTION_IDS.rollback}"]`
        ),
        'expected the Rollback menu item'
      ).click();
    });
    await app.settle();

    const dialog = requireValue(
      document.body.querySelector('.rollback-modal'),
      'expected the rollback dialog'
    );
    expect(dialog.querySelector('.rollback-diff-content')?.textContent).toContain('image: shop:2');
    await act(async () => {
      buttonNamed(dialog, 'Rollback to Revision 2').click();
    });
    const rollbackTarget = requireValue(
      document.body.querySelector('.confirmation-modal-target'),
      'expected the rollback confirmation to name its target'
    );
    expect(rollbackTarget.querySelector('.confirmation-modal-target-name')?.textContent).toBe(
      'shop'
    );
    expect(
      Array.from(rollbackTarget.querySelectorAll('.confirmation-modal-target-line')).map(
        (line) => line.textContent
      )
    ).toEqual(['Namespace team-a', `Cluster ${dev.clusterName}`]);
    await act(async () => {
      buttonNamed(
        requireValue(
          document.body.querySelector('.confirmation-modal'),
          'expected the confirmation'
        ),
        'Rollback'
      ).click();
    });
    await app.settle();

    const releaseIdentity = {
      clusterId: dev.clusterId,
      group: 'helm.sh',
      version: 'v3',
      kind: 'HelmRelease',
      namespace: 'team-a',
      name: 'shop',
    };
    expect(app.backend.calls('GetRevisionHistory')).not.toHaveLength(0);
    for (const [target] of app.backend.calls('GetRevisionHistory')) {
      expect(target).toEqual(expect.objectContaining(releaseIdentity));
    }
    expect(app.backend.calls('RunObjectAction')).toEqual([
      [
        expect.objectContaining({
          action: 'rollback',
          target: expect.objectContaining(releaseIdentity),
          revision: 2,
        }),
      ],
    ]);
  });

  // Helm deletes a release's history even when it leaves some of its objects
  // in the cluster, so a successful delete has to tell the user what is left.
  it('tells the user which objects a Helm release delete left in the cluster', async () => {
    const dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['team-a']);
    app.startScreen(dev);
    const release = app.servePanel(
      dev,
      { group: 'helm.sh', version: 'v3', kind: 'HelmRelease', namespace: 'team-a', name: 'shop' },
      objectDetailOf('helmrelease', { name: 'shop', namespace: 'team-a', revision: 3 })
    );
    const leftBehind =
      'Deleted Helm release team-a/shop, but some of its objects are still in the cluster.';
    app.backend.answer('RunObjectAction', () => ({ warning: leftBehind }));
    const view = await app.mountApp();
    await act(async () => {
      view.owners().objectPanel.openWithObject(release.ref);
    });
    await app.settle();

    await act(async () => {
      requireValue(
        view.container.querySelector<HTMLButtonElement>('.object-panel-body .actions-menu-button'),
        'expected the release panel’s Actions menu'
      ).click();
    });
    await act(async () => {
      requireValue(
        document.body.querySelector<HTMLButtonElement>(
          `[role="menu"] .context-menu-item[data-context-action-id="${OBJECT_ACTION_IDS.delete}"]`
        ),
        'expected the Delete menu item'
      ).click();
    });
    await act(async () => {
      buttonNamed(
        requireValue(
          document.body.querySelector('.confirmation-modal'),
          'expected the confirmation'
        ),
        'Delete'
      ).click();
    });
    await app.settle();

    expect(app.backend.calls('RunObjectAction')).toEqual([
      [
        expect.objectContaining({
          action: 'delete',
          target: expect.objectContaining({
            clusterId: dev.clusterId,
            group: 'helm.sh',
            version: 'v3',
            kind: 'HelmRelease',
            namespace: 'team-a',
            name: 'shop',
          }),
        }),
      ],
    ]);
    const warnings = app.errors.take((record) => record.kinds.includes('warning'));
    expect(warnings).toHaveLength(1);
    const notice = (warnings[0].error as Error).message;
    expect(notice).toContain(leftBehind);
    // Releases with the same name can exist on several clusters, and the
    // notice stays until dismissed, so it says which cluster it is about.
    expect(notice).toContain(dev.clusterName);
    expect(warnings[0].context).toEqual(expect.objectContaining({ clusterId: dev.clusterId }));
  });

  // A chart hook can keep a delete running for minutes, and a second confirm
  // would start another uninstall of the same release.
  it('runs a delete once however often it is confirmed or reopened while it runs', async () => {
    const dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['team-a']);
    app.startScreen(dev);
    const release = app.servePanel(
      dev,
      { group: 'helm.sh', version: 'v3', kind: 'HelmRelease', namespace: 'team-a', name: 'shop' },
      objectDetailOf('helmrelease', { name: 'shop', namespace: 'team-a', revision: 3 })
    );
    let finishDelete: () => void = () => undefined;
    app.backend.answer(
      'RunObjectAction',
      () =>
        new Promise((resolve) => {
          finishDelete = () => resolve({});
        })
    );
    const view = await app.mountApp();
    await act(async () => {
      view.owners().objectPanel.openWithObject(release.ref);
    });
    await app.settle();
    const dialog = () => document.body.querySelector<HTMLElement>('.confirmation-modal');
    const confirmButton = () =>
      requireValue(
        dialog()?.querySelector<HTMLButtonElement>('.confirmation-modal-footer .button.danger'),
        'expected the confirm button'
      );
    const openDelete = async () => {
      await act(async () => {
        requireValue(
          view.container.querySelector<HTMLButtonElement>(
            '.object-panel-body .actions-menu-button'
          ),
          'expected the release panel’s Actions menu'
        ).click();
      });
      await act(async () => {
        requireValue(
          document.body.querySelector<HTMLButtonElement>(
            `[role="menu"] .context-menu-item[data-context-action-id="${OBJECT_ACTION_IDS.delete}"]`
          ),
          'expected the Delete menu item'
        ).click();
      });
    };

    await openDelete();
    await act(async () => confirmButton().click());
    expect(confirmButton().disabled).toBe(true);
    await act(async () => confirmButton().click());

    // The user can leave the dialog; the delete is still running when they return.
    await act(async () => {
      requireValue(
        dialog()?.querySelector<HTMLButtonElement>('.modal-close'),
        'expected the close button'
      ).click();
    });
    expect(dialog()).toBeNull();
    await openDelete();
    expect(confirmButton().disabled).toBe(true);
    await act(async () => confirmButton().click());
    expect(app.backend.calls('RunObjectAction')).toHaveLength(1);

    await act(async () => finishDelete());
    await app.settle();
    expect(dialog()).toBeNull();
  });
});
