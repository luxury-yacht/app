#!/usr/bin/env bash
# Installs/uninstalls sample workloads for testing Luxury Yacht.
# Usage: ./workloads.sh install dev|stg|prod|all [options]
#        ./workloads.sh uninstall dev|stg|prod|all

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${SCRIPT_DIR}/common.sh"
require_commands helm kubectl

# Helpers to run kubectl/helm with the right kubeconfig and context
kctl() {
  local env="$1"; shift
  local kubeconfig
  kubeconfig="$(kubeconfig_for "$env")"
  kubectl_for "${kubeconfig}" "${env}-cluster" "$@"
}

hhelm() {
  local env="$1"; shift
  local kubeconfig
  kubeconfig="$(kubeconfig_for "$env")"
  helm --kubeconfig "${kubeconfig}" --kube-context "${env}-cluster" "$@"
}

# Add helm repos (idempotent)
add_helm_repos() {
  helm repo add podinfo https://stefanprodan.github.io/podinfo 2>/dev/null || true
  helm repo add bitnami https://charts.bitnami.com/bitnami 2>/dev/null || true
  if [[ "${INSTALL_ARGOCD}" == true ]]; then
    helm repo add argo https://argoproj.github.io/argo-helm --force-update
  fi
  if [[ "${INSTALL_EXTERNAL_SECRETS_OPERATOR}" == true ]]; then
    helm repo add external-secrets https://charts.external-secrets.io --force-update
  fi
  if [[ "${INSTALL_CERT_MANAGER}" == true ]]; then
    helm repo add jetstack https://charts.jetstack.io --force-update
  fi
  helm repo update
}

# --- Namespace helpers ---

create_namespaces() {
  local env="$1"
  local kubeconfig
  kubeconfig="$(kubeconfig_for "${env}")"
  for ns in podinfo redis postgres batch monitoring; do
    ensure_namespace "${kubeconfig}" "${env}-cluster" "$ns"
  done
}

delete_namespaces() {
  local env="$1"
  local ns
  for ns in podinfo redis postgres batch monitoring stress-test; do
    kctl "$env" delete namespace "$ns" --ignore-not-found
  done
  for ns in best-practices best-practices-privileged; do
    kctl "$env" delete namespace --field-selector "metadata.name=$ns" \
      --selector luxury-yacht.io/fixture=best-practices --ignore-not-found
  done
  for ns in sa-permissions sa-permissions-other; do
    kctl "$env" delete namespace --field-selector "metadata.name=$ns" \
      --selector luxury-yacht.io/fixture=sa-permissions --ignore-not-found
  done
  kctl "$env" delete clusterrolebinding --field-selector metadata.name=ly-sa-permissions-node-readers \
    --selector luxury-yacht.io/fixture=sa-permissions --ignore-not-found
  kctl "$env" delete clusterrole --field-selector metadata.name=ly-sa-permissions-node-reader \
    --selector luxury-yacht.io/fixture=sa-permissions --ignore-not-found
}

# --- Helm workloads ---

install_podinfo() {
  local env="$1"
  echo "  Installing podinfo..."
  hhelm "$env" upgrade --install podinfo podinfo/podinfo \
    --namespace podinfo \
    --set replicaCount=2 \
    --set resources.requests.cpu=100m \
    --set resources.requests.memory=256Mi \
    --set resources.limits.cpu=500m \
    --set resources.limits.memory=512Mi
}

uninstall_podinfo() {
  local env="$1"
  hhelm "$env" uninstall podinfo --namespace podinfo 2>/dev/null || true
}

install_redis() {
  local env="$1"
  echo "  Installing redis..."
  hhelm "$env" upgrade --install redis bitnami/redis \
    --namespace redis \
    --set architecture=standalone \
    --set auth.enabled=true \
    --set master.resources.requests.cpu=250m \
    --set master.resources.requests.memory=1Gi \
    --set master.resources.limits.cpu=1000m \
    --set master.resources.limits.memory=2Gi
}

uninstall_redis() {
  local env="$1"
  hhelm "$env" uninstall redis --namespace redis 2>/dev/null || true
}

install_postgresql() {
  local env="$1"
  echo "  Installing postgresql..."
  hhelm "$env" upgrade --install postgresql bitnami/postgresql \
    --namespace postgres \
    --set auth.postgresPassword=testpassword \
    --set primary.resources.requests.cpu=2000m \
    --set primary.resources.requests.memory=2Gi \
    --set primary.resources.limits.cpu=4000m \
    --set primary.resources.limits.memory=4Gi
}

