# Agent Router

Use this index only when a task is broad, ambiguous, or crosses workflows.
Apply `AGENTS.md` guidance already in context; load a scoped file once when
entering that scope if its instructions are missing. Open one matching skill
first, then only the docs or reference sections selected by the changed contract.
Expand the reading set when tracing producers and consumers reveals another
affected boundary. A link is a route, not a requirement to load its whole subtree.

## Route by task

| Task | Skill or contract | Primary code |
| --- | --- | --- |
| Structural audit | `.agents/skills/app-review/SKILL.md` | Inventory affected systems before choosing paths |
| Branch readiness or PR summary | `.agents/skills/branch-review/SKILL.md` | Read-only git diff plus changed contract paths |
| Add a Kubernetes kind | `.agents/skills/add-resource/SKILL.md` | `backend/kind`, `backend/resources`, required consumers |
| Refresh, snapshot, stream, diagnostics | `.agents/skills/refresh-subsystem/SKILL.md` | `backend/refresh`, `frontend/src/core/refresh` |
| Cluster/auth/kubeconfig lifecycle | `.agents/skills/cluster-auth-lifecycle/SKILL.md` | backend client/auth setup, frontend cluster state |
| Catalog, Browse, views, tables | `.agents/skills/browse-tables/SKILL.md` | `backend/objectcatalog`, snapshot builders, browse/cluster/namespace modules |
| Shared identity, status, facts, links | `.agents/skills/shared-resource-model/SKILL.md` | `backend/resourcemodel`, per-kind models, frontend render utilities |
| Permissions, RBAC, action availability | `.agents/skills/permissions-capabilities/SKILL.md` | capability/permission services and action consumers |
| Object details, YAML, actions, panels | `.agents/skills/object-panel/SKILL.md` | object-panel modules, YAML/action/detail backends |
| Logs, shell, debug, port-forward, drain | `.agents/skills/operations-workflows/SKILL.md` | operation/session backends and workflow UI |
| Object graph/map | `.agents/skills/object-map/SKILL.md` | object-map snapshot, model, renderer, panel support |
| Settings, navigation, shortcuts, modals | `.agents/skills/app-shell/SKILL.md` | settings backend, app-state access, `frontend/src/ui` |
| Check a change in the running app | `.agents/skills/native-check/SKILL.md` | scratch build, temporary Kind cluster, Wails MCP server |
| New Storybook story | `.agents/skills/new-story/SKILL.md` | component and its real providers/hooks |
| Release notes | `.agents/skills/draft-release-notes/SKILL.md` | git log and `docs/release/pending.md` |

## Find an owning doc

[docs/README.md](../docs/README.md) is the index of architecture, frontend, and
workflow contracts.

Shared data/UI boundaries (snapshot vs `backend/resources`, `dataAccess`,
`statusPresentation`, `ResourceLink.ref`, resource metrics, live age) are
owned by `backend/AGENTS.md` and `frontend/AGENTS.md`; root `AGENTS.md`
contracts apply everywhere and are not repeated in skills.
