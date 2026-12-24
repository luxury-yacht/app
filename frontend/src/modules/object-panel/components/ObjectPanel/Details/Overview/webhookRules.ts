/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/webhookRules.ts
 *
 * Display text for what an admission webhook's rules check and where they apply.
 */

import type { admission } from '@core/backend-api/models';
import { KIND_FACETS } from '@shared/kinds/kindFacets';
import { labelSelectorTerms } from './shared/labelSelector';

type Webhook = admission.WebhookDetails;
type WebhookRule = admission.WebhookRule;

const OPERATIONS = [
  ['CREATE', 'Create'],
  ['UPDATE', 'Update'],
  ['DELETE', 'Delete'],
  ['CONNECT', 'Connect'],
] as const;

const operationsLabel = ({ operations }: WebhookRule): string => {
  if (operations?.includes('*')) {
    return 'On Any Operation';
  }
  const names = OPERATIONS.filter(([operation]) => operations?.includes(operation));
  return `On ${names.map(([, name]) => name).join(', ')}`;
};

// "*" leaves subresources out and "*/*" includes them, so the two read differently.
const EVERY_RESOURCE: Readonly<Record<string, string>> = {
  '*': 'resources',
  '*/*': 'resources and subresources',
};

/** Names a resource the way kubectl does ("deployments.apps/scale"); the core group has no suffix. */
const resourceName = (group: string, resource: string): string => {
  const every = EVERY_RESOURCE[resource];
  if (every) {
    return group === '*' ? `all ${every}` : `all ${group || 'core'} ${every}`;
  }
  if (group === '*') {
    return `${resource} in any API group`;
  }
  const [name, ...subresource] = resource.split('/');
  return [group ? `${name}.${group}` : name, ...subresource].join('/');
};

/** A built-in resource's scope; undefined for wildcards and for resources the app has no kind for. */
const knownScope = (group: string, resource: string): string | undefined => {
  const [name] = resource.split('/');
  const kind = KIND_FACETS.find((row) => row.group === group && row.resource === name);
  if (!kind) {
    return undefined;
  }
  return kind.namespaced ? 'Namespaced' : 'Cluster';
};

const SCOPE_LIMITS: Readonly<Record<string, string>> = {
  Cluster: 'cluster-scoped only',
  Namespaced: 'namespaced only',
};

const scopeLimit = (scope: string | undefined, group: string, resource: string): string =>
  knownScope(group, resource) === scope ? '' : (SCOPE_LIMITS[scope ?? ''] ?? '');

// Unless the policy is Exact, the API server converts requests in other versions of the same
// resource. That leaves out what a wildcard covers but the listed versions don't serve.
const versionLimit = (
  versions: WebhookRule['apiVersions'],
  matchPolicy: string | undefined,
  wildcard: boolean
): string => {
  if (!versions?.length || versions.includes('*')) {
    return '';
  }
  if (matchPolicy === 'Exact') {
    return `${versions.join(', ')} only`;
  }
  return wildcard ? `served in ${versions.join(', ')}` : '';
};

const checkedResource = (
  rule: WebhookRule,
  matchPolicy: string | undefined,
  [group, resource]: [group: string, resource: string]
): string => {
  const wildcard = group === '*' || resource.startsWith('*');
  const limits = [
    scopeLimit(rule.scope, group, resource),
    versionLimit(rule.apiVersions, matchPolicy, wildcard),
  ].filter(Boolean);
  const name = resourceName(group, resource);
  return limits.length ? `${name} (${limits.join('; ')})` : name;
};

const ruleTargets = (rule: WebhookRule): [group: string, resource: string][] =>
  (rule.apiGroups ?? []).flatMap((group) =>
    (rule.resources ?? []).map((resource): [string, string] => [group, resource])
  );

/** One entry per set of operations, with the resources checked on them. */
export const webhookChecks = ({ rules, matchPolicy }: Webhook): [string, string[]][] => {
  const byOperations = new Map<string, Set<string>>();
  for (const rule of rules ?? []) {
    const label = operationsLabel(rule);
    const names = byOperations.get(label) ?? new Set<string>();
    for (const target of ruleTargets(rule)) {
      names.add(checkedResource(rule, matchPolicy, target));
    }
    byOperations.set(label, names);
  }
  return Array.from(byOperations, ([label, names]) => [label, [...names]]);
};

// A Namespace is cluster-scoped, but the filter applies to its own labels.
const isNamespaceObject = (group: string, resource: string): boolean =>
  (group === '' || group === '*') && resource.split('/')[0] === 'namespaces';

/** Whether a rule may cover cluster-scoped objects other than Namespaces. */
const mayCoverClusterScoped = (rule: WebhookRule): boolean =>
  rule.scope !== 'Namespaced' &&
  ruleTargets(rule).some(
    ([group, resource]) =>
      !isNamespaceObject(group, resource) && knownScope(group, resource) !== 'Namespaced'
  );

/** Which namespaces a webhook applies to. A namespace filter never skips cluster-scoped objects. */
export const webhookNamespaces = ({ namespaceSelector, rules }: Webhook): string[] => {
  const terms = labelSelectorTerms(namespaceSelector);
  if (!terms.length) {
    return ['All namespaces'];
  }
  return rules?.some(mayCoverClusterScoped)
    ? [...terms, 'Any cluster-scoped objects are checked regardless, except Namespaces']
    : terms;
};
