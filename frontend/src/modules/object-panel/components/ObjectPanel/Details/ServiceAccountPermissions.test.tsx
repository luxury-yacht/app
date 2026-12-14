/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/ServiceAccountPermissions.test.tsx
 *
 * A service account's Details tab says what the account can do and why: its
 * RBAC grants grouped by where they apply, each naming the binding, the role
 * and the subject it was bound through, the objects each permission covers,
 * the default permissions every signed-in identity gets folded apart, a
 * notice for everything it could not show, and Overview binding rows from the
 * same grants. Shaped as backend/refresh/snapshot/object_permissions.go serves
 * them. Rendered inside the real app shell and object panel; only the backend
 * boundary is faked (test-utils/appState).
 */

import { act } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';
import type {
  ObjectPermissions,
  RBACGrant,
  RBACRule,
  RBACSubject,
  ResourceRef,
} from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { objectDetailOf } from '@/test-utils/objectDetail';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

const account = {
  group: '',
  version: 'v1',
  kind: 'ServiceAccount',
  namespace: 'team-a',
  name: 'builder',
};

const rbac = (kind: string, name: string, namespace?: string): ResourceRef => ({
  clusterId: dev.clusterId,
  group: 'rbac.authorization.k8s.io',
  version: 'v1',
  kind,
  resource: `${kind.toLowerCase()}s`,
  ...(namespace ? { namespace } : {}),
  name,
});
const group = (name: string): RBACSubject => ({ kind: 'Group', name });
const pods: RBACRule = { apiGroups: [''], resources: ['pods'], verbs: ['get', 'list'] };
const nodes: RBACRule = { apiGroups: [''], resources: ['nodes'], verbs: ['get'] };
const discovery: RBACRule = { nonResourceURLs: ['/api'], verbs: ['get'] };

const grant = (
  binding: ResourceRef,
  role: ResourceRef,
  rule: RBACRule,
  extra: Partial<RBACGrant> = {}
): RBACGrant => ({ rule, binding, role, ...extra });

const ready = [
  { kind: 'RoleBinding', state: 'ready' as const },
  { kind: 'ClusterRoleBinding', state: 'ready' as const },
];

const permissionsOf = (permissions: Partial<ObjectPermissions>): ObjectPermissions => ({
  grants: [],
  problems: [],
  bindings: [],
  sources: ready,
  ...permissions,
});

const openAccount = async (permissions: ObjectPermissions) => {
  const object = app.servePanel(dev, account, {
    ...objectDetailOf('serviceaccount', { name: 'builder', namespace: 'team-a' }),
    permissions,
  });
  view = await app.mountApp();
  await act(async () => {
    view.owners().objectPanel.openWithObject(object.ref);
  });
  await app.settle();
};

const permissionsSection = () =>
  requireValue(
    view.container.querySelector<HTMLElement>(
      '.object-panel-body section[aria-label="Permissions"]'
    ),
    'expected the Permissions section'
  );

const whereSection = (title: string) =>
  requireValue(
    permissionsSection().querySelector<HTMLElement>(`section[aria-label="${title}"]`),
    `expected the ${title} section`
  );

const linkIn = (scope: HTMLElement, text: string) =>
  requireValue(
    [...scope.querySelectorAll<HTMLElement>('.object-panel-link')].find(
      (link) => link.textContent?.trim() === text
    ),
    `expected a "${text}" link`
  );

const linkTexts = (scope: Element) =>
  [...scope.querySelectorAll<HTMLElement>('.object-panel-link')].map((link) =>
    link.textContent?.trim()
  );

const panelOf = (ref: ResourceRef) => ({
  clusterId: dev.clusterId,
  group: ref.group,
  version: ref.version,
  kind: ref.kind,
  namespace: ref.namespace ?? '',
  name: ref.name,
});

const clickAndOpen = async (link: HTMLElement, ref: ResourceRef) => {
  app.servePanel(dev, {
    group: ref.group,
    version: ref.version,
    kind: ref.kind,
    namespace: ref.namespace ?? '',
    name: ref.name ?? '',
  });
  await act(async () => {
    link.click();
  });
  await app.settle();
};

// Each grant's labelled facts (Binding, Role, Bound to), in order.
const grantFacts = (scope: HTMLElement) =>
  [...scope.querySelectorAll('dl')].map((list) =>
    Object.fromEntries(
      [...list.querySelectorAll('dt')].map((term) => [
        term.textContent?.trim(),
        term.nextElementSibling?.textContent?.trim(),
      ])
    )
  );

