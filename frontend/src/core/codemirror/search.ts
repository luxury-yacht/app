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
  setSearchQuery,
} from '@codemirror/search';
import {
  type EditorState,
  type Extension,
  RangeSetBuilder,
  StateField,
  type Transaction,
} from '@codemirror/state';
import {
  type Command,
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
  // 1-based position of the current match (the one last stepped to or
  // selected), or null when there is none or an edit removed it.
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

const sameRange = (left: MatchRange, right: MatchRange): boolean =>
  left.from === right.from && left.to === right.to;

// The query in force after a transaction. A state field's update cannot read
// the transaction's new state, so this reads the query effects instead.
const queryAfter = (tr: Transaction): SearchQuery => {
  let query = getSearchQuery(tr.startState);
  for (const effect of tr.effects) {
    if (effect.is(setSearchQuery)) {
      query = effect.value;
    }
  }
  return query;
};

// The match a transaction leaves the main selection exactly on, if any.
const matchAtSelection = (tr: Transaction): MatchRange | null => {
  const { from, to } = tr.newSelection.main;
  const query = queryAfter(tr);
  if (from === to || !query.valid) {
    return null;
  }
  const first = query.getCursor(tr.newDoc, from, to).next();
  return !first.done && first.value.from === from && first.value.to === to ? { from, to } : null;
};

const nextCurrentMatch = (current: MatchRange | null, tr: Transaction): MatchRange | null => {
  const queryChanged = tr.effects.some((effect) => effect.is(setSearchQuery));
  if (queryChanged || tr.selection) {
    const selected = matchAtSelection(tr);
    if (selected) {
      return current && !tr.docChanged && sameRange(current, selected) ? current : selected;
    }
    if (queryChanged) {
      return null;
    }
  }
  if (!current || !tr.docChanged) {
    return current;
  }
  return { from: tr.changes.mapPos(current.from, 1), to: tr.changes.mapPos(current.to, -1) };
};

// The current match: the one the user last stepped to or selected. A
// selection elsewhere (a click in the text) leaves it current, edits move it
// with its text, and a new query starts over from the selection. An edit that
// removes its text leaves a range no match equals, so none reads as current.
const currentMatchField = StateField.define<MatchRange | null>({
  create: () => null,
  update: nextCurrentMatch,
});

const currentMatch = (state: EditorState): MatchRange | null =>
  state.field(currentMatchField, false) ?? null;

const currentMatchChanged = (update: ViewUpdate): boolean =>
  currentMatch(update.state) !== currentMatch(update.startState);

// CodeMirror's own match highlighter draws nothing unless its search panel is
// open, and the app draws its own search controls instead of that panel.
const buildMatchDecorations = (view: EditorView): DecorationSet => {
  const query = getSearchQuery(view.state);
  if (!query.valid) {
    return Decoration.none;
  }
  const current = currentMatch(view.state);
  const builder = new RangeSetBuilder<Decoration>();
  for (const { from, to } of view.visibleRanges) {
    const cursor = query.getCursor(view.state, from, to);
    for (let next = cursor.next(); !next.done; next = cursor.next()) {
      const match = next.value;
      if (match.to > match.from) {
        builder.add(
          match.from,
          match.to,
          current && sameRange(current, match) ? currentMatchMark : matchMark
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
        currentMatchChanged(update) ||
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
const currentMatchIndex = (state: EditorState, ranges: MatchRange[]): number => {
  const current = currentMatch(state);
  if (!current) {
    return -1;
  }
  let low = 0;
  let high = ranges.length - 1;
  while (low <= high) {
    const middle = (low + high) >> 1;
    const start = ranges[middle].from;
    if (start === current.from) {
      return sameRange(current, ranges[middle]) ? middle : -1;
    }
    if (start < current.from) {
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
  const index = currentMatchIndex(state, matches.ranges);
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

// Counts the matches once per query or document change; a new current match
// only looks up its place among the counted ones.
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
        } else if (!currentMatchChanged(update)) {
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

// CodeMirror's find commands step from the main selection, so a selection
// moved off the current match first goes back to it; and they open its own
// search panel for an invalid query (an unfinished regular expression), so
// only valid ones step.
const stepFromCurrentMatch = (view: EditorView, find: Command): boolean => {
  if (!getSearchQuery(view.state).valid) {
    return false;
  }
  const current = currentMatch(view.state);
  const { main } = view.state.selection;
  if (current && !sameRange(current, main)) {
    view.dispatch({ selection: { anchor: current.from, head: current.to } });
  }
  return find(view);
};

export const findNextMatch = (view: EditorView): boolean => stepFromCurrentMatch(view, findNext);

export const findPreviousMatch = (view: EditorView): boolean =>
  stepFromCurrentMatch(view, findPrevious);

/**
 * Returns the search extensions: CodeMirror's search state (the query the
 * find commands use), the current match, selection and search-match
 * highlighting, and the match-count reporter.
 */
export const createSearchExtensions = ({
  onMatchSummaryChange,
}: SearchExtensionOptions): Extension[] => [
  search(),
  currentMatchField,
  highlightSelectionMatches(),
  searchMatchHighlighter,
  searchMatchReporter(onMatchSummaryChange),
];
