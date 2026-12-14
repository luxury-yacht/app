/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/ServiceAccountPermissionsSection.stories.tsx
 *
 * Storybook stories for a service account's Permissions section, shaped as
 * backend/refresh/snapshot/object_permissions.go serves them.
 */

import { CurrentObjectPanelContext } from '@modules/object-panel/hooks/useObjectPanel';
import type { Meta, StoryObj } from '@storybook/react';
import type {
  ObjectPermissions,
  RBACGrant,
  RBACRule,
  RBACSubject,
  ResourceRef,
} from '@/core/refresh/types';
import { SidebarProvidersDecorator } from '../../../../../../.storybook/decorators/SidebarProvidersDecorator';
import ServiceAccountPermissionsSection from './ServiceAccountPermissionsSection';
import './DetailsTab.css';
import '../shared.css';
import '@/App.css';

function PermissionsPreview(props: Readonly<{ permissions: ObjectPermissions }>) {
  return (
    <CurrentObjectPanelContext.Provider
      value={{ objectData: null, panelId: null, creationTimestamp: '2026-09-01T12:00:00Z' }}
    >
      <div className="app" style={{ height: 'auto', maxWidth: 640, padding: 12 }}>
        <div className="details-content">
          <ServiceAccountPermissionsSection {...props} />
        </div>
      </div>
    </CurrentObjectPanelContext.Provider>
  );
}

const meta: Meta<typeof PermissionsPreview> = {
  title: 'Object Panel/Service Account Permissions',
  component: PermissionsPreview,
  decorators: [SidebarProvidersDecorator],
  parameters: { layout: 'fullscreen' },
};
export default meta;
type Story = StoryObj<typeof PermissionsPreview>;

const rbac = (kind: string, name: string, namespace?: string): ResourceRef => ({
  clusterId: 'story-cluster',
  group: 'rbac.authorization.k8s.io',
  version: 'v1',
  kind,
  ...(namespace ? { namespace } : {}),
  name,
});
const group = (name: string): RBACSubject => ({ kind: 'Group', name });
const rule = (
  verbs: string[],
  resources: string[],
  apiGroups: string[] = [''],
  resourceNames?: string[]
): RBACRule => ({ verbs, resources, apiGroups, ...(resourceNames ? { resourceNames } : {}) });
const urls = (nonResourceURLs: string[]): RBACRule => ({ verbs: ['get'], nonResourceURLs });

const grants = (
  binding: ResourceRef,
  role: ResourceRef,
  rules: RBACRule[],
  extra: Partial<RBACGrant> = {}
): RBACGrant[] => rules.map((r) => ({ rule: r, binding, role, ...extra }));

