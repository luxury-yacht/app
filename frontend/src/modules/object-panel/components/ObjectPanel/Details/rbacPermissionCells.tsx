/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/rbacPermissionCells.tsx
 *
 * Table cells shared by the RBAC permission tables (a Role's rules, a service
 * account's grants): risk-coloured verb chips, the bare `*` highlight, and the
 * marker for a grant limited to named objects.
 *
 * Cells render host elements only: GridTable's auto-width measurer copies host
 * markup and its classes without mounting components, so the chips carry
 * StatusChip's own classes.
 */

import {
  createStatusChipMeasurementElement,
  type StatusChipVariant,
} from '@shared/components/StatusChip';
import type React from 'react';
import type { PermissionRow } from './rbacPermissionRows';
import './DetailsTabRBACRules.css';

// Map a verb to a StatusChip variant by risk level. The split tracks
// Kubernetes RBAC convention plus the well-known privilege-escalation verbs
// (escalate / bind / impersonate) that gate access to other identities.
const WRITE_VERBS = new Set([
  'create',
  'update',
  'patch',
  'delete',
  'deletecollection',
  'escalate',
  'bind',
  'impersonate',
]);
const READ_VERBS = new Set(['get', 'list', 'watch']);

const verbVariant = (verb: string): StatusChipVariant => {
  if (verb === '*') {
    return 'unhealthy';
  }
  if (WRITE_VERBS.has(verb)) {
    return 'warning';
  }
  if (READ_VERBS.has(verb)) {
    return 'healthy';
  }
  return 'info';
};

const verbLabel = (verb: string): string => (verb === '*' ? '* (all)' : verb);

/** A bare `*` means every group/resource — highlight it without promoting it to a chip. */
export const renderWildcard = (value: string): React.ReactNode =>
  value === '*' ? <span className="rule-wildcard">*</span> : value;

const namesLabel = (count: number): string => (count === 1 ? '1 name' : `${count} names`);

/** A grant limited to named objects must not read as a grant on every object. */
export const renderNamesMarker = (
  row: PermissionRow,
  label = namesLabel(row.resourceNames.length)
): React.ReactNode =>
  row.resourceNames.length > 0 && <span className="rbac-permission-names">{label}</span>;

export const renderVerbChips = (verbs: string[]): React.ReactNode => (
  <span className="rule-verbs rule-verbs--nowrap">
    {verbs.map((verb) => {
      const chip = createStatusChipMeasurementElement(verbVariant(verb), verbLabel(verb));
      return (
        <span key={verb} className={chip.className}>
          {chip.textContent}
        </span>
      );
    })}
  </span>
);
