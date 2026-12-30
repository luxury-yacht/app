# Data Freshness Contract

The single contract for when cluster data appears, refreshes, and causes
Kubernetes API work. Mechanics and transport:
[refresh-system.md](refresh-system.md). Store and governor:
[data-layer.md](data-layer.md).

## User-visible contract

1. **Paint retained data immediately.** Selecting a tab or view shows its retained
   snapshot in the same render. Never clear it or show a loading screen first.
2. **Reconcile immediately after activation.** A newly leased scope starts one
   non-manual read. While a cooled backend restarts, its saved rows still serve. What it
   cannot serve yet, such as the catalog, answers `ClusterNotReady`: warm-up, so it is
   not reported as an error and gets no retry delay, which would drop the change that
   says the cluster is back.
3. **Keep background work passive.** Only leases create demand. An open inactive
   cluster keeps its snapshots and its `namespaces` lease; nothing else reads it just
   because its tab is open.
4. **Push represents change.** A healthy stream rings only when a declared source
   changes. The snapshot or query path owns the rows.
5. **Polling is recovery.** Every leased scope polls, except container logs, which have no
   snapshot, and skips the read while its stream is healthy. `cluster-overview` and `object-details` always read, because
   their producers can stay silent (`pollingContinuesWhileStreaming`). Polls stop
   while auto-refresh is off or the window is hidden.
6. **Manual means the user asked.** Only buttons and commands use manual jobs, show
   manual errors, and drive the refreshing indicator.

## Request intents

| Intent | Meaning | Runs while auto-refresh is paused? |
| --- | --- | --- |
| `startup` | First passive acquisition of a scope | No |
| `foreground` | A retained scope became visible | Yes |
| `background` | Poll or fallback upkeep | No |
| `stream-signal` | A declared source clock changed | No; stays pending until reads are allowed |
| `user` | Explicit user action | Yes |

- Foreground is not manual. Activation reads come from the lease, never from
  navigation. `NamespaceContext` is the exception: every open cluster keeps its
  `namespaces` lease, so a cluster switch asks for the foreground read itself.
- A doorbell refetch must use `stream-signal`. The gate that skips reads while the
  stream is healthy silently swallows a `background` one.
- `refreshCluster` reads one cluster's leased scopes and accepts only `user`.

## Retention and leases

- Retained data is keyed by one `clusterId` and scope. Lifecycle and readiness may
  gate work but never remove that key or hide its rows. Closing the cluster, a view or
  kubeconfig reset, and a typed permission denial do clear it. A namespace-scope or
  permission change also clears `namespaces`.
- Disabling or switching a scope keeps its last data (`preserveState: true`).
- A view across clusters holds one lease per cluster and touches only the leases
  that change.
- A lease declares `query` or `snapshot` demand over one shared stream. Query
  demand never fetches the domain's snapshot payload. While the stream is down, or
  on manual refresh, the mounted consumer rereads its own page.
- Query demand subscribes before its first read, and the acknowledgement causes one
  more. That closes the race between them. A change signalled during a read is read
  once it settles.
- An open background workspace is not demand for producers that only feed visible
  data.
- **Cost report:** the Cost views and the Overview card share one store and its
  reuse window. Overview reads it only once the cluster serves. Retries run only
  while a view shows it. The active cluster's report keeps a `nodes` query lease, so
  a later visit knows what changed, and recalculates at most once a minute. While its
  inputs are unchanged, a loaded report costs at most one node LIST per 15 minutes, even
  without a price provider. A failed or unavailable report is read on each visit.

## Signals and source clocks

The domain contract declares which clocks can change a payload: `object`, `metric`,
`event`, `catalog`, and `attention`.

- Key a refetch only on declared `signalVersions`, never on `sourceVersion`, which
  the response rewrites. Versions are opaque equality tokens, not an order.
- A source advances only the payload it owns. Stream messages never carry rows.
- **Invalidate, then deliver.** `Ring` clears the domain's cache first, even with no
  subscriber. Otherwise the read it triggers can return the old page, and no later
  signal comes.
- **Only the store that changed rings,** after its mutation. A domain that joins
  another store at serve rings from that store's sink, which runs under that store's
  write lock, so a read after the ring waits for the commit. `resourcestream` rings
  nothing itself. `Ring` takes only leaf locks and never calls back into a store.
- Ring every scope the row was in before and after the change, for its domain and
  each derived one, so the window it left refreshes too.
- Only real changes ring. A row delivered again with the same `resourceVersion`
  applies silently. A relist rings each affected scope once, after its commit, and
  never delays another source's rings.
- A signal during a read latches exactly one trailing read, and a resync during a
  resync or its cooldown latches one trailing resync. Never drop them: a Helm
  upgrade rings several times within milliseconds, and only the last carries the
  final status.
- Producers schedule timers through `Bell.AfterFunc`. `Manager.Stop` is a barrier:
  nothing rings or invalidates after it returns.
- A reconnect may keep retained data without fetching only when the server replays
  from the client's token. A RESET means continuity is unproven and causes one read.
- A healthy transport does not prove that every collection supplies changes. Prove
  it with the real state owners.

## Metrics

Payload and presentation: [resource-metrics.md](resource-metrics.md).

- The poller owns the cadence and runs only for clusters with an active metric
  consumer. Client timers may mark data stale but never fetch.
- A sample rings every metric doorbell. A failed attempt rings only
  `namespace-metrics`, which owns the utilization error state.
- The active cluster leases `namespace-metrics`; inactive tabs do not. Global
  Namespaces leases it for each cluster it shows.

## Errors and readiness

- Retained data stays visible through a refresh or a passing failure, with the
  error attached. Never replace it with an empty payload.
- Retries are per scope and back off, so one scope's failures never delay another.
  A read its owner cancels records nothing.
- Activation stops the cluster's streams and reads before the backend replaces
  producers. Afterwards leased reads replay with their original intent; only
  `background` reads are dropped. The backend then returns its current state even without a transition,
  so a missed event cannot leave the tab stuck.
- A typed permission denial is settled until a manual refresh, a namespace-scope or
  permission change, or an auth recovery for that cluster.
- A failure notifies once per scope until it clears. Reselecting the scope does not
  notify again.

## Change checklist

### Required evidence for resource-source changes

Adding a table, or changing its source, watch, cache, or signal wiring, needs
freshness evidence even when the table looks the same:

- Trace a Kubernetes change through the real state owner, cache invalidation,
  signal, and table adapter, using production registrations. A test that connects
  its own source cannot prove production wiring.
- With the view open, a healthy stream, and a collection below any watch-promotion
  threshold, exercise create, update, and completed deletion. Rows and counts must
  change before a periodic resync, without manual refresh or navigation. Changes
  made outside the app must arrive the same way.
- Tell a requested deletion from a completed one. Exercise startup and reconnect
  races and scope isolation. Retained or unauthorized data never becomes absence.
- Show that the test fails with the connection removed.

Record which seams tests cover and which need the native app.

### Seam checks

Test at the producer/consumer seam, not per side. Commonly missed: an inactive scope
creating demand; a successful replay adding a read; a stream replacement touching
other clusters; activation queueing passive work; every open cluster unavailable at
once; and Cold preparation under sustained memory pressure.
