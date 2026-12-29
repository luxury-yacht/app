# The App's MCP Server

Wails compiles an MCP server into the app when the `mcp` build tag is set. It drives the real
WKWebView window. Builds without the tag do not contain it. The app's log reports
`MCP server started` with `url=http://127.0.0.1:9099/mcp`.

The [scripts](../SKILL.md#scripts) need no client setup. Any other client works too: it is MCP
over streamable HTTP, with the token as a bearer `Authorization` header.

## Tools

- `dom_query`: element text, classes, bounds, and visibility by CSS selector.
- `mouse_click`, `keyboard_type`, `keyboard_press`: synthetic DOM events dispatched in the page
  (`isTrusted` is false), not OS input.
- `screenshot_dom`: a structural outline, not pixels. For pixels see
  [rendering](rendering.md#a-screenshot-of-the-window).
- `emit_event`: runs a menu command by name, such as `open-settings`, `open-workspace`,
  `menu:copy`, or `zoom-in`. A workspace command opens its UI in every app window.
- `js_eval`, `windows_list`, `window_control`.

## Calling a bound method

`call_bound_method` imports a second copy of the Wails runtime into the page, and that copy
takes over the page's event dispatch. The window then stops reacting to backend events: menu
commands, workspace capture, and the quit preflight. In a window you still need, use `js_eval`
and keep the page's handlers:

```js
const saved = { ...window._wails };
const runtime = await import('/wails/runtime.js');
Object.assign(window._wails, saved);
return await runtime.Call.ByName('<package>.DesktopService.<Method>', ...args);
```

## With `wails3 dev`

This runs with the user's own `HOME`, so it reconnects their saved clusters. Ask first, and use
the [scratch build](../SKILL.md#steps) for everything else. It is for iterating with hot reload:

```sh
EXTRA_TAGS=mcp WAILS_MCP_TOKEN=$(cat <dir>/token) mise exec -- wails3 dev
```

- When done, confirm that `wails3 dev` and Vite have exited.
- `bin/luxury-yacht` and `bin/Luxury Yacht.dev.app` keep the `mcp` tag until the next build, so
  do not launch them directly.

## The URL `wails3 dev` prints

It is the Vite server (`http://127.0.0.1:9245` unless `WAILS_VITE_PORT` is set), which serves
frontend assets only and proxies nothing back. In a browser there, `GET /api/v2/...` and stream
polls return Vite's `index.html`, and binding calls return `404`.

The app itself loads through Wails' in-process `wails://` scheme. The backend's `/api/v2`
routes, binding calls, and named streams are served inside the app process, and the app opens
no TCP listener for them.