uninstall_postgresql() {
  local env="$1"
  hhelm "$env" uninstall postgresql --namespace postgres 2>/dev/null || true
}

install_addons() {
  local env="$1"
  if [[ "${INSTALL_ARGOCD}" == true ]]; then
    echo "  Installing Argo CD..."
    hhelm "$env" upgrade --install argocd argo/argo-cd \
      --namespace argocd --create-namespace
  fi
  if [[ "${INSTALL_EXTERNAL_SECRETS_OPERATOR}" == true ]]; then
    echo "  Installing External Secrets Operator..."
    hhelm "$env" upgrade --install external-secrets external-secrets/external-secrets \
      --namespace external-secrets --create-namespace
  fi
  if [[ "${INSTALL_CERT_MANAGER}" == true ]]; then
    echo "  Installing cert-manager..."
    hhelm "$env" upgrade --install cert-manager jetstack/cert-manager \
      --namespace cert-manager --create-namespace \
      --set crds.enabled=true
  fi
  if [[ "${INSTALL_FLUX}" == true ]]; then
    install_flux "$env"
  fi
}

uninstall_addons() {
  local env="$1"
  local release
  uninstall_flux "$env"
  for release in argocd external-secrets cert-manager; do
    hhelm "$env" uninstall "${release}" --namespace "${release}" --ignore-not-found
    kctl "$env" delete namespace "${release}" --ignore-not-found
  done
}

# --- Flux ---

# Flux's documented dev install: its controllers and CRDs from the latest release.
FLUX_INSTALL_URL="https://github.com/fluxcd/flux2/releases/latest/download/install.yaml"

# Sample Flux objects in flux-system: podinfo from Git, OCI and Helm sources; one
# Kustomization that cannot become ready (missing path) and one suspended.
flux_samples() {
  cat <<'YAML'
apiVersion: source.toolkit.fluxcd.io/v1
kind: GitRepository
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  url: https://github.com/stefanprodan/podinfo
  ref:
    branch: master
---
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: podinfo-manifests
  namespace: flux-system
spec:
  interval: 10m
  url: oci://ghcr.io/stefanprodan/manifests/podinfo
  ref:
    tag: latest
---
apiVersion: source.toolkit.fluxcd.io/v1
kind: HelmRepository
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 1h
  url: https://stefanprodan.github.io/podinfo
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  sourceRef:
    kind: GitRepository
    name: podinfo
  path: ./kustomize
  prune: true
  targetNamespace: flux-demo
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: podinfo-missing-path
  namespace: flux-system
spec:
  interval: 10m
  sourceRef:
    kind: GitRepository
    name: podinfo
  path: ./does-not-exist
  prune: true
  targetNamespace: flux-demo
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: podinfo-suspended
  namespace: flux-system
spec:
  interval: 10m
  suspend: true
  sourceRef:
    kind: GitRepository
    name: podinfo
  path: ./kustomize
  prune: true
  targetNamespace: flux-demo
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: podinfo-helm
  namespace: flux-system
spec:
  interval: 10m
  releaseName: podinfo-helm
  targetNamespace: flux-demo
  chart:
    spec:
      chart: podinfo
      sourceRef:
        kind: HelmRepository
        name: podinfo
  values:
    replicaCount: 1
YAML
}

install_flux() {
  local env="$1"
  local kubeconfig
  kubeconfig="$(kubeconfig_for "${env}")"
  echo "  Installing Flux..."
  kctl "$env" apply -f "${FLUX_INSTALL_URL}"
  kctl "$env" wait --for=condition=Established --timeout=2m \
    crd/gitrepositories.source.toolkit.fluxcd.io \
    crd/ocirepositories.source.toolkit.fluxcd.io \
    crd/helmrepositories.source.toolkit.fluxcd.io \
    crd/kustomizations.kustomize.toolkit.fluxcd.io \
    crd/helmreleases.helm.toolkit.fluxcd.io
  kctl "$env" wait --namespace flux-system --for=condition=Available --timeout=5m deployment --all
  ensure_namespace "${kubeconfig}" "${env}-cluster" flux-demo
  flux_samples | kctl "$env" apply -f -
}

