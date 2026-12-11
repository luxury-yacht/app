import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
} from '@shared/utils/objectIdentity';
import type {
  CanonicalResourceRef,
  CatalogItem,
  CustomResourceSummary,
} from '@/core/refresh/types';

export type CatalogBackedCustomResourceRow = Omit<CustomResourceSummary, 'age'> & {
  kindAlias?: string;
  age?: string;
  ageTimestamp?: number;
  creationTimestamp?: string;
};

const asRecord = (value: unknown): Record<string, unknown> =>
  value !== null && typeof value === 'object' ? (value as Record<string, unknown>) : {};
const optionalString = (value: unknown): string | undefined =>
  typeof value === 'string' ? value : undefined;
const requiredString = (record: Record<string, unknown>, field: string): string => {
  const value = optionalString(record[field]);
  if (value === undefined) {
    throw new Error(`Hydrated catalog row is missing string field "${field}".`);
  }
  return value;
};
type RequiredResourceRef = CanonicalResourceRef & {
  resource: string;
  namespace: string;
  name: string;
  uid: string;
};

const requiredResourceRef = (value: unknown): RequiredResourceRef => {
  const record = asRecord(value);
  return {
    clusterId: requiredString(record, 'clusterId'),
    group: requiredString(record, 'group'),
    version: requiredString(record, 'version'),
    kind: requiredString(record, 'kind'),
    resource: requiredString(record, 'resource'),
    namespace: optionalString(record.namespace) ?? '',
    name: requiredString(record, 'name'),
    uid: optionalString(record.uid) ?? '',
  };
};
const optionalNumber = (value: unknown): number | undefined =>
  typeof value === 'number' ? value : undefined;
const optionalBoolean = (value: unknown): boolean | undefined =>
  typeof value === 'boolean' ? value : undefined;
// Hydrated summaries and lists pass through as the backend shaped them.
const optionalObject = <T>(value: unknown): T | undefined =>
  value && typeof value === 'object' ? (value as T) : undefined;
const optionalArray = <T>(value: unknown): T | undefined =>
  Array.isArray(value) ? (value as T) : undefined;
const optionalStringRecord = (value: unknown): Record<string, string> | undefined => {
  const record = asRecord(value);
  return Object.values(record).every((entry) => typeof entry === 'string')
    ? (record as Record<string, string>)
    : undefined;
};

export const customCatalogRowKey = (
  row: CatalogBackedCustomResourceRow,
  fallbackClusterId?: string | null
): string => buildRequiredCanonicalObjectRowKey(row.ref, { fallbackClusterId });

export const customCatalogObjectReference = (
  row: CatalogBackedCustomResourceRow,
  fallbackClusterId?: string | null,
  options?: { requiresExplicitVersion?: boolean; fallbackClusterName?: string }
) =>
  buildRequiredObjectReference(
    {
      ...row.ref,
      kindAlias: row.kindAlias,
      clusterName: options?.fallbackClusterName,
    },
    { fallbackClusterId },
    {
      age: row.age,
      ageTimestamp: row.ageTimestamp,
      creationTimestamp: row.creationTimestamp,
      labels: row.labels,
      annotations: row.annotations,
      requiresExplicitVersion: options?.requiresExplicitVersion,
      explicitVersionProvided: Boolean(row.ref.version),
    }
  );

export const customCatalogCRDReference = (
  row: CatalogBackedCustomResourceRow,
  fallbackClusterId?: string | null,
  options?: { includeRowMetadata?: boolean; fallbackClusterName?: string }
) => {
  if (!row.crdName) {
    return null;
  }
  return buildRequiredObjectReference(
    {
      kind: 'CustomResourceDefinition',
      name: row.crdName,
      clusterId: row.ref.clusterId,
      clusterName: options?.fallbackClusterName,
    },
    { fallbackClusterId },
    options?.includeRowMetadata
      ? {
          age: row.age,
          labels: row.labels,
          annotations: row.annotations,
          requiresExplicitVersion: true,
          explicitVersionProvided: Boolean(row.ref.version),
        }
      : undefined
  );
};

export const catalogItemToFallbackCustomRow = (
  item: CatalogItem
): CatalogBackedCustomResourceRow => {
  const created = item.creationTimestamp ? new Date(item.creationTimestamp) : undefined;
  const ageTimestamp = created && !Number.isNaN(created.getTime()) ? created.getTime() : undefined;
  return {
    ref: {
      ...item.ref,
      namespace: item.ref.namespace ?? '',
    },
    kindAlias: item.ref.kind,
    crdName: item.ref.group ? `${item.ref.resource}.${item.ref.group}` : item.ref.resource,
    status: item.actionFacts?.status,
    statusPresentation: item.actionFacts?.status,
    labels: item.metadata?.labels,
    annotations: item.metadata?.annotations,
    ageTimestamp,
    creationTimestamp: item.creationTimestamp,
  };
};

export const normalizeHydratedCustomRow = (row: unknown): CatalogBackedCustomResourceRow => {
  const record = asRecord(row);
  const ref = requiredResourceRef(record.ref);
  return {
    ref,
    kindAlias: optionalString(record.kindAlias) ?? ref.kind,
    crdName: optionalString(record.crdName),
    certManager: optionalObject<CatalogBackedCustomResourceRow['certManager']>(record.certManager),
    externalSecrets: optionalObject<CatalogBackedCustomResourceRow['externalSecrets']>(
      record.externalSecrets
    ),
    prometheus: optionalObject<CatalogBackedCustomResourceRow['prometheus']>(record.prometheus),
    argoCD: optionalObject<CatalogBackedCustomResourceRow['argoCD']>(record.argoCD),
    flux: optionalObject<CatalogBackedCustomResourceRow['flux']>(record.flux),
    karpenter: optionalObject<CatalogBackedCustomResourceRow['karpenter']>(record.karpenter),
    status: optionalString(record.status),
    statusState: optionalString(record.statusState),
    statusPresentation: optionalString(record.statusPresentation),
    ready: optionalBoolean(record.ready),
    observedGeneration: optionalNumber(record.observedGeneration),
    conditions: optionalArray<CatalogBackedCustomResourceRow['conditions']>(record.conditions),
    age: optionalString(record.age),
    ageTimestamp: optionalNumber(record.ageTimestamp),
    creationTimestamp: optionalString(record.creationTimestamp),
    labels: optionalStringRecord(record.labels),
    annotations: optionalStringRecord(record.annotations),
    familyActions: optionalArray<CatalogBackedCustomResourceRow['familyActions']>(
      record.familyActions
    ),
    familyWebLinks: optionalArray<CatalogBackedCustomResourceRow['familyWebLinks']>(
      record.familyWebLinks
    ),
  };
};
