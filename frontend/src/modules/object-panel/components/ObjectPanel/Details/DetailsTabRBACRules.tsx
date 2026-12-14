/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/DetailsTabRBACRules.tsx
 *
 * Permissions section for Role / ClusterRole detail views: one table row per resource (and per
 * non-resource URL) with every verb the role's rules grant it, the same shape `kubectl describe`
 * prints. Verbs are risk-colored chips and bare `*` wildcards are highlighted.
 *
 * Sibling to Overview / Containers in the Details tab — rules are the
 * primary content of a Role/ClusterRole and earn their own top-level section.
 */

import * as cf from '@shared/components/tables/columnFactories';
import GridTable, { type GridColumnDefinition } from '@shared/components/tables/GridTable';
import type React from 'react';
import { useMemo } from 'react';
import { useTableSort } from '@/hooks/useTableSort';
import { renderNamesMarker, renderVerbChips, renderWildcard } from './rbacPermissionCells';
import {
  buildPermissionRows,
  type PermissionRow,
  type PolicyRuleInput,
} from './rbacPermissionRows';
import '../shared.css';

interface RBACRulesProps {
  policyRules?: PolicyRuleInput[] | null;
}

const apiGroupLabel = (row: PermissionRow): string => {
  if (row.apiGroup === null) {
    return 'Non-resource URL';
  }
  return row.apiGroup === '' ? 'core' : row.apiGroup;
};

const columns: GridColumnDefinition<PermissionRow>[] = cf.withColumnSizing(
  [
    {
      ...cf.createTextColumn<PermissionRow>('resource', 'Resource', (row) => row.resource),
      render: (row) => (
        <span>
          {renderWildcard(row.resource)}
          {renderNamesMarker(row)}
        </span>
      ),
    },
    {
      ...cf.createTextColumn<PermissionRow>('apiGroup', 'API group', apiGroupLabel),
      render: (row) => renderWildcard(apiGroupLabel(row)),
    },
    {
      ...cf.createTextColumn<PermissionRow>('verbs', 'Verbs', (row) => row.verbs.join(', ')),
      render: (row) => renderVerbChips(row.verbs),
    },
    cf.createTextColumn<PermissionRow>(
      'resourceNames',
      'Resource names',
      (row) => row.resourceNames.join(', ') || undefined
    ),
  ],
  {
    resource: { autoWidth: true },
    apiGroup: { autoWidth: true },
    verbs: { autoWidth: true },
    resourceNames: { autoWidth: true },
  }
);

const permissionRowKey = (row: PermissionRow): string => row.key;

const Rules: React.FC<RBACRulesProps> = ({ policyRules }) => {
  const rows = useMemo(() => buildPermissionRows(policyRules), [policyRules]);
  const { sortedData, sortConfig, handleSort } = useTableSort(rows, undefined, 'asc', {
    columns,
  });

  if (rows.length === 0) {
    return null;
  }

  return (
    <div className="object-panel-section">
      <div className="object-panel-section-title">Permissions</div>
      <GridTable<PermissionRow>
        embedded
        data={sortedData}
        columns={columns}
        keyExtractor={permissionRowKey}
        sortConfig={sortConfig}
        onSort={handleSort}
      />
    </div>
  );
};

export default Rules;
