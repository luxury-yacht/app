# Logs Contract

Three separate log surfaces; keep their scope, transport, settings, and buffers
separate.

| Surface | Shows | Scope and reads | Details |
| --- | --- | --- | --- |
| Application Logs | Luxury Yacht diagnostic log buffer | App-global, optionally cluster-annotated; app-state reads | [application-logs.md](application-logs.md) |
| Container Logs | Kubernetes pod/workload container logs | Object-panel pod/workload scope; cluster data-access reads | [container-logs.md](container-logs.md) |
| Node Logs | Node proxy log files or service query output | Object-panel Node scope; cluster data-access reads | [node-logs.md](node-logs.md) |

- Never mix Application Logs settings, buffers, or transports into Kubernetes
  log workflows.
- Document whether a new control filters frontend data or changes the backend
  target/query.
- Share viewer behavior only where the source supports it: a control both viewers can
  support goes in the shared piece, otherwise it is an optional feature.
- Validate with focused tests for the changed surface; transport changes also
  warrant a manual stream/fetch smoke test.

## Shared viewer shell

Container and Node Logs share one shell under
`frontend/src/modules/object-panel/components/ObjectPanel/Logs`; each keeps its
own source selection and transport.

| Concern | Owner |
| --- | --- |
| Search, level, and display options | `logOptionsReducer.ts` |
| Structured lines, levels, filters, parsed table, copy text | `hooks/useLogPresentation.ts`, over `logLineFormats.ts` and `logLevels.ts` |
| Icon bar, search row, count | `logToolbar.tsx`; chips in `logSearchChips.ts` |
| Shortcuts | `hooks/useLogKeyboardShortcuts.ts` |
| Raw and Pretty rows | `RawLogViewer.tsx` with `hooks/useVirtualizedLogRows.ts` |
| Errors, warnings, buffer-full indicator | `LogStatus.tsx` |
| Tail-following, Table rows, auto-refresh, Download; also used by Application Logs | `useLogScrollRestoration.ts`, `useLogDownloadMenu.tsx` in `@shared/hooks`; `@shared/components/logs` |

- Timestamps and previous logs are optional features, and a viewer without one has
  neither its button nor its shortcut. Node Logs has neither. Only Container Logs shows
  the level filter and markers.
- Pod, container, and timestamp come from the log entry, never from the message text.
- Levels are resolved before any filter, so a stack trace keeps the level of its error
  line when that line is filtered out. Container Logs also remembers it after that line
  leaves the buffer.
- Matches are highlighted in every filter mode except Invert.
- Closing the search row keeps its filter, and its button stays highlighted.
- Escape closes an open search row before it can close the panel tab.
- An empty log never changes the chosen view. Pretty and Table return to Raw only when
  lines are shown and none is structured.
- The time zone, timestamp format, buffer size, and container limits are app-wide
  settings, not per-tab options.
- A failure that leaves lines keeps them and reports above them. Copy and save failures
  are reported, never swallowed.

**Per-batch cost.** Busy streams deliver up to four batches a second, so per-batch work
must scale with the new lines, not the buffer. Parse, detect, and format each entry once,
keep any filter to one cheap pass, and build copy text and CSV only when copying. Check
with `mise exec -- wails3 task qc:benchmark-logs`. It also reports the follow-up a batch
triggers, which is where an auto-width Table column without `measurementSampleKey` shows
up: GridTable then measures every row again from a timer, outside the batch time.

## Shared raw-log layout

- Update the height cache immediately but publish its React state notification
  at most once per animation frame: a measured row can expose more unmeasured
  rows, and synchronous state updates from their refs recurse through commits.
- On cleanup, cancel pending notifications, disconnect observers, and clear
  measurements so StrictMode replay can remeasure after a canceled
  notification.
- Keep the row-key extractor stable across measurement renders. Cache updates
  still rebuild row positions; frame batching does not make layout cheap.
- Test tall wrapped rows, scrolling into unmeasured content, resizing,
  filtering to zero rows, wrap changes, and tail-following. Include padding in height
  assertions, and begin StrictMode tests before viewport sizing can hide a lost
  notification.
- Known gap: the update-depth crash
  ([LUXURY-YACHT-FRONTEND-2Q](https://luxury-yacht.sentry.io/issues/7722326368/))
  is fixed, but 1,000 long lines in a 200×600px viewport took about 1.6 s to
  settle after the fix, and the original Deployment's native retry is
  unverified. Crash prevention does not resolve that layout cost.