# Deletes every Flux deployer, then every source, while Flux's controllers still run
# to clear their finalizers (HelmReleases uninstall their releases, Kustomizations
# prune), then Flux itself. A cluster without Flux's CRDs skips straight to flux-demo.
uninstall_flux() {
  local env="$1"
  local installed
  installed="$(kctl "$env" get crd kustomizations.kustomize.toolkit.fluxcd.io --ignore-not-found -o name)"
  if [[ -n "${installed}" ]]; then
    kctl "$env" delete --all --all-namespaces \
      kustomizations.kustomize.toolkit.fluxcd.io,helmreleases.helm.toolkit.fluxcd.io
    kctl "$env" delete --all --all-namespaces \
      gitrepositories.source.toolkit.fluxcd.io,ocirepositories.source.toolkit.fluxcd.io,helmrepositories.source.toolkit.fluxcd.io,helmcharts.source.toolkit.fluxcd.io,buckets.source.toolkit.fluxcd.io
    kctl "$env" delete -f "${FLUX_INSTALL_URL}" --ignore-not-found
  fi
  kctl "$env" delete namespace flux-demo --ignore-not-found
}

# --- Plain manifest workloads ---

install_cronjob() {
  local env="$1"
  echo "  Installing cronjob..."
  kctl "$env" apply -f - <<'EOF'
apiVersion: batch/v1
kind: CronJob
metadata:
  name: hello-cron
  namespace: batch
spec:
  schedule: "*/5 * * * *"
  jobTemplate:
    spec:
      template:
        spec:
          containers:
          - name: hello
            image: busybox:1.36
            command: ["sh", "-c", "echo Hello from cron at $(date)"]
          restartPolicy: OnFailure
EOF
}

uninstall_cronjob() {
  local env="$1"
  kctl "$env" delete cronjob hello-cron -n batch --ignore-not-found
}

install_daemonset() {
  local env="$1"
  echo "  Installing daemonset..."
  kctl "$env" apply -f - <<'EOF'
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: node-logger
  namespace: monitoring
spec:
  selector:
    matchLabels:
      app: node-logger
  template:
    metadata:
      labels:
        app: node-logger
    spec:
      containers:
      - name: logger
        image: busybox:1.36
        command: ["sh", "-c", "while true; do echo Node logger running on $(hostname); sleep 60; done"]
        resources:
          limits:
            memory: "64Mi"
            cpu: "50m"
          requests:
            memory: "32Mi"
            cpu: "10m"
EOF
}

uninstall_daemonset() {
  local env="$1"
  kctl "$env" delete daemonset node-logger -n monitoring --ignore-not-found
}

install_job() {
  local env="$1"
  echo "  Installing job..."
  kctl "$env" apply -f - <<'EOF'
apiVersion: batch/v1
kind: Job
metadata:
  name: pi-calculator
  namespace: batch
spec:
  template:
    spec:
      containers:
      - name: pi
        image: perl:5.38
        command: ["perl", "-Mbignum=bpi", "-wle", "print bpi(2000)"]
      restartPolicy: Never
  backoffLimit: 4
EOF
}

uninstall_job() {
  local env="$1"
  kctl "$env" delete job pi-calculator -n batch --ignore-not-found
}

install_rbac() {
  local env="$1"
  echo "  Installing RBAC resources..."
  kctl "$env" apply -f - <<'EOF'
apiVersion: v1
kind: ServiceAccount
metadata:
  name: app-reader
  namespace: podinfo
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: pod-reader
  namespace: podinfo
rules:
- apiGroups: [""]
  resources: ["pods", "services", "configmaps"]
  verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: read-pods
  namespace: podinfo
subjects:
- kind: ServiceAccount
  name: app-reader
  namespace: podinfo
roleRef:
  kind: Role
  name: pod-reader
  apiGroup: rbac.authorization.k8s.io
EOF
}

uninstall_rbac() {
  local env="$1"
  kctl "$env" delete rolebinding read-pods -n podinfo --ignore-not-found
  kctl "$env" delete role pod-reader -n podinfo --ignore-not-found
  kctl "$env" delete serviceaccount app-reader -n podinfo --ignore-not-found
}

