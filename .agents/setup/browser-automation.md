# Browser Automation

Which parts of the Luxury Yacht UI a browser can show, and how to drive one. It applies to
every agent that inspects rendered UI.

## What a Browser Can Reach

| To see | Use |
| --- | --- |
| How a component looks and responds | Storybook: `mise exec -- npm run storybook --prefix frontend`, port 6006 |
| A view with backend data, or native behavior | The app's own window, with the [native-check skill](../skills/native-check/SKILL.md) |

- Stories use fixture data instead of backend responses. A story is a browser preview, not
  native-app evidence.
- `mise exec -- wails3 dev` runs the app in a native window. Its webview loads the app through
  Wails' in-process `wails://` scheme, and the backend's `/api/v2` routes, binding calls, and
  named streams are served inside the app process. The app opens no TCP listener for them.
- The URL `wails3 dev` prints is the Vite server (`http://127.0.0.1:9245` unless
  `WAILS_VITE_PORT` is set). It serves frontend assets only, and Vite proxies nothing back. In a
  browser there, `GET /api/v2/...` and stream polls return Vite's `index.html`, and binding
  calls return `404`. Never use a browser on that URL as evidence for an app view, or report it
  as a rendered app check.

## Browser Pages

These rules apply to pages a browser can fully render, such as Storybook.

- Use whichever browser tool the runtime provides, such as the Claude desktop
  app's browser pane or a registered Playwright MCP server.
- Use snapshots and DOM inspection for structure and interaction; use
  screenshots for layout and visual checks.
- Before reporting browser control unavailable, inspect the runtime's active
  tools and registered MCP servers, and say what you checked.

## Codex CLI

1. Check the active tool list for `mcp__playwright__browser_navigate`, then run
   `codex mcp list`. The global server is named `playwright`; use the
   executable path that command reports, not an assumed user-specific
   directory.
2. Do not infer standalone Playwright availability from the Browser plugin,
   `agent.browsers`, or `node_repl`; those use separate discovery.
3. If the server is enabled but its tools are absent in a running session,
   restart Codex CLI once to load them; do not reinstall packages.

## Repair

Repair a machine-wide installation only when the Playwright server registration
is missing or its command path no longer exists, and obtain authorization first
unless the user already requested the repair. For Codex CLI, use stable
`playwright` and `@playwright/mcp` versions compatible with the installed Codex
CLI, then register the absolute command with `codex mcp add playwright -- ...`.
