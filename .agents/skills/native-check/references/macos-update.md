# Testing A Real Update On macOS

This installs a published release over a scratch build that claims a lower version. Unit tests
cannot catch a hang in this path. [Application updates](../../../../docs/workflows/application-updates.md)
owns the contract.

The relaunched app uses the real `HOME` and settings, so an isolated `HOME` does not work here.
Get the user's approval before starting.

1. Back up `~/Library/Application Support/luxury-yacht/`, and set `kubeconfig.selected` to `[]`
   so the app reaches no cluster.
2. Copy the tree to scratch without `.git`, `/bin`, `/.env`, `/.task`, and `/frontend/dist`.
   Lower `info.version` in the copy only. Without `.env` the build sends nothing to Sentry.
3. Build with `MISE_TRUSTED_CONFIG_PATHS=<copy>` and
   `wails3 task darwin:package EXTRA_TAGS=mcp`.
4. Put the bundle directly in `~/Applications`. Anywhere but there or `/Applications`, the app
   offers no update (`isInstalledMacBundle`).
5. Launch it with `open -n --env WAILS_MCP_TOKEN=<token> --env WAILS_MCP_HIDE_CURSOR=1 <app>`,
   then press the update chip, **Download Update**, and **Restart & Apply**.
6. The relaunched app is the real release, with Sentry on and no MCP server. Prove the update
   from the bundle's version, `spctl -a -vv`, `application-update.json` reset to its schema
   version alone, and the staging folder gone.
7. Quit it, remove it, run `lsregister -u` on it, and restore the settings by checksum.

This does not cover an update payload built from the new code, live clusters or panel windows
during shutdown, Windows, or Linux. Those need a real pair of releases, such as two betas.