const resourceCells = (scope: HTMLElement) =>
  [
    ...scope.querySelectorAll<HTMLElement>(
      '.gridtable-row[data-row-key] .grid-cell[data-column="resource"]'
    ),
  ].map((cell) => cell.textContent?.trim());

// The binding and permission counts in a scope's header.
const scopeCounts = (title: string) => {
  const tag = whereSection(title).querySelector('.overview-card-tag')?.textContent ?? '';
  const [, bindings, permissions] = /(\d+) bindings? · (\d+) permissions?/.exec(tag) ?? [];
  return { bindings: Number(bindings), permissions: Number(permissions) };
};

// The notices are a native list (implicit list and listitem roles).
const notices = () => [
  ...permissionsSection().querySelectorAll<HTMLElement>('ul[aria-label="Not shown"] > li'),
];

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['team-a', 'team-b']);
  app.startScreen(dev);
});

describe('the service account Permissions section', () => {
  it('groups each grant under where it applies and names the binding, role and subject behind it', async () => {
    const own = rbac('RoleBinding', 'builder', 'team-a');
    const ownRole = rbac('Role', 'builder', 'team-a');
    const cross = rbac('RoleBinding', 'cross-namespace', 'team-b');
    const view_ = rbac('ClusterRole', 'view');
    const readers = rbac('ClusterRoleBinding', 'ci-node-readers');
    const reader = rbac('ClusterRole', 'ci-node-reader');
    await openAccount(
      permissionsOf({
        grants: [
          grant(readers, reader, nodes, { via: group('system:serviceaccounts:team-a') }),
          grant(own, ownRole, pods, { namespace: 'team-a' }),
          grant(cross, view_, pods, { namespace: 'team-b' }),
        ],
      })
    );

    expect(
      [...permissionsSection().querySelectorAll('section[aria-label]')].map((section) =>
        section.getAttribute('aria-label')
      )
    ).toEqual(['Cluster-wide', 'Namespace team-a', 'Namespace team-b']);

    // Each grant names its binding and role with their kinds, and how the account was bound.
    const [clusterWide] = grantFacts(whereSection('Cluster-wide'));
    expect(clusterWide).toMatchObject({
      Binding: 'ClusterRoleBinding ci-node-readers',
      Role: 'ClusterRole ci-node-reader',
    });
    expect(clusterWide?.['Bound to']).toContain('system:serviceaccounts:team-a');
    const [direct] = grantFacts(whereSection('Namespace team-a'));
    expect(direct).toMatchObject({
      Binding: 'RoleBinding team-a/builder',
      Role: 'Role team-a/builder',
    });
    expect(direct?.['Bound to']).toBeTruthy();
    expect(direct?.['Bound to']).not.toContain('system:');

    // A RoleBinding in another namespace grants only there, even for a ClusterRole.
    expect(linkTexts(whereSection('Namespace team-a'))).not.toContain(
      'RoleBinding team-b/cross-namespace'
    );
    const teamB = whereSection('Namespace team-b');
    await clickAndOpen(linkIn(teamB, 'RoleBinding team-b/cross-namespace'), cross);
    await clickAndOpen(linkIn(teamB, 'ClusterRole view'), view_);
    await clickAndOpen(linkIn(whereSection('Namespace team-a'), 'Role team-a/builder'), ownRole);

    expect(view.openPanels()).toEqual(
      expect.arrayContaining([
        expect.objectContaining(panelOf(cross)),
        expect.objectContaining(panelOf(view_)),
        expect.objectContaining(panelOf(ownRole)),
      ])
    );
  });

  it('says how many bindings and permissions each scope holds', async () => {
    const own = rbac('RoleBinding', 'builder', 'team-a');
    const ownRole = rbac('Role', 'builder', 'team-a');
    const named: RBACRule = {
      apiGroups: [''],
      resources: ['secrets'],
      resourceNames: ['token', 'registry'],
      verbs: ['get'],
    };
    await openAccount(
      permissionsOf({
        grants: [
          grant(
            rbac('ClusterRoleBinding', 'ci-node-readers'),
            rbac('ClusterRole', 'reader'),
            nodes
          ),
          grant(rbac('ClusterRoleBinding', 'every-account'), rbac('ClusterRole', 'lister'), pods, {
            via: group('system:serviceaccounts'),
          }),
          grant(own, ownRole, pods, { namespace: 'team-a' }),
          grant(own, ownRole, named, { namespace: 'team-a' }),
        ],
      })
    );

    // Each object a grant is limited to counts as its own permission.
    expect(scopeCounts('Namespace team-a')).toEqual({ bindings: 1, permissions: 3 });
    expect(scopeCounts('Cluster-wide')).toEqual({ bindings: 2, permissions: 2 });
  });

  it('folds the default discovery grants apart from grants every identity was given on purpose', async () => {
    const discoveryBinding = rbac('ClusterRoleBinding', 'system:discovery');
    const everyoneAdmin = rbac('ClusterRoleBinding', 'everyone-admin');
    await openAccount(
      permissionsOf({
        grants: [
          grant(everyoneAdmin, rbac('ClusterRole', 'cluster-admin'), pods, {
            via: group('system:authenticated'),
          }),
          grant(discoveryBinding, rbac('ClusterRole', 'system:discovery'), discovery, {
            via: group('system:authenticated'),
            default: true,
          }),
        ],
      })
    );

    expect(linkTexts(whereSection('Cluster-wide'))).toEqual([
      'ClusterRoleBinding everyone-admin',
      'ClusterRole cluster-admin',
    ]);
    // The defaults start collapsed under a toggle that says what clicking it does.
    const toggle = requireValue(
      [...permissionsSection().querySelectorAll<HTMLButtonElement>('button')].find(
        (button) => button.textContent === 'Show default permissions'
      ),
      'expected the default permissions toggle'
    );
    const shown = () =>
      permissionsSection().querySelector<HTMLElement>(
        `[id="${toggle.getAttribute('aria-controls')}"]`
      );
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    expect(shown()).toBeNull();

    const click = async () => {
      await act(async () => {
        toggle.click();
      });
    };
    await click();
    expect(toggle.textContent).toBe('Hide default permissions');
    expect(toggle.getAttribute('aria-expanded')).toBe('true');
    expect(linkTexts(requireValue(shown(), 'expected the shown defaults'))).toContain(
      'ClusterRoleBinding system:discovery'
    );
    // Shown, the defaults count like any scope: one binding giving one permission.
    expect(scopeCounts('Default permissions')).toEqual({ bindings: 1, permissions: 1 });

    await click();
    expect(toggle.textContent).toBe('Show default permissions');
    expect(shown()).toBeNull();
  });

  it('merges verbs and counts an overlapping named target once per binding', async () => {
    const binding = rbac('RoleBinding', 'reader', 'team-a');
    const role = rbac('Role', 'reader', 'team-a');
    const named = (resourceNames: string[], verb: string) =>
      grant(binding, role, { ...pods, resourceNames, verbs: [verb] }, { namespace: 'team-a' });
    await openAccount(
      permissionsOf({ grants: [named(['a', 'b'], 'get'), named(['b'], 'update')] })
    );
    const scope = whereSection('Namespace team-a');
    expect(scopeCounts('Namespace team-a')).toEqual({ bindings: 1, permissions: 2 });
    const verbs = [...scope.querySelectorAll('.grid-cell[data-column="verbs"] .rule-verbs')].map(
      (cell) => [...cell.children].map((chip) => chip.textContent)
    );
    expect(verbs).toEqual([['get'], ['get', 'update']]);
  });

  it('distinguishes reading a pod named log from reading logs of all pods', async () => {
    const binding = rbac('RoleBinding', 'reader', 'team-a');
    const role = rbac('Role', 'reader', 'team-a');
    await openAccount(
      permissionsOf({
        grants: [
          grant(
            binding,
            role,
            { ...pods, verbs: ['get'], resources: ['pods/log'] },
            { namespace: 'team-a' }
          ),
          grant(
            binding,
            role,
            { ...pods, verbs: ['get'], resourceNames: ['log'] },
            { namespace: 'team-a' }
          ),
        ],
      })
    );
    const targets = resourceCells(whereSection('Namespace team-a'));
    expect(targets).toEqual(['pods [name: log]', 'pods/log']);
  });

  it('lists a grant limited to named objects as one row per object', async () => {
    const own = rbac('RoleBinding', 'builder', 'team-a');
    const ownRole = rbac('Role', 'builder', 'team-a');
    const named: RBACRule = {
      apiGroups: ['', 'apps'],
      resources: ['secrets'],
      resourceNames: ['token', 'registry'],
      verbs: ['get'],
    };
    await openAccount(
      permissionsOf({
        grants: [
          grant(own, ownRole, pods, { namespace: 'team-a' }),
          grant(own, ownRole, named, { namespace: 'team-a' }),
        ],
      })
    );

    // A grant on named objects must never read as one on every object of the resource.
    expect(resourceCells(whereSection('Namespace team-a'))).toEqual([
      'pods',
      'secrets [name: registry]',
      'secrets [name: token]',
      'secrets.apps [name: registry]',
      'secrets.apps [name: token]',
    ]);
  });

  it.each([
    {
      name: 'bindings still loading',
      permissions: {
        sources: [
          { kind: 'RoleBinding', state: 'syncing' as const },
          { kind: 'ClusterRoleBinding', state: 'syncing' as const },
        ],
      },
      named: [['RoleBindings'], ['ClusterRoleBindings']],
    },
    {
      name: 'a binding source the identity cannot list',
      permissions: {
        sources: [
          { kind: 'RoleBinding', state: 'unreadable' as const },
          { kind: 'ClusterRoleBinding', state: 'ready' as const },
        ],
      },
      named: [['RoleBindings']],
    },
    {
      name: 'a namespace scope with unreadable and loading namespaces',
      permissions: {
        sources: [
          {
            kind: 'RoleBinding',
            state: 'syncing' as const,
            scope: ['team-a', 'team-b', 'team-c'],
            unreadable: ['team-c'],
            syncing: ['team-b'],
          },
          { kind: 'ClusterRoleBinding', state: 'ready' as const },
        ],
      },
      named: [['team-a', 'team-b', 'team-c'], ['team-c'], ['team-b']],
    },
  ])('says what it could not show: $name', async ({ permissions, named }) => {
    await openAccount(permissionsOf(permissions));

    const items = notices();
    expect(items).toHaveLength(named.length);
    named.forEach((names, index) => {
      for (const name of names) {
        expect(items[index]?.textContent).toContain(name);
      }
    });
    // Unknown is never reported as "no permissions".
    expect(permissionsSection().textContent).not.toMatch(/no grants/i);
  });

  it.each([
    { state: 'missing' as const },
    { state: 'unreadable' as const },
    { state: 'notLoaded' as const },
  ])('names a $state role and opens the binding that refers to it', async ({ state }) => {
    const dangling = rbac('RoleBinding', 'dangling', 'team-a');
    const role = rbac('Role', 'deploy-tools', 'team-a');
    await openAccount(permissionsOf({ problems: [{ role, state, bindings: [dangling] }] }));

    const [item] = notices();
    const notice = requireValue(item, 'expected a notice for the role');
    expect(linkTexts(notice)).toEqual(['Role team-a/deploy-tools', 'RoleBinding team-a/dangling']);
    await clickAndOpen(linkIn(notice, 'RoleBinding team-a/dangling'), dangling);
    expect(view.openPanels()).toContainEqual(expect.objectContaining(panelOf(dangling)));
  });
});