install_hpa() {
  local env="$1"
  echo "  Installing HPA..."
  kctl "$env" apply -f - <<'EOF'
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: podinfo
  namespace: podinfo
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: podinfo
  minReplicas: 2
  maxReplicas: 5
  metrics:
  - type: Resource
    resource:
      name: cpu
      target:
        type: Utilization
        averageUtilization: 80
EOF
}

uninstall_hpa() {
  local env="$1"
  kctl "$env" delete hpa podinfo -n podinfo --ignore-not-found
}

install_networkpolicy() {
  local env="$1"
  echo "  Installing network policies..."
  kctl "$env" apply -f - <<'EOF'
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: deny-all-ingress
  namespace: podinfo
spec:
  podSelector: {}
  policyTypes:
  - Ingress
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-podinfo
  namespace: podinfo
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: podinfo
  policyTypes:
  - Ingress
  ingress:
  - from:
    - podSelector:
        matchLabels:
          app.kubernetes.io/name: podinfo
    ports:
    - protocol: TCP
      port: 9898
EOF
}

uninstall_networkpolicy() {
  local env="$1"
  kctl "$env" delete networkpolicy deny-all-ingress allow-podinfo -n podinfo --ignore-not-found
}

install_stress() {
  local env="$1"
  if [[ "${INSTALL_STRESS_NG}" != true ]]; then
    return
  fi
  echo "  Installing stress-ng..."
  local kubeconfig
  kubeconfig="$(kubeconfig_for "${env}")"
  ensure_namespace "${kubeconfig}" "${env}-cluster" stress-test
  kctl "$env" apply -f - <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: stress-ng
  namespace: stress-test
spec:
  replicas: 2
  selector:
    matchLabels:
      app: stress-ng
  template:
    metadata:
      labels:
        app: stress-ng
    spec:
      containers:
      - name: stress-ng
        image: alexeiled/stress-ng:latest
        args: ["--cpu", "1", "--cpu-load", "50", "--vm", "1", "--vm-bytes", "1G", "--timeout", "0"]
        resources:
          requests:
            cpu: "2"
            memory: 2Gi
          limits:
            cpu: "4"
            memory: 4Gi
EOF
}

uninstall_stress() {
  local env="$1"
  kctl "$env" delete deployment stress-ng -n stress-test --ignore-not-found
}

# Return the owned object's identity, or nothing for a free name. Callers
# create missing objects with their label so a concurrent create cannot be adopted.
fixture_object() {
  local env="$1" fixture="$2" kind="$3" name="$4" existing
  existing="$(kctl "$env" get "$kind" "$name" --ignore-not-found \
    -o 'jsonpath={.metadata.name}{":"}{.metadata.labels.luxury-yacht\.io/fixture}')" || return 1
  if [[ -n "$existing" && "$existing" != "$name:$fixture" ]]; then
    echo "Refusing to install samples over unowned $kind $name on $env-cluster" >&2
    return 1
  fi
  printf '%s' "$existing"
}

ensure_fixture_namespace() {
  local env="$1" fixture="$2" ns="$3" extra_label="${4:-}" existing
  existing="$(fixture_object "$env" "$fixture" namespace "$ns")"
  if [[ -n "$existing" ]]; then
    return
  fi
  if [[ -n "$extra_label" ]]; then
    extra_label="    $extra_label"
  fi
  kctl "$env" create -f - <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: $ns
  labels:
    luxury-yacht.io/fixture: $fixture
$extra_label
EOF
}