const own = grants(
  rbac('RoleBinding', 'builder', 'team-a'),
  rbac('Role', 'builder', 'team-a'),
  [
    rule(['get', 'list', 'watch'], ['pods', 'pods/log']),
    rule(['update'], ['pods'], [''], ['log']),
    rule(['get', 'list', 'watch', 'patch', 'update'], ['deployments'], ['apps']),
    rule(['get', 'list', 'watch', 'create', 'update'], ['configmaps']),
    rule(['get'], ['secrets'], [''], ['builder-registry', 'builder-cache']),
    rule(['update'], ['secrets'], [''], ['builder-cache']),
    rule(['create'], ['pods/exec']),
  ],
  { namespace: 'team-a' }
);
const crossNamespace = grants(
  rbac('RoleBinding', 'cross-namespace', 'team-b'),
  rbac('ClusterRole', 'view'),
  [
    rule(['get', 'list', 'watch'], ['pods', 'services', 'configmaps', 'endpoints']),
    rule(['get'], ['namespaces'], [''], ['team-b']),
    rule(['get', 'list', 'watch'], ['deployments', 'replicasets', 'statefulsets'], ['apps']),
  ],
  { namespace: 'team-b' }
);
const nodeReaders = grants(
  rbac('ClusterRoleBinding', 'ci-node-readers'),
  rbac('ClusterRole', 'ci-node-reader'),
  [rule(['get', 'list', 'watch'], ['nodes'])],
  { via: group('system:serviceaccounts:team-a') }
);
const everyAccount = grants(
  rbac('ClusterRoleBinding', 'every-account'),
  rbac('ClusterRole', 'namespace-lister'),
  [rule(['get', 'list'], ['namespaces'])],
  { via: group('system:serviceaccounts') }
);
const defaults = [
  ...grants(
    rbac('ClusterRoleBinding', 'system:basic-user'),
    rbac('ClusterRole', 'system:basic-user'),
    [
      rule(
        ['create'],
        ['selfsubjectaccessreviews', 'selfsubjectrulesreviews'],
        ['authorization.k8s.io']
      ),
      rule(['create'], ['selfsubjectreviews'], ['authentication.k8s.io']),
    ],
    { via: group('system:authenticated'), default: true }
  ),
  ...grants(
    rbac('ClusterRoleBinding', 'system:discovery'),
    rbac('ClusterRole', 'system:discovery'),
    [urls(['/api', '/api/*', '/apis', '/apis/*', '/healthz', '/livez', '/readyz', '/version'])],
    { via: group('system:authenticated'), default: true }
  ),
  ...grants(
    rbac('ClusterRoleBinding', 'system:public-info-viewer'),
    rbac('ClusterRole', 'system:public-info-viewer'),
    [urls(['/healthz', '/livez', '/readyz', '/version'])],
    { via: group('system:authenticated'), default: true }
  ),
];

const ready = [
  { kind: 'RoleBinding', state: 'ready' as const },
  { kind: 'ClusterRoleBinding', state: 'ready' as const },
];

/** Direct, cross-namespace and group grants, a binding to a missing role, defaults folded. */
export const Populated: Story = {
  args: {
    permissions: {
      grants: [...own, ...crossNamespace, ...nodeReaders, ...everyAccount, ...defaults],
      problems: [
        {
          role: rbac('Role', 'deploy-tools', 'team-a'),
          state: 'missing',
          bindings: [rbac('RoleBinding', 'dangling', 'team-a')],
        },
      ],
      bindings: [],
      sources: ready,
    },
  },
};

/** A namespace scope, RoleBindings unreadable in one namespace, a role that can't be read. */
export const Partial: Story = {
  args: {
    permissions: {
      grants: [...own, ...nodeReaders, ...defaults],
      problems: [
        {
          role: rbac('ClusterRole', 'ci-artifact-writer'),
          state: 'unreadable',
          bindings: [rbac('ClusterRoleBinding', 'ci-artifacts')],
        },
      ],
      bindings: [],
      sources: [
        {
          kind: 'RoleBinding',
          state: 'ready',
          scope: ['team-a', 'team-b', 'team-c'],
          unreadable: ['team-c'],
        },
        { kind: 'ClusterRoleBinding', state: 'ready' },
      ],
    },
  },
};

/** Before the binding stores sync: loading notices, never "no grants". */
export const Loading: Story = {
  args: {
    permissions: {
      grants: null,
      problems: null,
      bindings: null,
      sources: [
        { kind: 'RoleBinding', state: 'syncing' },
        { kind: 'ClusterRoleBinding', state: 'syncing' },
      ],
    },
  },
};

/** RoleBindings the identity cannot list: only ClusterRoleBinding grants are shown. */
export const RoleBindingsDenied: Story = {
  args: {
    permissions: {
      grants: [...nodeReaders, ...everyAccount, ...defaults],
      problems: null,
      bindings: [],
      sources: [
        { kind: 'RoleBinding', state: 'unreadable' },
        { kind: 'ClusterRoleBinding', state: 'ready' },
      ],
    },
  },
};

/** An account with nothing beyond the default permissions every signed-in identity gets. */
export const DefaultsOnly: Story = {
  args: {
    permissions: { grants: defaults, problems: null, bindings: [], sources: ready },
  },
};
