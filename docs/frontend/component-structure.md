# Frontend Component Structure

Placement makes ownership obvious; dependencies flow from app infrastructure to
features to reusable building blocks.

## Directory Roles

| Directory | Owns |
| --- | --- |
| `core/` | App infrastructure, data brokers, refresh, capabilities, contexts, settings |
| `modules/` | User-facing feature workflows such as browse, namespace, object panel, object map |
| `ui/` | App shell: layout, navigation, settings, panels, modals, command palette, shortcuts |
| `shared/` | Reusable components, hooks, icons, actions, constants, and pure utilities |
| `styles/` | Global and shared CSS loaded by the app |

- Style with the tokens in `styles/tokens/` and `styles/appearance-modes/`. A
  `var(--name)` without a fallback must name a property something defines; an
  undefined one silently drops the declaration. `cssCascadeContracts.test.ts`
  enforces this.
- Name a background `X-bg` and the text that goes on it `X-text`, and use the two together.
  Older exceptions: `--color-accent-bg`, `--color-error-bg`, and the other
  `--color-<state>-bg` are pale tints, never the solid color, and `--color-error-text`,
  `--color-success-text`, and `--color-modified-text` are colored text for ordinary
  backgrounds and those tints.
- The accent can be any color, so text or icons on it never have a fixed color. Use
  `--color-accent-solid-bg` with `--color-accent-solid-text`, or a shade such as
  `--color-accent-dark-500` with its `-text`. `accentColor.ts` picks white or near-black for
  each. The same test enforces this where one rule sets both the fill and the color, and that
  no warning color follows the accent.
- Never add an import of a feature module to `shared/`, which holds rendering primitives
  only when they are independent of module state. Known gap: ten files there already
  import `@modules`, most for `useObjectPanel`, among them the object links and the
  shared action controller. Feature-local `hooks/`,
  `utils/`, and `types/` stay local; promote only when the dependency direction
  stays clean, and move cross-feature behavior down only once two real
  consumers need it.
- Feature code never bypasses the documented data-access, permission, refresh,
  keyboard, modal, table, tab, or YAML editor infrastructure.
- A dialog or tab for one object never carries its state over to a different cluster,
  namespace, or object. Key a dialog by its target's full identity, as `FileCopyModal` and
  `PortForwardModal` do.
- Cross-cluster comparison workflows live in `modules/global`. They may read
  multiple cluster-keyed states, but every refresh read and object/navigation
  reference keeps its originating `clusterId`. Cluster-only resource views stay
  in `modules/cluster`; never route Global views through the cluster resource
  manager.
- Cross-feature cluster runtime state lives in the React-free
  `core/cluster-workspace` store, which owns Wails runtime subscriptions.
  Contexts and hooks may select or adapt it but never mirror lifecycle, auth,
  health, scope revision, selection, or foreground serviceability in another
  map; feature code consumes its snapshot or a documented downstream wake-up
  event.

## Lazy Loading

Lazy loading preserves the loaded component's placement. Routes may use the
shared inline loading spinner. Portal-rendered panels and modals pass `null` as
the `withLazyBoundary` loading message so a pending module inserts no temporary
row into the app grid. Each view starts its import on first use and mounts
as soon as that import resolves, independently of other routes' loading
indicators. Suspense still handles nested content. Preserve import-error
reporting and test pending and resolved placement with a deferred module.

## Shared Transient Popups

- Shared dropdown menus render in a body-level portal so table, split-pane,
  modal, and docked-panel overflow cannot clip them or affect layout. The shared dropdown
  owns their placement, outside clicks, and keyboard surface. Style a portaled menu through
  `dropdownClassName`, never a trigger ancestor.
- Every selectable dropdown uses the shared `Dropdown`, not a native
  `<select>`, styled only by `styles/components/dropdowns.css`. Consumers may
  size the trigger for their slot but never restyle trigger, menu, options, or
  group headers per feature. Group options with `group: 'header'` rows, not
  custom markup.
- A focusable body-level popup declares its owning popup ID, and a control in
  the owning modal references it with `aria-controls`. The modal focus trap
  uses that relationship to keep the popup interactive without admitting
  unrelated body content.

## Multi-select Dropdown Options

- Every multi-select `Dropdown` renders option content through `DropdownFilterOption`, which
  owns the checkbox and its states. A custom `renderOption` delegates to it with a rich
  `label` node; never hand-roll its markup.
- A required option is on and cannot be changed. It is never explained with an extra word
  in the row.
- `dimWhenOff` is only for menus where "off" means absent from a view (the GridTable
  Columns menu). Filter menus never set it, since most of their options are off by default.
- Filter trigger text comes from `multiSelectFilterTriggerLabel`, so an empty selection
  never looks unfiltered. Columns menus name the hidden count instead.
- Each row's `only` shortcut (`enableOnlyAction`, default on) collapses the selection to
  that option; `Alt+Enter` does the same. It is disabled, not hidden, when the option is
  already the sole selection, so rows keep their shape. In the Columns menu it sits beside
  the drag grip and never replaces it.
- Row-level behavior such as drag-to-reorder uses `getOptionRowProps`;
  `renderOptionActions` owns only the trailing slot.

## Object-panel Overview rendering (descriptor-driven)

Details → Overview renders from per-kind descriptors; edit a kind's descriptor
instead of writing a component. The generated `*Details` DTO interfaces are the
data contract; descriptors are frontend view-layer code guarded by a drift
test. Rejected: pushing Overview vocabulary into Go or codegenning
descriptors from the backend registry — the generated DTO boundary already
closes the backend↔frontend loop.

Everything is under `modules/object-panel/components/ObjectPanel/Details/`:

- `Overview/OverviewRenderer.tsx` owns the frame and holds no per-kind logic. A descriptor
  (`Overview/descriptors/<area>.tsx`) lists a kind's rows, reads the raw DTO by key, and
  takes values that are not on the DTO from its `OverviewContext` argument, because it is
  not a component. A widget it renders may use hooks. Hide an empty row with the field's
  `hidden(dto)`, which avoids layout jitter.
- `Overview/descriptorRegistry.ts` maps each payload `detailType` to its descriptor. A
  missing or mistyped one fails typecheck. Custom resources resolve by their family facts,
  then fall back to `GenericOverview.tsx`.
- `Overview/driftCheck.test.ts` fails by name for a DTO field no descriptor accounts for.
  List a field shown elsewhere, or deliberately not shown, in `coveredElsewhere`.
- `objectDetailModel.ts` builds the sibling sections. A section is declared per detail type,
  never inferred from field presence, because names are overloaded across kinds (`rules` on
  Ingress and on Role, `pods` on Node).
  - Presentation sections are declared in `DETAIL_DERIVATIONS`.
  - A section a kind has because of a kind facet must cover exactly the detail types with
    that facet. Change the facet in the kind's backend descriptor, then add or remove the
    accessor TypeScript asks for.
- Consumers narrow the payload on `detailType` or index a tag-keyed table; they never cast
  `details`.
- A kind's own details reach the panel only inside that tagged payload. Never add a prop for
  one kind's fields to `ObjectPanel` or `DetailsTabProps`. The sections the backend sends
  beside the details (`managedBy`, `bestPractices`, `permissions`) have their own props.

Per-kind parity lives in the `*Overview.test.tsx` files. All but the Helm and generic ones
render `OverviewRenderer(descriptor, dto)` directly.