# Best Practices samples: one object per finding the view must show, and a
# namespace labelled privileged whose privileged DaemonSet must show no
# Security finding. Uninstall removes them with delete_namespaces.
install_best_practices() {
  local env="$1"
  if [[ "${INSTALL_BEST_PRACTICES}" != true ]]; then
    return
  fi
  echo "  Installing Best Practices samples..."
  ensure_fixture_namespace "$env" best-practices best-practices
  ensure_fixture_namespace "$env" best-practices best-practices-privileged \
    "pod-security.kubernetes.io/enforce: privileged"
  kctl "$env" apply -f - <<'EOF'
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: privileged-agent
  namespace: best-practices
spec:
  selector:
    matchLabels:
      app: privileged-agent
  template:
    metadata:
      labels:
        app: privileged-agent
    spec:
      containers:
      - name: agent
        image: registry.k8s.io/pause:3.10
        securityContext:
          privileged: true
        resources:
          requests:
            cpu: 10m
            memory: 16Mi
          limits:
            memory: 16Mi
---
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: privileged-agent
  namespace: best-practices-privileged
spec:
  selector:
    matchLabels:
      app: privileged-agent
  template:
    metadata:
      labels:
        app: privileged-agent
    spec:
      containers:
      - name: agent
        image: registry.k8s.io/pause:3.10
        securityContext:
          privileged: true
        resources:
          requests:
            cpu: 10m
            memory: 16Mi
          limits:
            memory: 16Mi
---
apiVersion: v1
kind: Pod
metadata:
  name: no-requests
  namespace: best-practices
spec:
  containers:
  - name: app
    image: registry.k8s.io/pause:3.10
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: latest-image
  namespace: best-practices
spec:
  replicas: 1
  selector:
    matchLabels:
      app: latest-image
  template:
    metadata:
      labels:
        app: latest-image
    spec:
      containers:
      - name: app
        image: busybox:latest
        command: ["sleep", "infinity"]
        resources:
          requests:
            cpu: 10m
            memory: 16Mi
          limits:
            memory: 16Mi
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: unprobed-web
  namespace: best-practices
spec:
  replicas: 2
  selector:
    matchLabels:
      app: unprobed-web
  template:
    metadata:
      labels:
        app: unprobed-web
    spec:
      containers:
      - name: web
        image: registry.k8s.io/pause:3.10
        resources:
          requests:
            cpu: 10m
            memory: 16Mi
          limits:
            memory: 16Mi
---
apiVersion: v1
kind: Service
metadata:
  name: unprobed-web
  namespace: best-practices
spec:
  selector:
    app: unprobed-web
  ports:
  - port: 80
EOF
}

