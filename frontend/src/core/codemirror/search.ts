/**
 * frontend/src/core/codemirror/search.ts
 *
 * Search for editors that draw their own search controls: CodeMirror's search
 * state and find commands, match highlighting, and the match count. The
 * editor never opens CodeMirror's own search panel.
 */

import {
  findNext,
  findPrevious,
  getSearchQuery,
  highlightSelectionMatches,
  type SearchQuery,
  search,
} from '@codemirror/search';
import { type EditorState, type Extension, RangeSetBuilder } from '@codemirror/state';
import {
  Decoration,
  type DecorationSet,
  type EditorView,
  ViewPlugin,
  type ViewUpdate,
} from '@codemirror/view';

export interface SearchExtensionOptions {
  // Receives the search's match count and current match whenever either
  // changes; null while the search is empty.
  onMatchSummaryChange: (summary: SearchMatchSummary | null) => void;
}

export interface SearchMatchSummary {
  // Matches counted, at most MAX_COUNTED_SEARCH_MATCHES.
  total: number;
  // 1-based position of the match the main selection covers, or null when
  // the selection is not on a match.
  current: number | null;
  // True when the document holds more matches than were counted.
  more: boolean;
}

// Bounds the ranges kept per document change, so a broad regular expression
// over a large document cannot allocate without limit on every edit.
export const MAX_COUNTED_SEARCH_MATCHES = 10_000;

interface MatchRange {
  from: number;
  to: number;
}

interface CountedMatches {
  ranges: MatchRange[];
  more: boolean;
}

const matchMark = Decoration.mark({ class: 'cm-searchMatch' });
const currentMatchMark = Decoration.mark({ class: 'cm-searchMatch cm-searchMatch-selected' });

const isSelectedRange = (state: EditorState, { from, to }: MatchRange): boolean =>
  state.selection.main.from === from && state.selection.main.to === to;

// CodeMirror's own match highlighter draws nothing unless its search panel is
// open, and the app draws its own search controls instead of that panel.
const buildMatchDecorations = (view: EditorView): DecorationSet => {
  const query = getSearchQuery(view.state);
  if (!query.valid) {
    return Decoration.none;
  }
  const builder = new RangeSetBuilder<Decoration>();
  for (const { from, to } of view.visibleRanges) {
    const cursor = query.getCursor(view.state, from, to);
    for (let next = cursor.next(); !next.done; next = cursor.next()) {
      const match = next.value;
      if (match.to > match.from) {
        builder.add(
          match.from,
          match.to,
          isSelectedRange(view.state, match) ? currentMatchMark : matchMark
        );
      }
    }
  }
  return builder.finish();
};

const searchQueryChanged = (update: ViewUpdate): boolean =>
  getSearchQuery(update.state) !== getSearchQuery(update.startState);

const searchMatchHighlighter = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet;

    constructor(view: EditorView) {
      this.decorations = buildMatchDecorations(view);
    }

    update(update: ViewUpdate) {
      if (
        searchQueryChanged(update) ||
        update.docChanged ||
        update.selectionSet ||
        update.viewportChanged
      ) {
        this.decorations = buildMatchDecorations(update.view);
      }
    }
  },
  { decorations: (plugin) => plugin.decorations }
);

const countMatches = (state: EditorState, query: SearchQuery): CountedMatches => {
  const ranges: MatchRange[] = [];
  if (!query.valid) {
    return { ranges, more: false };
  }
  const cursor = query.getCursor(state);
  for (let next = cursor.next(); !next.done; next = cursor.next()) {
    if (ranges.length === MAX_COUNTED_SEARCH_MATCHES) {
      return { ranges, more: true };
    }
    ranges.push({ from: next.value.from, to: next.value.to });
  }
  return { ranges, more: false };
};

// Ranges come from one forward cursor, so their starts strictly increase.
const selectedMatchIndex = (state: EditorState, ranges: MatchRange[]): number => {
  const { from } = state.selection.main;
  let low = 0;
  let high = ranges.length - 1;
  while (low <= high) {
    const middle = (low + high) >> 1;
    const start = ranges[middle].from;
    if (start === from) {
      return isSelectedRange(state, ranges[middle]) ? middle : -1;
    }
    if (start < from) {
      low = middle + 1;
    } else {
      high = middle - 1;
    }
  }
  return -1;
};

const summarizeMatches = (
  state: EditorState,
  query: SearchQuery,
  matches: CountedMatches
): SearchMatchSummary | null => {
  if (!query.search) {
    return null;
  }
  const index = selectedMatchIndex(state, matches.ranges);
  return {
    total: matches.ranges.length,
    current: index < 0 ? null : index + 1,
    more: matches.more,
  };
};

const sameSummary = (left: SearchMatchSummary | null, right: SearchMatchSummary | null): boolean =>
  left === right ||
  (left !== null &&
    right !== null &&
    left.total === right.total &&
    left.current === right.current &&
    left.more === right.more);

// Counts the matches once per query or document change; a selection change
// only looks up which counted match it covers.
const searchMatchReporter = (onChange: (summary: SearchMatchSummary | null) => void) =>
  ViewPlugin.define((view) => {
    let query = getSearchQuery(view.state);
    let matches = countMatches(view.state, query);
    let reported: SearchMatchSummary | null = null;
    return {
      update(update: ViewUpdate) {
        if (searchQueryChanged(update) || update.docChanged) {
          query = getSearchQuery(update.state);
          matches = countMatches(update.state, query);
        } else if (!update.selectionSet) {
          return;
        }
        const summary = summarizeMatches(update.state, query, matches);
        if (!sameSummary(summary, reported)) {
          reported = summary;
          onChange(summary);
        }
      },
    };
  });

// CodeMirror's find commands open its own search panel when the query is
// invalid (an unfinished regular expression); step only through valid ones.
export const findNextMatch = (view: EditorView): boolean =>
  getSearchQuery(view.state).valid && findNext(view);

export const findPreviousMatch = (view: EditorView): boolean =>
  getSearchQuery(view.state).valid && findPrevious(view);

/**
 * Returns the search extensions: CodeMirror's search state (the query the
 * find commands use), selection and search-match highlighting, and the
 * match-count reporter.
 */
export const createSearchExtensions = ({
  onMatchSummaryChange,
}: SearchExtensionOptions): Extension[] => [
  search(),
  highlightSelectionMatches(),
  searchMatchHighlighter,
  searchMatchReporter(onMatchSummaryChange),
];
