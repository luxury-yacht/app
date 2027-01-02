# Agent Router

Use the [ownership map](../docs/architecture/ownership.md) to locate the shared
path. Use this index when a task is broad, ambiguous, or crosses workflows.
Apply `AGENTS.md` guidance already in context; load a scoped file once when
entering that scope if its instructions are missing. Open one matching skill
first, then only the docs or reference sections selected by the changed contract.
Expand the reading set when tracing producers and consumers reveals another
affected boundary. A link is a route, not a requirement to load its whole subtree.

## Route by task

| Task | Skill | Primary code |
| --- | --- | --- |
| Structural audit | [app-review](skills/app-review/SKILL.md) | Inventory affected systems before choosing paths |
| Scan one layer for problems, or simplify code | [improve](skills/improve/SKILL.md) | `backend` or `frontend/src` |
| Types that allow invalid states | [make-impossible-states-impossible](skills/make-impossible-states-impossible/SKILL.md) | One module, package, or type at a time |
| Branch direction, regressions, readiness or PR summary | [branch-review](skills/branch-review/SKILL.md) | Read-only comparison with the base across affected workflows |
| Add a Kubernetes kind | [add-resource](skills/add-resource/SKILL.md) | [Resource and relationship owners](../docs/architecture/ownership.md#add-a-resource-or-relationship) |
| Refresh, live queries, snapshots, streams, diagnostics | [refresh-subsystem](skills/refresh-subsystem/SKILL.md) | [Query and source ownership](../docs/architecture/ownership.md#add-a-live-data-source) |
| Cluster sessions, auth, kubeconfigs, workspace membership | [cluster-auth-lifecycle](skills/cluster-auth-lifecycle/SKILL.md) | [Session ownership](../docs/architecture/ownership.md#where-state-lives), [membership](../docs/architecture/ownership.md#change-workspace-behavior) |
| Catalog, Browse, views, tables, columns | [browse-tables](skills/browse-tables/SKILL.md) | `backend/objectcatalog`, [table and column owners](../docs/architecture/ownership.md#add-a-table-or-column) |
| Shared identity, status, facts, links | [shared-resource-model](skills/shared-resource-model/SKILL.md) | `backend/resourcemodel`, per-kind models, frontend render utilities |
| Object actions, permissions, RBAC | [permissions-capabilities](skills/permissions-capabilities/SKILL.md) | [Shared actions](../docs/architecture/ownership.md#add-an-object-action), [evaluators](../docs/architecture/ownership.md#add-a-permission-requirement) |
| Object details, YAML, panels | [object-panel](skills/object-panel/SKILL.md) | object-panel modules, YAML and detail backends |
| Logs, shell, debug, file copy, port-forward, drain | [operations-workflows](skills/operations-workflows/SKILL.md) | operation/session backends and workflow UI |
| Object graph/map | [object-map](skills/object-map/SKILL.md) | object-map snapshot, model, renderer, panel support |
| Settings, workspace routes and panels, shortcuts, modals | [app-shell](skills/app-shell/SKILL.md) | [Preferences](../docs/architecture/ownership.md#add-a-persistent-setting), [workspace](../docs/architecture/ownership.md#change-workspace-behavior), `frontend/src/ui` |
| Check a change in the running app | [native-check](skills/native-check/SKILL.md) | scratch build, temporary Kind cluster, Wails MCP server |
| Write or look at a Storybook story, or show design options | [new-story](skills/new-story/SKILL.md) | component and its real providers/hooks |
| Release notes | [draft-release-notes](skills/draft-release-notes/SKILL.md) | pull requests, the diff, and [pending.md](../docs/release/pending.md) |

## Find an owning doc

[docs/README.md](../docs/README.md) is the index of architecture, frontend, and
workflow contracts.

Shared data/UI boundaries (snapshot vs `backend/resources`, `dataAccess`,
`statusPresentation`, `ResourceLink.ref`, resource metrics, live age) are
owned by `backend/AGENTS.md` and `frontend/AGENTS.md`; root `AGENTS.md`
contracts apply everywhere and are not repeated in skills.
