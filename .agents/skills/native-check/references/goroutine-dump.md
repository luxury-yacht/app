# Diagnosing A Frozen Backend

The app can write every goroutine's stack to a file without stopping. Use it when the backend
is stuck: past freezes were lock-ordering bugs that the logs could not explain. The app's own
log is in memory, not on stderr, so a SIGQUIT dump is easily lost.

Capture first, then form a theory: a freeze that looked like ingest readiness showed synced
stores in its dump. Signs of one:

- A cluster never leaves "loading", the namespace list never paints or stays dimmed, table
  views hang, or the catalog stays degraded and never recovers.
- The app log has `initial catalog sync failed … is not synced`, with no later
  `catalog reactive updates enabled`, no resync activity, and a kind that never logs
  `Caches populated`.

## Capture

It works on macOS and Linux, not on Windows. It must be on from launch, so turn it on before you
try to reproduce the freeze.

1. Follow the [steps](../SKILL.md#steps) for a scratch build and cluster, and add
   `ENABLE_GOROUTINE_DUMP=true` to the launch environment. If the freeze needs a cluster you
   did not create, ask first. The user can also run it on their own clusters with
   `ENABLE_GOROUTINE_DUMP=true mise exec -- wails3 dev`.
2. **Right after launch, find the arming line in the app log**, while the window still answers:
   `goroutine dump armed: pid <N> — kill -USR1 <N> writes all goroutine stacks to <dir>`.
   Without that line the signal does nothing. To read the log, send
   [`emit_event`](mcp-server.md#tools) with `toggle-app-logs-panel`, then look for the line in
   the page's text.
3. While the app is frozen, run that exact `kill -USR1 <N>`. **Never signal by name or pattern**
   (`pkill`): the signal ends most programs that do not handle it, and `pkill -f luxury` also
   matches every tool running from this repository.
4. Read `goroutines-<timestamp>.txt` in the folder the arming line named. On macOS that is
   `Library/Caches/luxury-yacht/diagnostics/` under the app's `HOME`. The app keeps running, so
   dump as often as you need, and copy the files out before you remove the scratch folder.
   A frozen app may not close when asked. Then end it with `kill <N>`.

The dump takes no application locks, so it works when the app's own locks are stuck.

## Read The Dump

Among goroutines in `sync.Mutex.Lock` or `sync.RWMutex` states, pair each lock's holder with
those waiting for it. A deadlock reads as two goroutines that each wait for the lock the other
holds, with every other blocked goroutine queued behind them. Check the holders against the
[lock rules](../../../../docs/architecture/data-layer.md#ingestion); breaking one is a bug.

The handler is `backend/application_lifecycle_diagnostic_dump.go`.