# Service account Permissions sample: one account in sa-permissions bound
# directly, from sa-permissions-other, through the namespace's service account
# group, and to a Role that does not exist. Uninstall removes it with
# delete_namespaces; the cluster-scoped objects carry the fixture label.
install_service_account_permissions() {
  local env="$1"
  if [[ "${INSTALL_SERVICE_ACCOUNT_PERMISSIONS}" != true ]]; then
    return
  fi
  echo "  Installing service account Permissions sample..."
  local role binding
  role="$(fixture_object "$env" sa-permissions clusterrole ly-sa-permissions-node-reader)"
  binding="$(fixture_object "$env" sa-permissions clusterrolebinding ly-sa-permissions-node-readers)"
  ensure_fixture_namespace "$env" sa-permissions sa-permissions
  ensure_fixture_namespace "$env" sa-permissions sa-permissions-other
  kctl "$env" apply -f - <<'EOF'
apiVersion: v1
kind: ServiceAccount
metadata:
  name: permissions-demo
  namespace: sa-permissions
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: builder
  namespace: sa-permissions
rules:
- apiGroups: [""]
  resources: ["pods", "pods/log"]
  verbs: ["get", "list", "watch"]
- apiGroups: [""]
  resources: ["configmaps"]
  verbs: ["get", "list", "watch", "create", "update"]
- apiGroups: ["apps"]
  resources: ["deployments"]
  verbs: ["get", "list", "watch", "patch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: builder
  namespace: sa-permissions
subjects:
- kind: ServiceAccount
  name: permissions-demo
  namespace: sa-permissions
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: builder
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: cross-namespace-view
  namespace: sa-permissions-other
subjects:
- kind: ServiceAccount
  name: permissions-demo
  namespace: sa-permissions
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: view
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: dangling
  namespace: sa-permissions
subjects:
- kind: ServiceAccount
  name: permissions-demo
  namespace: sa-permissions
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: deploy-tools
EOF
  if [[ -z "$role" ]]; then
    kctl "$env" create -f - <<'EOF'
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: ly-sa-permissions-node-reader
  labels:
    luxury-yacht.io/fixture: sa-permissions
rules:
- apiGroups: [""]
  resources: ["nodes"]
  verbs: ["get", "list", "watch"]
EOF
  fi
  if [[ -z "$binding" ]]; then
    kctl "$env" create -f - <<'EOF'
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: ly-sa-permissions-node-readers
  labels:
    luxury-yacht.io/fixture: sa-permissions
subjects:
- kind: Group
  name: system:serviceaccounts:sa-permissions
  apiGroup: rbac.authorization.k8s.io
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: ly-sa-permissions-node-reader
EOF
  fi
}

# --- Per-environment install/uninstall ---

# dev: podinfo, cronjob, daemonset
install_dev() {
  echo "Installing dev workloads..."
  add_helm_repos
  create_namespaces dev
  install_podinfo dev
  install_cronjob dev
  install_daemonset dev
  install_stress dev
  install_best_practices dev
  install_service_account_permissions dev
  install_addons dev
  echo "Dev workloads installed."
}

uninstall_dev() {
  echo "Uninstalling dev workloads..."
  uninstall_podinfo dev
  uninstall_cronjob dev
  uninstall_daemonset dev
  uninstall_stress dev
  uninstall_addons dev
  delete_namespaces dev
  echo "Dev workloads uninstalled."
}

# stg: podinfo, redis, job, RBAC
install_stg() {
  echo "Installing stg workloads..."
  add_helm_repos
  create_namespaces stg
  install_podinfo stg
  install_redis stg
  install_job stg
  install_rbac stg
  install_stress stg
  install_best_practices stg
  install_service_account_permissions stg
  install_addons stg
  echo "Stg workloads installed."
}

uninstall_stg() {
  echo "Uninstalling stg workloads..."
  uninstall_podinfo stg
  uninstall_redis stg
  uninstall_job stg
  uninstall_rbac stg
  uninstall_stress stg
  uninstall_addons stg
  delete_namespaces stg
  echo "Stg workloads uninstalled."
}

# prod: podinfo, redis, postgresql, HPA, network policies
install_prod() {
  echo "Installing prod workloads..."
  add_helm_repos
  create_namespaces prod
  install_podinfo prod
  install_redis prod
  install_postgresql prod
  install_hpa prod
  install_networkpolicy prod
  install_stress prod
  install_best_practices prod
  install_service_account_permissions prod
  install_addons prod
  echo "Prod workloads installed."
}

uninstall_prod() {
  echo "Uninstalling prod workloads..."
  uninstall_hpa prod
  uninstall_networkpolicy prod
  uninstall_podinfo prod
  uninstall_redis prod
  uninstall_postgresql prod
  uninstall_stress prod
  uninstall_addons prod
  delete_namespaces prod
  echo "Prod workloads uninstalled."
}

# --- Main ---

usage() {
  echo "Usage: $0 install {dev|stg|prod|all} [options] | uninstall {dev|stg|prod|all}" >&2
  echo "Install options: --stress-ng --best-practices --service-account-permissions --argocd --external-secrets-operator --cert-manager --flux" >&2
}

ACTION="${1:-}"
ENV="${2:-}"
INSTALL_STRESS_NG=false
INSTALL_BEST_PRACTICES=false
INSTALL_SERVICE_ACCOUNT_PERMISSIONS=false
INSTALL_ARGOCD=false
INSTALL_EXTERNAL_SECRETS_OPERATOR=false
INSTALL_CERT_MANAGER=false
INSTALL_FLUX=false

for install_option in "${@:3}"; do
  if [[ "${ACTION}" != install ]]; then
    usage
    exit 1
  fi
  case "${install_option}" in
    --stress-ng) INSTALL_STRESS_NG=true ;;
    --best-practices) INSTALL_BEST_PRACTICES=true ;;
    --service-account-permissions) INSTALL_SERVICE_ACCOUNT_PERMISSIONS=true ;;
    --argocd) INSTALL_ARGOCD=true ;;
    --external-secrets-operator) INSTALL_EXTERNAL_SECRETS_OPERATOR=true ;;
    --cert-manager) INSTALL_CERT_MANAGER=true ;;
    --flux) INSTALL_FLUX=true ;;
    *) usage; exit 1 ;;
  esac
done

case "${ACTION}" in
  install)
    case "${ENV}" in
      dev)  install_dev ;;
      stg)  install_stg ;;
      prod) install_prod ;;
      all)  install_dev; install_stg; install_prod ;;
      *)    usage; exit 1 ;;
    esac
    ;;
  uninstall)
    case "${ENV}" in
      dev)  uninstall_dev ;;
      stg)  uninstall_stg ;;
      prod) uninstall_prod ;;
      all)  uninstall_dev; uninstall_stg; uninstall_prod ;;
      *)    usage; exit 1 ;;
    esac
    ;;
  *)
    usage
    exit 1
    ;;
esac
