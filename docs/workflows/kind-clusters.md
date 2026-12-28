# Local Kind clusters

The [Kind scripts](../../test/kind/clusters.sh) require Bash 3.2 or newer, Kind,
kubectl, and a running container runtime; workload installation also requires
Helm and network access to chart repositories and container registries. Run
from the repository root:

```sh
mise exec -- ./test/kind/clusters.sh start
mise exec -- ./test/kind/workloads.sh install all
mise exec -- ./test/kind/workloads.sh install dev --stress-ng
mise exec -- ./test/kind/workloads.sh uninstall all
mise exec -- ./test/kind/clusters.sh stop
```

- `workloads.sh` takes `dev`, `stg`, `prod`, or `all`.
- `--best-practices` installs samples in `best-practices` and
  `best-practices-privileged`: one object per finding, and in the second a privileged
  DaemonSet that must show no Security finding.
- `--service-account-permissions` installs the service account
  `sa-permissions/permissions-demo`, bound directly, from another namespace, through a
  group, and to a Role that does not exist.
- The namespaces and cluster RBAC of those two samples are labelled
  (`luxury-yacht.io/fixture`). Install refuses an unlabelled one, and `uninstall` leaves it
  alone. `uninstall` deletes every other sample namespace by name, whoever created it.
- `--stress-ng` is opt-in: two pods, each at 50% of one CPU and 1 GiB of memory. `uninstall`
  always removes it.
- Controller flags add controllers alongside the environment's sample
  workloads. They combine with each other and `--stress-ng`, in any order after
  the environment argument:

```sh
mise exec -- ./test/kind/workloads.sh install dev --argocd --external-secrets-operator --cert-manager --flux
```

| Flag | Helm chart | Release and namespace |
| --- | --- | --- |
| `--argocd` | `argo/argo-cd` | `argocd` |
| `--external-secrets-operator` | `external-secrets/external-secrets` | `external-secrets` |
| `--cert-manager` | `jetstack/cert-manager` | `cert-manager` |
| `--flux` | none: Flux's release `install.yaml` | `flux-system` |

- Charts use Helm's latest stable version and default values, with CRDs. Configure
  Git repositories, SecretStores, and Issuers separately after installation.
- `--flux` applies the latest Flux release's `install.yaml` with kubectl
  ([Flux's dev install](https://fluxcd.io/flux/installation/#dev-install); no
  `flux` CLI needed), then adds samples in `flux-system` that deploy podinfo into
  `flux-demo`, including one that never becomes ready and one that is suspended.
- Repeated installs upgrade the selected releases; installing without a
  controller's flag leaves its existing release alone.
- `uninstall` removes the controllers' releases before their namespaces, and aborts if a
  release cannot be removed. Flux's deployers and sources go first, while its controllers
  can still clear their finalizers. Remove controller resources you created yourself (Flux
  alerts, image automation, Argo CD applications) before uninstalling, or use
  `clusters.sh stop` to discard the whole cluster. Some CRDs can remain.

## Kubeconfig ownership and recovery

- `clusters.sh` owns `~/.kube/dev-stg-clusters` and `~/.kube/prod-clusters`,
  with contexts `dev-cluster`, `stg-cluster`, and `prod-cluster`. Do not store
  unrelated contexts in those files. Personal kubeconfigs and other files in
  `~/.kube` stay in place through startup and shutdown.
- Every cluster operation uses an explicit kubeconfig; workload operations also
  select an explicit context.
- Startup reconciles existing clusters, refreshes their kubeconfigs, and
  reapplies metrics-server setup; rerun `start` after a partial failure. A
  failed cluster listing must abort before cleanup or creation.
- Shutdown removes only the named test kubeconfigs, after cluster deletion
  succeeds; repeating it is supported.
- Older script versions moved personal kubeconfigs to
  `~/.kube.luxury-yacht-test`; the scripts now leave that backup untouched and
  never merge or discard it. If it exists, inspect and restore needed files
  manually, preserving any newer files in `~/.kube`.

## Restricted access

```sh
mise exec -- ./test/kind/restricted.sh start
mise exec -- ./test/kind/restricted.sh stop
```

[restricted.sh](../../test/kind/restricted.sh) owns the
`restricted-cluster-admin` and `restricted-cluster` kubeconfigs in `~/.kube`.
The restricted identity receives namespace-scoped edit access in `kube-system`
and current `test-*` namespaces; rerun `start` after adding a namespace.
Namespace discovery must succeed before role bindings are applied or restricted
credentials are rewritten; discovery errors must not report successful setup.

## Validation

```sh
GOCACHE=/tmp/luxury-yacht-go-build mise exec -- go test ./test/kind -count=1
mise exec -- shellcheck -x -P test/kind test/kind/*.sh
```

The suite is part of the repository's Go tests. It replaces Kind, kubectl, and Helm with
fixtures, so it proves the scripts' control flow, file ownership, and manifests, not that a
live cluster becomes ready.
