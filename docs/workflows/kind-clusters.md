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
- `--best-practices` installs sample workloads in `best-practices` and
  `best-practices-privileged`. The script labels those namespaces
  `luxury-yacht.io/fixture=best-practices` when it creates them. It refuses
  to install into either name without that label, and `uninstall` leaves
  unlabelled namespaces intact, including samples from earlier versions.
- `--service-account-permissions` installs the service account
  `sa-permissions/permissions-demo` for its Permissions section. It is bound
  directly, from `sa-permissions-other`, through the group
  `system:serviceaccounts:sa-permissions`, and to a Role that does not exist.
  The namespaces follow the same ownership rule with the label
  `luxury-yacht.io/fixture=sa-permissions`. The installer checks ownership of
  ClusterRole `ly-sa-permissions-node-reader` and ClusterRoleBinding
  `ly-sa-permissions-node-readers` before installing the sample. It reuses
  owned objects and creates missing ones. Uninstall requires both the sample
  name and ownership label for each object.
- Stress-ng is opt-in: append `--stress-ng` to `install`. Its CPU stressor uses
  one worker at 50% load; its memory stressor uses 1 GiB. Installing without
  the flag leaves existing stress workloads alone; `uninstall` always removes
  the stress deployment and namespace, including earlier runs' workloads.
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

- Charts use Helm's latest stable version and default values.
  [Argo CD](https://github.com/argoproj/argo-helm/tree/main/charts/argo-cd) and
  [External Secrets](https://external-secrets.io/latest/introduction/getting-started/)
  include CRDs by default; for
  [cert-manager](https://cert-manager.io/docs/installation/helm/) the script
  sets `crds.enabled=true` as its installation instructions require. Configure
  Git repositories, SecretStores, and Issuers separately after installation.
- `--flux` applies the latest Flux release's `install.yaml` with kubectl
  ([Flux's dev install](https://fluxcd.io/flux/installation/#dev-install); no
  `flux` CLI needed), waits for its CRDs and controllers, then adds samples in
  `flux-system` deploying podinfo into `flux-demo`: Git, OCI and Helm sources, a
  working Kustomization and HelmRelease, a Kustomization whose path does not
  exist (never ready), and a suspended Kustomization.
- Repeated installs upgrade the selected releases; installing without a
  controller's flag leaves its existing release alone.
- `uninstall` removes all three optional releases before deleting their
  namespaces; a release-removal error aborts cleanup. When Flux's CRDs exist, it
  first deletes every Kustomization and HelmRelease, then every Flux source,
  while Flux's controllers still clear their finalizers, then Flux itself and
  `flux-demo`. Remove other Flux objects (alerts, image automation) first. Helm's default CRD
  retention applies, so some CRDs can remain. Remove user-created controller
  resources before uninstalling controllers; use `clusters.sh stop` to discard
  the entire test cluster.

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

The entry scripts source `test/kind/common.sh` for dependency checks, scoped
kubectl calls, namespace creation, and Kind create/export/delete. Cluster
discovery stays in each entry script as a checked step before the shared
lifecycle helpers; context naming and kubeconfig cleanup stay local.

```sh
GOCACHE=/tmp/luxury-yacht-go-build mise exec -- go test ./test/kind -count=1
mise exec -- shellcheck -x -P test/kind test/kind/*.sh
```

The regression suite (part of the repository's Go test and race suites) runs
script copies with home-directory paths redirected into temporary fixtures and
Kind/kubectl/Helm replaced by subprocess fixtures. It checks shell control
flow, filesystem ownership, and command/manifest contracts; it does not prove
live cluster readiness or image availability, and Go coverage does not measure
shell statements.
