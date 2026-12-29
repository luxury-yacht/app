# Playwright In The Codex CLI

For when Codex CLI needs a browser to look at Storybook and seems to have none.

1. Check the active tool list for `mcp__playwright__browser_navigate`, then run
   `codex mcp list`. The global server is named `playwright`; use the executable path that
   command reports, not an assumed user-specific directory.
2. Do not infer standalone Playwright availability from the Browser plugin, `agent.browsers`,
   or `node_repl`; those use separate discovery.
3. If the server is enabled but its tools are absent in a running session, restart Codex CLI
   once to load them; do not reinstall packages.

Repair a machine-wide installation only when the Playwright server registration is missing or
its command path no longer exists. Get authorization first, unless the user already asked for
the repair. Use stable `playwright` and `@playwright/mcp` versions compatible with the installed
Codex CLI, then register the absolute command with `codex mcp add playwright -- ...`.
