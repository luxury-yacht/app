/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/schema.ts
 *
 * Types for the descriptor-driven Overview rendering (X1, Architecture A) plus the coverage helper
 * that backs the runtime drift-check. Presentation lives in the view layer; the Wails-generated
 * per-kind DTO classes stay the data contract.
 *
 * A schema is an ORDERED list of items so a kind can place its status block, conditional rows, and
 * custom widgets exactly where they belong. The renderer adds only the fixed frame: ResourceHeader
 * (top) and ResourceMetadata (bottom).
 */

import type { ObjectPanelRef } from '@modules/object-panel/objectPanelRef';
import type React from 'react';
import type { ObjectPermissions } from '@/core/refresh/types.generated';

/** DTO keys the renderer's frame consumes directly (ResourceHeader + ResourceMetadata). */
const FRAME_FIELDS = ['kind', 'name', 'namespace', 'labels', 'annotations'] as const;

/** DTO keys a status item accounts for (ResourceStatus renders status/statusState/presentation). */
const STATUS_FIELDS = ['status', 'statusState', 'statusPresentation', 'statusReason'] as const;

type Dynamic<T, V> = V | ((data: T) => V);

/**
 * Panel context the renderer threads to render/widget fns — values NOT on the DTO: HPA-managed
 * detection, node drain state/handler, the active cluster identity (for building links), and a
 * service account's resolved permissions (its binding rows).
 */
export interface OverviewContext {
  hpaManaged?: boolean;
  drainInProgress?: boolean;
  onOpenDrain?: () => void;
  clusterId?: string;
  clusterName?: string;
  objectRef?: ObjectPanelRef;
  permissions?: ObjectPermissions | null;
}

/** A label/value row, rendered via the shared OverviewItem. */
export interface OverviewField<T> {
  kind?: 'field';
  /** DTO key this row reads — drives drift-check coverage and is the default value source. */
  field?: keyof T & string;
  label: Dynamic<T, string>;
  /** Custom value renderer; receives the typed DTO and panel context. Falls back to `data[field]`. */
  render?: (data: T, context: OverviewContext) => React.ReactNode;
  /** Hide conditionally (e.g. quiet-filtering of empty values, or kind-conditional rows). */
  hidden?: (data: T) => boolean;
  fullWidth?: Dynamic<T, boolean>;
  /** Wrap the value in the monospace span. */
  mono?: boolean;
  /** Extra DTO keys a custom `render`/`hidden` reads beyond `field`; counts toward coverage. */
  derivedFrom?: (keyof T & string)[];
}

/** The shared ResourceStatus block (status/statusState/statusPresentation). */
export interface OverviewStatusItem<T> {
  kind: 'status';
  /** Override the generic Status label when a resource has canonical domain terminology. */
  label?: string;
  /** Hide conditionally, e.g. when the status has nothing to flag beyond other rows. */
  hidden?: (data: T) => boolean;
}

/** An escape hatch for irreducible per-kind UI. `consumes` lists the DTO keys it reads. */
export interface OverviewWidget<T> {
  kind: 'widget';
  render: (data: T, context: OverviewContext) => React.ReactNode;
  consumes?: (keyof T & string)[];
}

export type OverviewItemSpec<T> = OverviewField<T> | OverviewStatusItem<T> | OverviewWidget<T>;

export interface OverviewSchema<T> {
  items: OverviewItemSpec<T>[];
  /** Show the selector in the metadata block (ResourceMetadata showSelector). */
  showSelector?: boolean;
}

export interface OverviewDescriptor<T> {
  displayKind: string;
  /** Generated interface name used by the source-level contract drift test. */
  dtoName: string;
  schema: OverviewSchema<T>;
  /**
   * DTO keys handled OUTSIDE the Overview schema: consumed by a derived sibling section (e.g.
   * ConfigMap `data`/`binaryData` → DataSection) or deliberately not surfaced. The explicit
   * opt-out the drift-check honors — a NEW backend field that nobody places fails the check.
   */
  coveredElsewhere?: string[];
  /** Secret masks its data values in the derived DataSection. */
  masksValues?: boolean;
}

type CoverageItem =
  | { kind: 'status' }
  | { kind: 'widget'; consumes?: readonly string[] }
  | { kind?: 'field'; field?: string; derivedFrom?: readonly string[] };

/**
 * The DTO keys a descriptor names, whatever its DTO type: what the drift-check reads. Every
 * `OverviewDescriptor<T>` satisfies it, so descriptors for different DTOs share one list.
 */
export interface DescriptorCoverageSource {
  displayKind: string;
  dtoName: string;
  schema: { showSelector?: boolean; items: readonly CoverageItem[] };
  coveredElsewhere?: readonly string[];
}

const addCoverageKeys = (keys: Set<string>, additions: readonly string[] | undefined): void => {
  additions?.forEach((key) => {
    keys.add(key);
  });
};

const addItemCoverageKeys = (keys: Set<string>, item: CoverageItem): void => {
  if (item.kind === 'status') {
    addCoverageKeys(keys, STATUS_FIELDS);
    return;
  }
  if (item.kind === 'widget') {
    addCoverageKeys(keys, item.consumes);
    return;
  }

  if (item.field) {
    keys.add(item.field);
  }
  addCoverageKeys(keys, item.derivedFrom);
};

/**
 * Every DTO key the descriptor accounts for: frame ∪ schema field keys (+ each field's
 * `derivedFrom`) ∪ status-item fields ∪ widget `consumes` ∪ `selector` (when shown) ∪
 * `coveredElsewhere`. The drift-check compares this set with the generated interface fields.
 */
export function coverageKeys(descriptor: DescriptorCoverageSource): Set<string> {
  const keys = new Set<string>(FRAME_FIELDS);
  if (descriptor.schema.showSelector) {
    keys.add('selector');
  }
  descriptor.schema.items.forEach((item) => {
    addItemCoverageKeys(keys, item);
  });
  addCoverageKeys(keys, descriptor.coveredElsewhere);
  return keys;
}
