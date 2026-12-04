/**
 * frontend/src/core/codemirror/theme.ts
 *
 * Module source for theme.
 * Implements theme logic for the core layer.
 */

import { HighlightStyle, syntaxHighlighting } from '@codemirror/language';
import type { Extension } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import { tags as t } from '@lezer/highlight';
import '@styles/overrides/codemirror.css';

const monoFontStack =
  '"SF Mono", Monaco, "Cascadia Code", "Roboto Mono", Consolas, "Courier New", monospace';

const viewStyleSpec = {
  '&': {
    backgroundColor: 'var(--code-surface)',
    height: '100%',
    fontFamily: monoFontStack,
    fontSize: 'var(--font-size-mono)',
    color: 'var(--code-text-primary)',
    borderRadius: 'var(--border-radius-sm)',
    border: '1px solid var(--code-border)',
  },
  '&.cm-focused': {
    outline: '1px solid var(--code-focus-ring)',
    outlineOffset: '2px',
  },
  '.cm-content': {
    padding: '0.75rem 0',
    color: 'var(--code-text-primary)',
    caretColor: 'var(--code-caret)',
  },
  '.cm-line': {
    padding: '0 0.75rem',
  },
  '.cm-cursor': {
    borderLeftColor: 'var(--code-caret)',
  },
  // A read-only editor still takes focus (for the Edit menu), and CodeMirror
  // draws its caret in any focused editor.
  '&.cm-read-only .cm-cursorLayer': {
    display: 'none',
  },
  '.cm-scroller': {
    fontFamily: monoFontStack,
    lineHeight: '1.5',
  },
  '.cm-gutters': {
    backgroundColor: 'var(--code-surface)',
    color: 'var(--code-gutter-text)',
    borderRight: '1px solid var(--code-border)',
  },
  '.cm-lineNumbers .cm-gutterElement': {
    padding: '0 0.5rem 0 0.75rem',
  },
  '.cm-activeLineGutter': {
    backgroundColor: 'var(--code-active-gutter-bg)',
  },
  '.cm-activeLine': {
    backgroundColor: 'var(--code-active-line-bg)',
  },
  // drawSelection() hides the native ::selection and paints selections as
  // .cm-selectionBackground rectangles instead. CodeMirror's base theme
  // styles the focused variant with a higher-specificity selector
  // (&light.cm-focused > .cm-scroller > ...), so this rule must match that
  // shape or focused (edit-mode) selections fall back to CodeMirror's
  // hardcoded colors while unfocused (read-mode) selections show the app
  // color.
  '.cm-selectionBackground, &.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground':
    {
      backgroundColor: 'var(--code-selection-bg)',
    },
  '.cm-selectionMatch': {
    backgroundColor: 'var(--code-selection-match-bg)',
    color: 'var(--code-selection-match-text)',
    outline: '1px solid var(--code-selection-match-outline)',
  },
  '.cm-searchMatch': {
    backgroundColor: 'var(--code-search-match-bg) !important',
    outline: '1px solid var(--code-search-match-outline)',
  },
  '.cm-searchMatch.cm-searchMatch-selected': {
    backgroundColor: 'var(--code-search-match-current-bg) !important',
    color: 'var(--code-search-match-current-text)',
    outline: '1px solid var(--code-search-match-current-outline)',
  },
  // Syntax-token spans sit inside the match mark; on the current match's
  // solid fill they take its text color so the match stays readable.
  '.cm-searchMatch.cm-searchMatch-selected *': {
    color: 'inherit',
  },
  '.cm-activeLine .cm-selectionMatch': {
    backgroundColor: 'var(--code-selection-match-bg)',
    color: 'var(--code-selection-match-text)',
    outline: '1px solid var(--code-selection-match-outline)',
    boxShadow: '0 0 0 1px var(--code-selection-match-outline) inset',
  },
  // highlightSelectionMatches also marks copies of the current match's text,
  // nested inside their search marks; the search mark alone shows them, so
  // every match looks the same.
  '.cm-searchMatch .cm-selectionMatch': {
    backgroundColor: 'transparent',
    color: 'inherit',
    outline: 'none',
    boxShadow: 'none',
  },
  '.cm-matchingBracket, .cm-nonmatchingBracket': {
    backgroundColor: 'var(--code-matching-bracket-bg)',
    outline: '1px solid var(--code-matching-bracket-outline)',
    color: 'var(--code-text-primary)',
  },
  '.cm-tooltip': {
    backgroundColor: 'var(--code-background)',
    color: 'var(--code-text-primary)',
    border: '1px solid var(--code-border)',
  },
  '.cm-tooltip-autocomplete ul': {
    fontFamily: monoFontStack,
  },
  '.cm-tooltip-autocomplete li[aria-selected]': {
    backgroundColor: 'var(--code-selection-bg)',
    color: 'var(--code-text-primary)',
  },
} as const;

const codeViewThemeLight = EditorView.theme(viewStyleSpec, { dark: false });
const codeViewThemeDark = EditorView.theme(viewStyleSpec, { dark: true });

const highlightSpecs = [
  {
    tag: [t.keyword, t.bool],
    color: 'var(--code-token-boolean)',
    fontWeight: '600',
  },
  {
    tag: [t.string, t.special(t.string)],
    color: 'var(--code-token-string)',
  },
  {
    tag: [t.number, t.float, t.integer],
    color: 'var(--code-token-number)',
  },
  {
    tag: [t.null, t.atom],
    color: 'var(--code-token-nullish)',
    fontStyle: 'italic',
  },
  {
    tag: [t.propertyName, t.attributeName, t.definition(t.propertyName)],
    color: 'var(--code-token-property)',
  },
  {
    tag: [t.tagName, t.typeName],
    color: 'var(--code-token-tag)',
  },
  {
    tag: [t.operator],
    color: 'var(--code-token-operator)',
  },
  {
    tag: t.punctuation,
    color: 'var(--code-token-punctuation)',
  },
  {
    tag: t.comment,
    color: 'var(--code-token-comment)',
    fontStyle: 'italic',
  },
  {
    tag: t.meta,
    color: 'var(--code-text-muted)',
  },
  {
    tag: t.invalid,
    color: 'var(--code-token-boolean)',
    textDecoration: 'wavy underline var(--code-token-invalid)',
  },
] as const;

const codeHighlightStyleLight = HighlightStyle.define(highlightSpecs, { themeType: 'light' });
const codeHighlightStyleDark = HighlightStyle.define(highlightSpecs, { themeType: 'dark' });

const codeHighlightLight = syntaxHighlighting(codeHighlightStyleLight);
const codeHighlightDark = syntaxHighlighting(codeHighlightStyleDark);

export interface CodeThemeSet {
  theme: Extension;
  highlight: Extension;
}

export const buildCodeTheme = (isDarkMode: boolean): CodeThemeSet =>
  isDarkMode
    ? { theme: codeViewThemeDark, highlight: codeHighlightDark }
    : { theme: codeViewThemeLight, highlight: codeHighlightLight };
