# App Preferences Contract

Settings schema, preference persistence, optimistic updates, and runtime
effects. App-state reads use `appStateAccess`
([data access](data-access.md#broker-choice)).

## Backend schema and mutation

- `backend.PreferencesService` owns persisted preferences and coalesced
  lazy-load state.
- `backend/internal/preferenceschema` declares each preference once: its key,
  type, default, bounds, allowed values, and validation, plus the zoom bounds
  and the color pattern. It covers every preference `UpdateAppPreferences`
  accepts and no separate state (selected kubeconfigs, window geometry); zoom
  keeps its own commands. It also declares the color fields a saved theme
  holds (`ThemeFields`; see [Saved themes](#saved-themes-and-window-colors)).
- Writes (update and import) use the schema's `Validate`; reads of
  `settings.json` use its `Repair`, so the backend stores and serves the values
  the UI shows. Type errors, unknown enums, and malformed colors reject a write;
  integers never reject. An option-list integer (page size) keeps only an exact
  option, else the default. A range integer applies its non-positive rule to the
  raw number, then truncates toward zero and clamps. Import validates before
  repair, so an unknown enum or malformed color still rejects it.
- Package `backend` binds each key to its `AppSettings` field, effect route,
  and change-log text (`preferences_settings_data.go`). The `settings.json`
  mapping lives in `preferences_settings.go`. Adding a preference is one schema
  row, one binding row, and that mapping; tests fail on a missing binding,
  field, or mapping.
- `UpdateAppPreferences` validates the whole batch before mutating, persists
  normalized settings before runtime effects, and rejects the whole batch on
  validation or persistence failure. It returns normalized settings and changed
  keys; change that shape only when a workflow requires it.
- No preference-specific compatibility setters. A separate workflow needs a
  justified command contract reusing the common validation, persistence, and
  effect machinery.
- Persisted object-panel position and layout defaults belong to the backend
  settings contract, not frontend hydration fallbacks.
- Regenerate Wails bindings when settings DTOs or response shapes change, and
  the frontend contract (`go generate ./backend`) when the schema changes;
  freshness tests fail otherwise.

Cost Data keeps one ordered list of cost providers in local settings for every
cloud (AWS, Azure, and GCP). A provider has a stable ID, a name, a cloud, and a
credentials method; the backend lists each cloud's methods, so the frontend
keeps only their labels. A cluster's explicit provider is stored by provider ID in its
`clusterId` section alongside namespace scope and attention rules. To price a
cluster's nodes on a cloud (known from the nodes' provider IDs), the backend
uses the cluster's explicit provider, even one for another cloud, which leaves
the cluster with none; otherwise the first provider for that cloud in list
order; otherwise none, and the cost views ask the user to add one. Settings
shows the one list grouped by cloud, marks each group's first provider as that
cloud's Default, and reorders a provider only within its cloud, so other
clouds keep their positions. Each provider lists every cluster assigned to it, including contexts no longer in a
kubeconfig. Saving a provider sets exactly its clusters, taking any of them from
another provider; deleting one returns its clusters to automatic matching.
An Azure provider's only method reads Microsoft's public retail price list,
so it stores no credentials. Named AWS profiles resolve through the AWS SDK. An
AWS access-key provider's key ID, secret, and optional session token, or a GCP
provider's API key, live in the system credential store
(`com.luxury-yacht.cost-data`) under the provider ID; an edit that keeps the
method and types no key keeps the stored one. Switching to another
method, deleting the provider, or resetting settings deletes its credential
record. Factory Reset removes every provider's key, then the settings file; if
either step fails it puts the removed keys back, so the settings it leaves never
name a deleted key. Any provider change broadcasts `settings:cost-providers-changed`, and
every window reloads every cluster's cost data. Settings import preserves the
local providers and their assignments.

Round to two decimal places is a display preference, on by default. It is stored
inverted as `useExactCostPrecision` (off by default); turning rounding off shows
up to six decimal places. Both format the same underlying cost estimates in the
Cost views, the Overview Cost card, and Node Overview.

Idle cost is the node capacity no pod requested. Separate idle costs
(`separateIdleCost`) is off by default: each node's price is split by its
pods' requests, so its idle capacity is shared among them. Turned on, pods
are charged for the part of the node they request and the rest shows as idle.
The backend computes both breakdowns (`requestBased` and `capacityBased` in
the cost report), and the toggle picks one. It applies to the allocated views
(Namespaces, Workloads, Pods) and the Overview card.

Settings → Cost Data and the Cost views' toolbars change the same two
preferences through `useCostDisplaySettings`, so a toolbar change applies
everywhere and is logged like any other setting. The hook exposes precision as
Round to two decimal places for both, so the Settings switch and the toolbar's
".00" button are on together. The Nodes view has no Separate idle costs button
because node prices do not depend on it.

## Frontend metadata and rollback

- Hydrate with `readAppSettings` via `appStateAccess`; mutate through the
  common `UpdateAppPreferences` optimistic path. The typed store and setters live
  in `frontend/src/core/settings`; UI never imports preference-specific generated
  setters.
- Read a preference by key through the store: `usePreference(key)` in
  components, `getPreference(key)` for reads at action time, and
  `subscribePreference(key, listener)` for non-React reactions. A subscriber
  hears only its own key's changes, with the new value, in declaration order;
  a throwing subscriber is reported and does not stop the others or the save.
  Scope-keyed selectors (`getSidebarGroupExpanded`,
  `getObjectPanelLayoutDefaults`) read the same store. No per-preference
  event-bus events or one-off hooks.
- `appPreferences.generated.ts` (from `backend/internal/genpreferences`) is the
  frontend's only copy of the schema: the `AppPreferences` type, the key order,
  and each key's spec, plus the theme field specs (`THEME_FIELD_SPECS`).
  `appPreferences.ts` derives defaults and metadata from it and repairs values
  by the backend's rules (`repairThemeFieldValue` for theme colors);
  `appPreferences.parity.test.ts` runs the generated parity vectors for both. Settings sections read defaults, bounds,
  and options only through `getPreferenceMetadata` and
  `getIntegerPreferenceMetadata`, never copying backend constants.
- The Day.js timestamp format is the one deliberate difference: the frontend
  trims it and repairs an unsupported format to the default, while the backend
  keeps any non-empty format. Its tests are separate from the parity vectors.
- One confirmed base plus ordered pending edits owns optimistic state. Writes
  and success notifications run in edit order. Failure removes only the failed
  edit; later edits stay visible, even for the same key. Cache values,
  subscriber notifications, and the appearance-mode localStorage mirror follow
  that projection; restore the exact prior mirror when its owning edit fails.
- Hydration waits for pending writes and publishes schema/settings only if no
  edit or newer forced refresh invalidated the read. A native change callback
  starts hydration without awaiting it, so notification delivery can finish the
  write hydration waits on.
- Mounted controls subscribe to the owner and read its value; no second
  component-local rollback after a persistence failure. A typed field keeps
  only a draft while the user types (`PreferenceNumberRow`).
- After a saved change or a settings import, the saving window broadcasts
  `settings:preferences-changed` and every window force-hydrates
  (`windowBootstrap.ts`). An import broadcasts even when its own read-back
  fails, because the saved file changed.
- Transient component state and state needed before Wails is available stay
  frontend-owned (last Settings tab, first-paint appearance caches, and the
  `'system'` default in `frontend/index.html`'s inline script, which runs before
  any module loads); Settings displaying a value is no reason to move it to the
  backend.

## Saved themes and window colors

- Saved themes are the only stored colors; there are no shared active-color
  preferences. A theme holds tint, preserve-background, accent, and link for
  light and dark. `CreateTheme`, `UpdateTheme`, and import validate its colors
  with the schema's theme field rules; reads repair them. Every theme field is always sent (no
  `omitempty`): the frontend reads each as present. A settings file from before
  per-window themes seeds its default theme from the old active colors when it
  has none, then drops those keys.
- Each window paints its own theme and saves nothing to paint it
  (`core/settings/windowTheme.ts`, `useWindowTheme.ts`). An app window paints
  the theme `MatchThemeForCluster` returns for its selected cluster's context
  name; a panel window, for its own cluster's; a window with no cluster matches
  the empty name. Matching is read-only in the backend: first matching pattern
  in library order, the default theme last and matching every name. A window
  re-matches when its cluster changes and when the theme library changes.
- `CreateTheme` only adds a theme (an existing ID is a bad request). Every
  change to a saved theme goes through `UpdateTheme`, which writes only the
  fields it names onto the stored theme under the preferences lock; a theme
  that no longer exists is `NotFound`, never recreated. Settings sends only the
  fields an edit or rename changed, and runs its edits, creates, and deletes in
  order (a delete waits for queued edits), so a stale copy in one window cannot
  undo another window's rename or recreate a deleted theme. A theme another
  window deleted is not an error: an edit to it is dropped and deleting it
  again counts as done. Reorder is sent directly; `ReorderThemes` accepts only
  the library's exact ID set.
- Theme library writes (create, update, delete, reorder) notify the writing window and
  broadcast `settings:preferences-changed`; every window re-matches
  (`windowBootstrap.ts`), and so does an import.
- First paint: the matched theme is cached for `frontend/index.html` to replay
  in the next window. Until a window's theme is matched, appearance overrides
  leave that first paint in place.
- Settings → Appearance edits one saved theme: this window's theme until a
  theme's edit button picks another. While the Appearance tab is open this
  window previews the edited theme. Edits save as you go, in order (slider and
  color-picker moves after a 300 ms pause, other edits at once); a waiting edit
  of one theme saves when another theme is edited, and on unmount; a failed
  save is reported and the controls return to the saved theme; deleting a
  theme drops its waiting edit. Renaming and pattern changes keep check/cancel
  and validate the pattern first.

## Loading and runtime effects

- `PreferencesService` owns one coalesced lazy-load attempt. `EnsureLoaded`
  surfaces a load error without installing state or dispatching effects;
  `EnsureLoadedForStartup` joins that attempt and alone may, after a load error,
  atomically install a `startup-default` snapshot. Callers get copied snapshots and never hold the
  preferences mutex or call a raw loader.
- A successful load reaches callers only after the mutex is released and the
  container-log limits and permission-fetch concurrency have been pushed.
- A mutation captures its immutable snapshot and effect flags, persists under
  the lock, releases it, then dispatches through one stateless six-route
  dispatcher to owner-shaped write-only sinks. Persistence failure dispatches
  nothing.
- Sinks never read preferences, call another effect owner, or take a settings
  or refresh lock while holding a leaf-policy lock. Settings UI never calls
  runtime owners directly.

| Setting effect | Target owner |
| --- | --- |
| Error-reporting enablement | `ErrorReportingService` |
| Kubernetes client QPS/burst | `ClusterRuntimeManager` |
| SSRR fetch concurrency | `PermissionFetchPolicy` |
| Per-scope container-log target limit | `ContainerLogsSelectionPolicy` |
| Global container-log target limit | `RefreshCoordinator` |
| Metrics refresh interval | `RefreshCoordinator` |

Targets start with backend defaults. Successful load, startup-default fallback,
applicable updates, and import publish values after the lock is released. A
target failure is reported without suppressing the others; no target reaches
back into Preferences.

## Sidebar expansion preferences

- Four global preferences drive Resources and Extensions expansion: one per
  group for Cluster (shared across clusters) and one per group for Namespaces
  (shared across namespaces and clusters). A missing Resources value means
  expanded (it holds the default namespace view); a missing Extensions value
  means collapsed. Saved values, which earlier versions always wrote, are kept.
- Manual disclosure and explicit navigation reveal both update the shared
  state; namespace row expansion is separate.
- The shared sidebar hook reads each group's preference with `usePreference`,
  so hydration, sibling toggles, and rollback update mounted groups.

## Validation

Exercise the schema and binding coverage tests, the per-key save/reload round
trip, the Go/TypeScript parity vectors, whole-batch rejection, persistence
before effects, and frontend rollback for the changed preference; add
load/retry and independent effect failure when those paths change.
