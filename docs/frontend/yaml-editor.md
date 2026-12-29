# YAML Editor Contract

The shared YAML editor (`frontend/src/shared/components/yaml`) serves object
YAML, Helm manifests, Helm values, and future YAML create/edit flows.
`YamlEditor.tsx` is the only component that mounts CodeMirror; never add another.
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
- Search runs from the editor header's own controls through `core/codemirror/search.ts`.
  Never open CodeMirror's search panel or use its match highlighter, which draws only while
  that panel is open. Keys in the find field step without focusing the editor, so the next
  key steps again. The search stays when the caller replaces the text (a refresh, Cancel, or
  Save); only a new editor starts with an empty one.
- Register as an `editor` keyboard surface when the editor needs key ownership.
- Read-only editors stay focusable (content carries a tabindex): clipboard and
  select-all shortcuts route to the surface containing focus, so an
  unfocusable editor silently loses Cmd/Ctrl+C/A. Only an *editable*
  CodeMirror counts as an input for shortcut suppression (`isInputElement` in
  `frontend/src/ui/shortcuts/utils.ts`), so single-key app shortcuts still work
  in focused read-only editors.
- A read-only editor sets CodeMirror's `readOnly` as well as `editable`:
  `editable` only stops typing, while editing keys and drop check `readOnly`.
- Clipboard semantics come from the Wails Edit menu (`menu:cut/copy/paste/
  selectAll` events), not browser defaults. Read and write the clipboard only
  through the [native adapter](../architecture/application-lifecycle.md#frontend-runtime-boundary).
- Select All sets the selection on editor state, not a DOM range: CodeMirror
  virtualizes long documents, so DOM ranges cover only the rendered viewport.

## Validation

Test read-only, editable, dirty, apply/error, and protected-range states as
relevant, and verify keyboard and focus manually.
