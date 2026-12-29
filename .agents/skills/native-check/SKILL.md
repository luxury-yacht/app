---
name: native-check
description: Check a Luxury Yacht change in the real running app on a temporary Kind cluster, driven through the Wails MCP server; also covers proving pixels, WebKit-only behavior, Linux runs, in-app update tests, and diagnosing a frozen or deadlocked app
---

# Native Check

Run after any fix or feature that changes behavior, unless it is very minor or the user says
not to. A temporary Kind cluster and an isolated copy of the app need no approval, so do the
check as part of the task instead of offering it.

The app's data, bindings, and streams exist only inside its native window. A browser on the URL
`wails3 dev` prints gets [none of them](references/mcp-server.md#the-url-wails3-dev-prints), so
never use one as evidence for an app view or report it as a rendered app check. Build the app
with the `mcp` tag instead, which adds a server that drives the real window.

- **Ask before the app may reach any cluster you did not create.** Started with the user's
  `HOME`, it reconnects the clusters saved as selected and stays connected while you work.
- **Object actions and bound-method calls are cluster writes:** delete, scale, restart, drain,
  edit, shell. Outside a temporary Kind cluster you created, get the user's approval first.
- **Drive the app only through its MCP server,** never through screen control. The server cannot
  exercise native menus, native drag, window placement, or OS focus. Ask the user to try that
  step, or record it as blocked under the
  [completion evidence gate](../../../docs/workflows/completion.md).
- Before proposing a manual step to anyone, trace it in the UI code: the control exists, it
  can be reached, and the state it needs can occur. A connecting cluster has no rows to open.

| Need | Read |
| --- | --- |
| The server's tools, bound methods, or `wails3 dev` | [mcp-server](references/mcp-server.md) |
| Pixels, focus, scrolling, or CSS moves | [rendering](references/rendering.md) |
| The app on Linux | [linux](references/linux.md) |
| A real in-app update on macOS | [macos-update](references/macos-update.md) |
| Views stuck loading, or a suspected deadlock | [goroutine-dump](references/goroutine-dump.md) |

## Steps

1. **Look for a running copy:** `pgrep -il 'luxury|ly-native'` (by name; `-f` also matches this
   repository's path). A second launch hands off to it through
   the single-instance lock, raises its window, and exits 0. Ask the user to quit theirs.
2. **Record what must not change:** names in `~/.kube`, the app's settings folder,
   `docker images -a`, and `~/Library/{WebKit,Caches}`.
3. **Set up** a scratch folder with `home/` and a fresh random `token`. Without a token any local
   process can call the server, `js_eval` included. Then create the cluster, which gives the app
   the only kubeconfig it can find, and build in parallel. A check that needs no cluster can
   skip `kind create`:

   ```sh
   openssl rand -hex 24 > <dir>/token
   kind create cluster --name <name> --kubeconfig <dir>/home/.kube/config
   mise exec -- wails3 task darwin:build DEV=true EXTRA_TAGS=mcp OUTPUT=<dir>/bin/ly-native-check
   ```

   Without `OUTPUT` the build replaces the app in `bin/` with one that has the server in it.

4. **Launch the binary as its own background task** with `HOME=<dir>/home`, `KUBECONFIG`
   unset, `WAILS_MCP_TOKEN`, `WAILS_MCP_HIDE_CURSOR=1` (the server's cursor is drawn in the
   page and shows in screenshots), and the argument `-NSAppSleepDisabled YES`. A process
   started from a subshell dies with it.
5. **Drive it** with the scripts below: Open Cluster, then Enter on the context.
6. **Clean up:** quit with `window_control` `close`, run `kind delete cluster --name <name>
   --kubeconfig <file>`, and remove the scratch folder and the WebKit cache the scratch app
   left in `~/Library`. Compare with step 2.

## Scripts

```sh
export LY_CHECK_DIR=<dir>
scripts=.agents/skills/native-check/scripts
mise exec -- node $scripts/mcp.mjs                  # list the tools
mise exec -- node $scripts/mcp.mjs window_control '{"action":"close","window":"workspace-1"}'
mise exec -- node $scripts/ui.mjs workspace-1 <<'EOF'
await go("Nodes");
return rows();
EOF
```

Pass scripts in a quoted heredoc: zsh's `echo` turns `\n` into a line break.

[ui.mjs](scripts/ui.mjs) runs JavaScript from stdin in one window, after
[helpers.js](scripts/helpers.js): `views`, `go`, `rows`, `rowOf`, `openRow`, `panelTab`,
`panelText`, `button`, `press`, `key`, `type`, `until`, `editor`, `replaceInEditor`. Fix a
helper there when the UI changes. Never store a token or kubeconfig beside them.

## Before trusting what you see

- **Prove the binary has the change.** Its build time must be later than the edits. A stale
  build looks exactly like a bug that is not fixed.
- **Name the window** in every `js_eval` (`workspace-1`, `panel-N`). Otherwise it goes to
  whichever window has focus.
- **Check `document.hidden` first.** With the screen locked, windows are hidden, polls pause by
  design, page timers slow to 1 s, and calls time out.
- **The MCP cannot prove focus.** Its input never moves focus as a real press does. Use the
  [WebKit probe](references/rendering.md#webkit-probe).
- **Wait about 45 s between kubeconfig edits.** Quick ones trip the reconnect limit
  (`KubeconfigChangeInterval`), and a restored file then looks ignored.
- An older release drops settings it does not know when it saves. If settings that exist only
  on this branch vanish, check whether an installed release also ran.

## Driving traps

- Give a press its `pointerdown` (`press` does). Without one the command palette swallows
  later clicks.
- Send Escape to `document.activeElement`. Sent to `document` it skips an open menu and closes
  the panel.
- Open a row menu with a `contextmenu` event on a `.grid-cell`; items are `[role=menuitem]`.
- Edit YAML through the editor's view (`replaceInEditor`). An unsaved draft blocks quitting,
  and a second SIGTERM is ignored: cancel the edit first.
- Type in a shell with a `paste` event on the terminal's textarea. Before scrolling a log,
  dispatch a `wheel` event, or follow mode jumps back to the end.
- Run menu commands with [`emit_event`](references/mcp-server.md#tools).

## Cluster traps

- Name `--kubeconfig` and the context in every `kubectl` and `helm` command. The user's default
  kubeconfig may point at production.
- `kubectl --kubeconfig <file>` still writes its cache to `~/.kube/cache`. Pass `--cache-dir`.
- `kind delete cluster` without `--kubeconfig` locks and edits `~/.kube/config`.
- `docker pause` on the control-plane container gives a hanging cluster, and `docker stop` an
  unreachable one.
- `mise exec -C <repo> -- go run .` runs the app itself, with the user's real settings. Run
  scratch Go modules from their own folder.

## Timing

Record a fixed CPU loop beside every number, and time with a `MessageChannel` loop, not
`setTimeout`. To compare old and new frontend code in one binary, serve the old build and set
`FRONTEND_DEVSERVER_URL`.