describe('the service account Overview binding rows', () => {
  const overviewRow = (label: string) =>
    [...view.container.querySelectorAll<HTMLElement>('.object-panel-body .overview-item')].find(
      (row) => row.querySelector('.overview-label')?.textContent?.trim() === label
    );

  it('list the bindings that name the account, from the same grants as Permissions', async () => {
    const own = rbac('RoleBinding', 'builder', 'team-a');
    const cross = rbac('RoleBinding', 'cross-namespace', 'team-b');
    const byUsername = rbac('ClusterRoleBinding', 'by-username');
    const anyRole = rbac('ClusterRole', 'view');
    await openAccount(
      permissionsOf({
        bindings: [
          { binding: own, role: rbac('Role', 'builder', 'team-a') },
          { binding: cross, role: anyRole },
          {
            binding: byUsername,
            role: anyRole,
            via: { kind: 'User', name: 'system:serviceaccount:team-a:builder' },
          },
          {
            binding: rbac('ClusterRoleBinding', 'every-account'),
            role: anyRole,
            via: group('system:serviceaccounts'),
          },
          {
            binding: rbac('ClusterRoleBinding', 'system:discovery'),
            role: rbac('ClusterRole', 'system:discovery'),
            via: group('system:authenticated'),
          },
        ],
      })
    );

    const roleBindings = requireValue(overviewRow('Role Bindings'), 'expected Role Bindings');
    const clusterRoleBindings = requireValue(
      overviewRow('Cluster Role Bindings'),
      'expected Cluster Role Bindings'
    );
    expect(linkTexts(roleBindings)).toEqual(['team-a/builder', 'team-b/cross-namespace']);
    expect(linkTexts(clusterRoleBindings)).toEqual(['by-username']);

    await clickAndOpen(linkIn(roleBindings, 'team-b/cross-namespace'), cross);
    expect(view.openPanels()).toContainEqual(expect.objectContaining(panelOf(cross)));
  });

  it('are absent while no binding names the account', async () => {
    await openAccount(permissionsOf({ bindings: [] }));

    expect(view.container.querySelector('.object-panel-body .overview-item')).not.toBeNull();
    expect(overviewRow('Role Bindings')).toBeUndefined();
    expect(overviewRow('Cluster Role Bindings')).toBeUndefined();
  });
});
