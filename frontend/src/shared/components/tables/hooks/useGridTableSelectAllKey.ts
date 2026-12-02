/**
 * frontend/src/shared/components/tables/hooks/useGridTableSelectAllKey.ts
 *
 * The table body's select-all key (Command+A / Ctrl+A) for a view that selects
 * several rows. It is a standard edit key, which the shortcut system leaves to
 * whatever has focus, so the body handles it itself.
 */

import { isInputElement } from '@ui/shortcuts/utils';
import { useMemo } from 'react';

const isSelectAllKey = (event: React.KeyboardEvent): boolean =>
  (event.metaKey || event.ctrlKey) &&
  !event.shiftKey &&
  !event.altKey &&
  event.key.toLowerCase() === 'a';

/**
 * The key handler for the table body, or undefined for a table that does not
 * select rows, which leaves the key to the webview. A text field inside a row
 * keeps its own select-all.
 */
export function useGridTableSelectAllKey(onSelectAllRows: (() => void) | undefined) {
  return useMemo(() => {
    if (!onSelectAllRows) {
      return undefined;
    }
    return (event: React.KeyboardEvent<HTMLElement>) => {
      if (isSelectAllKey(event) && !isInputElement(event.target)) {
        event.preventDefault();
        onSelectAllRows();
      }
    };
  }, [onSelectAllRows]);
}
