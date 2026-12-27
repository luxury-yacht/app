/**
 * frontend/src/core/codemirror/callerDocument.ts
 *
 * Keeps an editor's document equal to the text its caller passes. The React
 * wrapper alone does not: for about a second after a keystroke it holds a new
 * text back, then applies it even if the caller has moved on, so the screen
 * shows a text the caller no longer has.
 */

import { EditorState, type Extension } from '@codemirror/state';
import type { EditorView } from '@codemirror/view';
import { ExternalChange } from '@uiw/react-codemirror';
import { type RefObject, useLayoutEffect, useMemo, useRef } from 'react';

/** Shows `value` as soon as it changes; the returned extension refuses any older one. */
export const useCallerDocument = (
  viewRef: RefObject<EditorView | null>,
  value: string
): Extension => {
  const latestRef = useRef(value);

  useLayoutEffect(() => {
    latestRef.current = value;
    const view = viewRef.current;
    // Compared as lines: CodeMirror drops the \r of a Windows line ending.
    if (!view || view.state.doc.eq(view.state.toText(value))) {
      return;
    }
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: value },
      annotations: [ExternalChange.of(true)],
    });
  }, [value, viewRef]);

  return useMemo(
    () =>
      EditorState.transactionFilter.of((transaction) => {
        const isStale =
          transaction.docChanged &&
          transaction.annotation(ExternalChange) &&
          !transaction.newDoc.eq(transaction.startState.toText(latestRef.current));
        return isStale ? [] : transaction;
      }),
    []
  );
};
