# Application Logs Contract

Application Logs are Luxury Yacht's own diagnostic log buffer, not Kubernetes
container or node logs.

## Rules

- Keep Application Logs app-global. Cluster metadata may annotate entries, but
  the buffer is not cluster-scoped refresh data. Reads use `appStateAccess`, not
  `dataAccess`.
- Entries carry level, source, message, sequence, and optional cluster
  metadata. Keep source names and levels stable for filters and support
  workflows; filters must not depend on unstable message strings.
- Frontend diagnostic producers use the app log client wrapper, never generated
  Wails bindings directly.
- Reading logs must not write log entries (no feedback loops).
- Clearing empties only the app diagnostic buffer; it never affects Kubernetes
  log viewers.
- `app-logs:added` is sent at most once per 250 ms with the newest sequence, and the panel
  reads every entry after its last one, so batching never drops a write.
- The cluster, component, and level filters use explicit `all`, `some`, and `none`.
  Deselecting the last option shows no entries; it never reverts to unrestricted. `all`
  stays open-ended as new log sources appear.
- The backend buffer and the panel's rows keep a fixed 10,000 entries. It is not a setting
  and never follows the Logs tabs' Buffer size: troubleshooting the app can need more
  history than a pod's logs.
- The panel behaves like a Logs tab and uses its
  [shared pieces](overview.md#shared-viewer-shell). Scrolling up holds the shown lines,
  even past the buffer cap, until Resume scrolling or a scroll back to the bottom.
- `AppLogService` is composed once and lives until process teardown so other
  owners can log through startup and shutdown. Factory Reset clears it after
  the other owner resets finish; it is never recreated
  ([application-lifecycle.md](../../architecture/application-lifecycle.md)).

## Ownership

- Buffer, logger, frontend ingestion, reads, and clear: `backend.AppLogService`
  (`backend/app_log_service.go`, `backend/app_log_service_commands.go`)
- Error capture bridge: `backend/internal/errorcapture`
- Frontend app log client: `frontend/src/core/logging/appLogsClient.ts`
- Panel: `frontend/src/ui/panels/app-logs`; app-state reads:
  `frontend/src/core/app-state-access`
