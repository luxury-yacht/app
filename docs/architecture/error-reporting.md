# Error Reporting

Packaged builds report frontend and backend errors to Sentry Cloud. Reporting is
**on** by default but starts only after the saved preference loads. **Settings →
Data Management → Telemetry** turns both reporters off. Development builds never
report, whatever the environment holds.

Sentry receives application failures only. Kubernetes behavior and cluster
conditions are never reported, even when the user sees them as errors
([expected outcomes](#cancellation-and-expected-outcomes)).

Only `frontend/src/core/telemetry/sentry.ts` and `internal/sentry` import Sentry
SDKs. Feature code never calls Sentry: `errorHandler`, `ErrorSurface`,
`runUserAction`, and the data-access wrapper do.

## Enablement and Consent

- A missing setting means on. An unreadable one is an error, and both reporters stay
  off, because it may hold an opt-out.
- The backend reporter switches only after the setting is written. Only a preference
  that really loaded may enable it at startup.
- Failures while the preference loads wait in memory. Reporting on sends them; an
  opt-out or an unreadable preference discards them.
- `windowBootstrap.ts` imports the workspace and panel roots only after initialization,
  or a module-level failure reaches an uninstrumented page.
- Turning reporting off stops sending. It does not delete events already in Sentry.

## Error Status Contract

Every backend error that crosses to the frontend carries one typed status
(`backend/internal/errorstatus`), so no layer decides from message text.

- `Classify` prefers a status attached at a boundary, then app denials, Kubernetes
  statuses, auth errors, and known transport conditions. Anything else is `Unknown`.
- It travels as the Wails error `cause`, the refresh HTTP body, a stream frame's
  `errorDetails`, or a result's `error`. A Wails framework failure has none and is
  reported.
- Attach what only the boundary knows: `BadRequest` for caller input,
  `ClusterNotReady` or `RefreshUnavailable` for a cluster or service that is not
  serving, `Conflict` for an action that current state rules out, and `UserAction` for
  a gated action, so its denial is shown.
- A bounded object action that runs out of time is `NoAnswerInTime`: the cluster went
  silent, and the write may have landed, so it is not retryable.
- `ref` names the object whose lookup failed. Only the producer that looked up that
  exact object sets it. "Not found" means deleted only after `ConfirmsObjectAbsent`
  (or, for a Helm release, when Helm storage has no record): a proxy's or an unserved
  version's 404 proves nothing.
  Never take identity from Kubernetes `details`.
- YAML conflicts are response data, not errors. Live YAML never enters the error path.

## Frontend Boundaries

- `errorHandler.ts` takes the category and retry policy from the status. It
  skips the toast only for an expected credential failure or read denial,
  which other UI already shows.
- Notifications identify the cluster from the gated action's target or
  the failed read's refresh scope. A timed-out write tells the user to
  verify the outcome before repeating it. Retry requires both a retryable
  error and an operation to run.
- A 409 is `CONFLICT`, not `VALIDATION`: "check your input" would mislead.
- `expectedErrors.ts` makes the one reporting decision, from the status's `expected`.
  Neither category nor message text ever suppresses a report.
- The object panel treats a `NotFound` as deletion only when its `ref` is the panel's
  own object.
- `ErrorSurface` renders dynamic error text and reports operational errors when shown.
  Validation and already-reported text must say so. `handleOperational` is for
  failures without a surface.
- Biome bans raw error text in JSX and production `console.error`.
  `check:error-reporting-boundaries` follows errors through aliases, props, and state.

## Context And Breadcrumbs

- Every event and breadcrumb belongs to one operation ID (`broker-read-N`,
  `user-action-N`, `ui-error-N`, `backend-report-N`, or the refresh correlation ID).
  Breadcrumbs from another operation, view, or cluster are dropped, so unrelated
  activity never looks like the trail.
- Breadcrumb and operation fields are closed allowlists. Never copy labels, scopes,
  messages, object names, or arbitrary maps.
- User work outside the broker runs through `runUserAction`.

## Backend Reporting

- `internal/sentry` sits in the module root because bootstrap and `backend` both
  import it.
- Use `ErrorWithCause`, `applog.ReportError`, or `Dependencies.LogRequestFailure`, and
  wrap with `%w`, so the typed error survives. A string-only `ERROR` becomes
  `sentryreporting.LoggedError`; renaming that type renames every such issue.
- A helper that reported an error returns it marked. Propagate it. There is no gateway
  fallback, so a resource service reports its own failures.
- Repeated metrics failures report once per API per run of failures. An absent Metrics
  API is expected.
- Sentry groups on the innermost frame, so `beforeSend` drops reporting frames.
  Register every helper that only logs in `logForwarders`
  (`internal/sentry/reporter.go`), or it becomes the culprit for all its callers; that
  has happened in production.
- `in_app` covers only this module, or dependency upgrades would regroup issues.
  Neither reporter uses a custom fingerprint.

## Privacy Boundary

- Both SDKs disable automatic user, request, header, cookie, body, and query
  collection. The frontend also disables database, AI, and stack-variable collection,
  the culture context (locale and time zone), and automatic DOM, console, network,
  history, and session breadcrumbs. The backend scrubber clears stack variables.
- A final scrubber on each side removes requests, IPs, hostnames, usernames, emails,
  URLs, credentials, home paths, and cluster and namespace names, even if a later SDK
  fills a field again. Names become aliases such as `cluster-1`.
- Object names are removed too, but text redaction finds only quoted names,
  `namespace/name`, and names with a digit, dot, dash, or underscore after a kind. Pass
  any other name through `Operation.WithPrivateResourceNames`, which redacts it and never
  sends it.
- Only the shape of a permission check (group, version, resource, verb, scope type) is
  exempt from text redaction.
- From a Kubernetes status only the reason, code, retry delay, group and kind, and
  allowlisted causes are kept. The message is replaced, because validation errors echo
  manifest values, and a field path with free-form keys becomes `[field]`.
- Rejected: redacting every word after a kind noun. It destroys `service unavailable`.
- Frames keep repository-relative paths, or `app:///assets/…` for bundles, so hidden
  source maps resolve. The frontend sends five scrubbed source lines around each frame.
- Reports are pseudonymous, not anonymous: a random `anonymizedId` is the frontend user
  ID. Backend events and installation metrics carry no ID.

## Telemetry Cadence

These are separate signals, never interchangeable counts.

| Signal | When sent | Measures |
| --- | --- | --- |
| `app.installation.registered` | Once per `anonymizedId`, retried until delivered | Approximate new installations |
| `app.installation.upgraded` | Once per newer release; `from.version` is `unknown` before tracking existed | Upgrades, not installations |
| Frontend Release Health session (not Session Replay) | Once per window page load, including panel windows and hard reloads | Page loads, not launches; no heartbeat, duration, or actions |
| Error event | When a reportable failure crosses a boundary | One failure |

- A launch sends registration or an upgrade, never both. The reported version only
  moves forward. Non-release builds never report upgrades.
- Sentry keeps these metrics for 30 days, so they are never all-time totals.
- Only the frontend sends sessions, so 0% backend adoption is not disuse. Use frontend
  **Users** for active installations.
- Factory Reset deletes the ID and waits for a registration in flight, so the old ID
  cannot come back.
- Registration runs in the background and never delays launch.

## Cancellation and Expected Outcomes

- Cancellation is expected and never reported.
- Every Kubernetes API answer is expected, except a rejection of how the app built the
  request (405, 406, 415). That one is reported even inside a joined error or a
  cluster outcome.
- Mark work the cluster did not complete `ClusterOutcome`: a debug pod that never
  starts, a failed shell stream, a failed chart hook. If one of its parts is
  reportable by itself, mark it `ApplicationFailure`. A failed rollback hook is not
  recognized yet, so it is reported unless it outlasts Helm's wait.
- A bare client-side deadline is reported, except a bounded object action's
  (`NoAnswerInTime`) and the limit on starting a cluster's data services
  (`ClusterNotReady`). One inside a network error is connectivity.
- Known credential and connectivity failures stay local; unrecognized ones are
  reported. The auth recovery loop alone treats an unknown probe failure as
  connectivity, because it must not invalidate credentials.
- Captured library stderr is only logged. It names no cluster, so never attach it to an
  error or show it as an event.

## Build Configuration

- Release builds embed `SENTRY_FRONTEND_DSN` and `SENTRY_BACKEND_DSN`. The token, org,
  and project only upload source maps ([RELEASE.md](../../RELEASE.md)). Forks need none.
- Never put `SENTRY_AUTH_TOKEN` in a `VITE_` variable: those reach the webview.
- The Vite plugin keeps `telemetry: false`, uploads hidden source maps, and deletes the
  `.map` files.
- A packaged backend accepts a `SENTRY_BACKEND_DSN` override. Release and environment
  have none.
