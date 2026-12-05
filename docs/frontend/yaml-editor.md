# YAML Editor Contract

The shared YAML editor (`frontend/src/shared/components/yaml`) serves object
YAML, Helm manifests, Helm values, and future YAML create/edit flows.
Kubernetes policy and identity live outside it. Read, diff, apply, merge, and
live-object refresh belong to the workflow layer
([YAML editing](../architecture/yaml-editing.md); object-panel workflows in
`frontend/src/modules/object-panel`), routed through the documented
data-access/action boundaries.

## Rules

- Callers pass complete object identity; the editor never infers cluster, GVK,
  namespace, or name.
- Mode selection (read-only, editable draft, protected-range editing,
  diff/review) and protected ranges are caller policy. The editor exposes
  focused primitives for text, markers, keyboard handling, and diagnostics.
- Line wrapping defaults on; callers may expose the `lineWrapping` option as a
  user toggle.
- Caller-specific decorations, such as the Helm Values override gutter
  (`ObjectPanel/Helm/helmValuesOverrideGutter.ts`), go through `extraExtensions`
  and must stay sparse. Always-on decoration of a common condition was
  rejected (see [YAML editing](../architecture/yaml-editing.md#rejected-approaches)).
  Render non-text rows as widgets so copy and search still see only the YAML.
- Search runs from the editor header's own controls; CodeMirror's search panel
  stays closed. Match highlighting, the `current/total` count, and stepping
  between matches come from `core/codemirror/search.ts`
  (`createSearchExtensions`, `findNextMatch`, `findPreviousMatch`):
  CodeMirror's own highlighter draws only while its panel is open, and its
  find commands open that panel for an invalid regular expression. The
  current match (count and solid fill) is the one last stepped to or
  selected, held in editor state rather than read from the selection: a
  click elsewhere keeps it, the next step goes on from it, edits move it, and
  a new query starts over. The search also stays when the caller replaces the
  text (a refresh, another view, Cancel or Save): the count is taken on the
  new text and no match is current until the next step. Only a new editor
  starts with an empty search. Keys in
  the find field (Enter, Shift+Enter, arrows) step without focusing the
  editor, so the next key steps again. The field and count share a `<label>`
  so a click on the count focuses the field; the input's `aria-label` keeps
  the count out of its accessible name.
- Register as an `editor` keyboard surface when the editor needs key ownership.
- Read-only editors stay focusable (content carries a tabindex): clipboard and
  select-all shortcuts route to the surface containing focus, so an
  unfocusable editor silently loses Cmd/Ctrl+C/A. Only an *editable*
  CodeMirror counts as an input for shortcut suppression (`isInputElement` in
  `frontend/src/ui/shortcuts/utils.ts`), so single-key app shortcuts still work
  in focused read-only editors.
- A read-only editor sets CodeMirror's `readOnly` as well as `editable`:
  `editable` only stops typing, while editing keys (Backspace, Enter, Tab,
  undo) and drop check `readOnly`, so a focused editor would otherwise change.
  It also carries the `cm-read-only` class, whose theme rule hides the caret
  CodeMirror draws in any focused editor.
- Clipboard semantics come from the Wails Edit menu (`menu:cut/copy/paste/
  selectAll` events), not browser defaults. Clipboard reads go through the
  Go-side `ClipboardGetText`; `navigator.clipboard.readText` is
  permission-gated in the WebView and fails silently.
- Select All sets the selection on editor state, not a DOM range: CodeMirror
  virtualizes long documents, so DOM ranges cover only the rendered viewport.
- Selection styling must match CodeMirror's focused-selection specificity
  (`&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground`
  in `core/codemirror/theme.ts`), or focused editors silently fall back to
  CodeMirror's hardcoded colors.

## Validation

Test read-only, editable, dirty, apply/error, and protected-range states as
relevant, and verify keyboard and focus manually.
