# App Preferences Contract

Settings schema, preference persistence, optimistic updates, and runtime effects.
App-state reads use `appStateAccess` ([data access](data-access.md#broker-choice)).

## Schema and writes

- `backend.PreferencesService` is the only owner of `settings.json`, its lock, and lazy
  loading. `backend/internal/preferenceschema` declares each preference and saved-theme
  field once: key, type, default, bounds, allowed values, and validation.
- Adding a preference is one schema row, one binding row
  (`preferences_settings_data.go`), and its `settings.json` mapping
  (`preferences_settings.go`). Tests fail on a missing one. Selected kubeconfigs and
  window geometry are separate state, and zoom keeps its own commands.
- Writes and imports use the schema's `Validate`, which rejects type errors, unknown
  enums, and malformed colors but never an integer. Reads use `Repair`. Import validates
  before it repairs, so a bad value still rejects the file.
- `UpdateAppPreferences` validates the whole batch, saves, then runs effects. A
  validation or save failure rejects the whole batch.
- No preference-specific backend setters or compatibility commands. A workflow that needs
  its own command reuses the common validation, persistence, and effects.
- Defaults belong to the backend schema, never to frontend hydration fallbacks.
- Regenerate bindings when a settings DTO changes, and the frontend contract
  (`go generate ./backend`) when the schema changes.

## Cost providers and display

Pricing: [cost-data.md](cost-data.md).

- One ordered provider list covers every cloud. A cluster's nodes use its explicit
  provider, even one for another cloud, which leaves the cluster with none; otherwise the
  first provider for that cloud; otherwise none.
- Reordering a provider moves it only within its cloud. Saving one sets exactly its
  clusters, taking them from other providers. It also lists clusters whose context is no
  longer in a kubeconfig.
- Keys live in the system credential store under the provider ID, never in
  `settings.json`. An edit that keeps the method and types no key keeps the stored one.
  Changing the method, deleting the provider, or resetting settings deletes it.
- Factory Reset removes the keys, then the settings file. If either step fails it puts
  the keys back, so settings never name a deleted key. Known gap: an unreadable settings
  file names no providers, so a reset then leaves their keys in the credential store.
- Import keeps the local providers and their assignments.
- Any provider change broadcasts `settings:cost-providers-changed`, and every window
  reloads every cluster's cost data, because any cluster's provider may have changed.
- Rounding to two decimal places is on by default and stored inverted, as
  `useExactCostPrecision`. Separate idle costs (`separateIdleCost`) is off by default.
  Settings and the Cost toolbars change both through `useCostDisplaySettings`. The Nodes
  view has no idle button, because node prices do not depend on it.

## Frontend state and rollback

- Read by key through the store in `frontend/src/core/settings`: `usePreference` in
  components, `getPreference` at action time, `subscribePreference` elsewhere. No
  per-preference events, hooks, or generated setters. The one exception is the cross-window
  `settings:appearance-mode-changed`.
- Write through a typed setter in `appPreferences.ts`, which queues the edit with rollback
  and the broadcast. UI never calls `UpdateAppPreferences` directly.
- `appPreferences.generated.ts` is the frontend's only copy of the schema. Settings reads
  defaults, bounds, and options through `getPreferenceMetadata` and
  `getIntegerPreferenceMetadata`. Generated parity vectors hold the Go and TypeScript
  repair rules together.
- The one deliberate difference is the Day.js timestamp format: the frontend repairs an
  unsupported format to the default, and the backend keeps any non-empty one.
- Optimistic state is one confirmed base plus ordered pending edits. Writes run in order,
  and a failure removes only its own edit; later edits stay, even for the same key.
  Everything derived from it follows, including the appearance mirror in localStorage.
- Hydration waits for pending writes, and reads again if an edit or a newer refresh
  invalidated the read. A native change callback starts hydration without awaiting it, or it
  would block the write that hydration waits for.
- Controls show the owner's value and never roll back by themselves. A typed field keeps
  a draft only while the user types.
- After a save or import, the window broadcasts `settings:preferences-changed` and every
  window reloads. An import broadcasts even when its own read-back fails, because the
  file changed.
- State needed before Wails is available stays in the frontend: the first-paint
  appearance caches and the `'system'` default in `frontend/index.html`. So does UI-only
  state such as the last Settings tab. Showing a value in Settings is no reason to move
  it to the backend.

## Saved themes and window colors

- Saved themes are the only stored colors. Every theme field is always sent (no
  `omitempty`), because the frontend reads each as present.
- Each window paints its own theme and saves nothing to do so: the first theme whose
  pattern matches its cluster's context name (`MatchThemeForCluster`). The default theme
  is last and matches everything.
- Change a saved theme only through `UpdateTheme`, sending only the fields the user
  changed. Then a stale copy in one window cannot undo another window's change.
  `CreateTheme` rejects an existing ID, and `UpdateTheme` never recreates a deleted theme.
- A theme that another window deleted is not an error: an edit to it is dropped, and
  deleting it again counts as done. A delete waits for queued edits.
- `ReorderThemes` accepts only the library's exact set of IDs.
- Theme writes and imports broadcast `settings:preferences-changed`, and every window
  matches again.
- The matched theme is cached for `frontend/index.html` to paint in the next window.
  Until a window's theme is matched, appearance changes leave that first paint alone.
- Settings → Appearance saves as you go and previews the edited theme in its own window.
  Renames and pattern changes keep check and cancel.

## Loading and runtime effects

- Loading is one shared attempt. `EnsureLoaded` returns a load error and installs
  nothing. Only `EnsureLoadedForStartup` may fall back to defaults. After that,
  `EnsureLoaded` returns those defaults without an error, so check `Provenance`
  (`startup-default`) where defaults are unsafe.
- Callers get copies, and never hold the preferences mutex or call a raw loader.
- Save under the lock, release it, then dispatch effects. A failed save dispatches
  nothing. A failed effect is reported and does not stop the others.
- Loading, the startup fallback included, pushes effects before any caller gets the
  snapshot. A new effect goes in both `loadSettingsSideEffects` and
  `allSettingsSideEffects`, or it is not applied after a restart. Only error reporting is
  left out of the first, because `InitializeErrorReporting` applies it at startup.
- Effect sinks are write-only. They never read preferences, call another owner, or take a
  settings or refresh lock while holding a leaf-policy lock. Settings UI never calls a
  runtime owner directly.

| Setting effect | Target owner |
| --- | --- |
| Error-reporting enablement | `ErrorReportingService` |
| Kubernetes client QPS/burst | `ClusterRuntimeManager` |
| SSRR fetch concurrency | `PermissionFetchPolicy` |
| Per-scope container-log target limit | `ContainerLogsSelectionPolicy` |
| Global container-log target limit | `RefreshCoordinator` |
| Metrics refresh interval | `RefreshCoordinator` |
| Background clusters to keep live, memory threshold | `RefreshCoordinator` |

## Sidebar expansion

- Three global preferences: Cost and Extensions for Cluster, shared by all clusters, and
  Extensions for Namespaces, shared by all namespaces and clusters. A missing value means
  collapsed.
- Opening a group by hand and by navigation both update the shared value. Namespace row
  expansion is separate.
