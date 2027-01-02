# Container Logs Contract

Container Logs show pod and workload output in the Object Panel. They are neither
Application nor Node Logs. Viewer controls come from the
[shared viewer shell](overview.md#shared-viewer-shell).

## Rules

- The live stream and the previous-logs fetch share one scope and resolver
  (`containerlogs.Resolve`) over one target table (`kindregistry.LogTargets`), so they
  agree on pods and containers. Each kind declares its target in `Descriptor.Logs`.
- Frontend filters (search, levels, display mode, timestamps, wrap, ANSI) never change what
  the backend reads. Previous logs, history size, follow, and target caps do.
- Source selection is explicit `all`, `some`, or `none`. `none` reads nothing and carries
  `matchNone=true` without dropping the cluster-prefixed scope. The Pods and Containers
  dropdowns change one selection, and a dropdown whose sources are not listed yet keeps its
  choice.
- Live logs come only from the stream, with no fetch fallback. Previous logs stay in the
  tab's own state and never touch the live buffer.
- `containerLogsStreamManager` is the only writer of `container-logs` state. Never enable
  the scoped domain and also start the stream for one consumer. A reconnect or remount with
  cached entries must not show the first-load state.
- The workload's pod list hides a deleted pod's lines first (`useActivePodSet.ts`), and the
  stream then removes them from the buffer. Pod lists lag, so a pod whose first line
  arrives after the latest list stays visible until the next one. An unreadable list hides
  nothing. An empty one hides everything once the workload has had pods.
- The container inventory is read again when shown lines name a container it lacks, once
  per container, so one that never appears cannot loop.
- **Following the tail is the user's choice.** Only a user scroll pauses it, and only a
  user scroll or Resume scrolling resumes it, in every view. Reconnects, tab changes,
  measurement, and programmatic scrolls keep it.
- While paused, shown rows stay, even after the buffer evicts them, and new ones go after
  them (`useAnchoredLogEntries.ts`). Hiding a Pod removes its rows. Live and
  previous logs each track access changes for their own data. A change
  invalidates that view's paused rows even with auto-refresh off. Only lines
  still permitted can return. Resuming returns to time order.

## Stream

Frames and phases: `containerLogsStreamProtocol.ts`, `containerlogsstream/types.go`.

- The first client frame carries the scope, selection, and buffer limits, which bound every
  read, because the client cannot hold more. Closing the panel drops the buffer.
- **Resume, not replay.** A restart with the same selection and no larger buffer sends each
  container's newest timestamp and its lines there. The server sends only what follows. One
  unusable point voids all of them. Anything else reads full history and replaces the
  buffer.
- Resuming loses no unread line that the client could hold. It may repeat lines when the
  replay is ambiguous. Lines are compared as their JSON form, so invalid UTF-8 matches.
- A snapshot applies only on its last frame. Lines that did not fit are `trimmed`; live
  lines lost because delivery fell behind are `dropped`. Never mix them.
- The server names pods that ended and did not come back within 10 s, and the client drops
  their lines. A StatefulSet pod recreated under its name keeps them. A resumed snapshot
  does not wait: it names every resumed pod that does not exist at that moment.
- A problem with one container is an `issue` and never sets `error`.
  A transient failure cannot clear a confirmed denial. The server publishes
  the denial before sending new lines from a successful retry. Other
  containers can continue delivering lines.
- After a fatal error the stream reconnects unless the reason is `NotFound`, `Forbidden`,
  `BadRequest`, or `Invalid`. That is the stream's own decision, not `status.retryable`, so
  an unclassified drop still reconnects. A failure without `reconnect` shows its reason and
  turns auto-refresh off.
- Backoff resets on a snapshot, not on an open socket.

## Reading

- History is read in rounds, so a tab downloads about one buffer, not one per container
  (`containerlogsstream/history.go`). No history read goes back past the oldest line a full
  client buffer keeps.
- A follow request without response headers after 20 s is an issue and retries. A quiet
  established stream never times out.
- A line over 256 KiB is cut with a marker. A line cut by a broken connection is not
  delivered, and the resumed stream reads it whole.
- A pod informer follows new pods, debug containers, and restarts. Its first list is the
  authority: a resolved pod it never reports was already deleted.
- **Permissions.** Finding the pods needs what the table lists. Live logs also need `list`
  and `watch` on pods, and without them the stream fails and names the verb. A CronJob's
  live logs also need `get` on jobs; without it, pods of new Jobs are skipped with only a
  debug log. Previous logs exist only for a single pod and need no `watch`, so they can load
  when live logs cannot. Loading and failure states show below the controls, so Previous
  Logs stays usable.

  | To find the pods of | Need |
  | --- | --- |
  | Pod | `get` pod |
  | Deployment, ReplicaSet, DaemonSet, StatefulSet | `get` workload, `list` pods |
  | Job | `list` pods |
  | CronJob | `list` jobs and pods |

- A CronJob log scope names the schedule and does not require a CronJob
  read. Job labels narrow the Pod list. Both the initial lookup and the
  watch check each Pod's controller reference against the Job UID.
- The previous-logs fetch limits each container to 20 s, not the whole fetch, so a slow
  first batch cannot fail the rest. It sets `error` only when nothing could be read.

## Ownership

| Concern | Owner |
| --- | --- |
| Resolution, selection, line reading, ordering, resume, issues | `backend/internal/containerlogs` |
| Live stream | `backend/refresh/containerlogsstream` |
| Previous-logs fetch | `backend/resources/pods/logs.go` |
| Protocol and buffer | `containerLogsStream*.ts` in `frontend/src/core/refresh/streaming` |
| Viewer and controls | `ObjectPanel/Logs` |

Target limits start at backend defaults and are pushed from settings
([app-preferences.md](../../architecture/app-preferences.md#loading-and-runtime-effects)):

- Per scope: `backend.ContainerLogsSelectionPolicy`, shared by direct reads and streams and
  owned by neither. There is no package-global limit.
- Global: one process-wide limiter owned by `backend.RefreshCoordinator`. Its mutex is a
  leaf: code under it never reads preferences or takes a refresh or subsystem lock.

Open streams follow a change of either limit at once. A stream keeps a reference to its
limit, never a copied number: the services of an open cluster outlive the change.

## Validation

Cover pod, workload, missing container, previous logs, failure and permission states, and
stream cleanup. Try the live stream by hand after a transport change.
