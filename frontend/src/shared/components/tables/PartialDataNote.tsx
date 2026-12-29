/**
 * frontend/src/shared/components/tables/PartialDataNote.tsx
 *
 * Says in a few words what data a table or count is missing, and explains it on
 * hover.
 */

import { WarningIcon } from '@shared/components/icons/SharedIcons';
import Tooltip from '@shared/components/Tooltip';
import type { GridTablePartialData } from '@shared/components/tables/GridTable.types';
import '@styles/components/gridtables.css';

const PartialDataNote = ({ summary, reasons }: Readonly<GridTablePartialData>) => (
  <output className="partial-data-note">
    <Tooltip
      content={reasons.map((reason) => (
        <p key={reason} className="gridtable-filter-result-tooltip-paragraph">
          {reason}
        </p>
      ))}
    >
      <span className="partial-data-note-label">
        <WarningIcon width={14} height={14} />
        {summary}
      </span>
    </Tooltip>
    <span className="sr-only">{reasons.join(' ')}</span>
  </output>
);

export default PartialDataNote;
