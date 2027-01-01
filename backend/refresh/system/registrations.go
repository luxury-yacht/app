// Package system wires refresh domains into the registry and keeps registration
// gates aligned with the shared permission contracts.
package system

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/metrics"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

const coreNamespacesPermissionResource = "core/namespaces"

// registrationDeps bundles dependencies needed to register refresh domains.
type registrationDeps struct {
	views            snapshot.RelationshipViews
	registry         *domain.Registry      // Domain registry for managing domain lifecycles
	permissionGrants *permissions.Grants   // List/watch checks the generation records
	runtimePerms     *permissions.Checker  // The checker serve-time permission checks use
	ingestManager    *ingest.IngestManager // Owned-reflector ingestion for cut kinds
	metricsProvider  metrics.Provider      // Provider for collecting metrics
	cfg              Config                // Configuration settings
	serverHost       string                // Hostname of the server
	// bell is the cluster generation's doorbell; every producer registered here
	// rings it and schedules its timers through it.
	bell doorbell.Bell
	// afterNamespacesRing runs after each namespaces ring (the readiness hook).
	afterNamespacesRing func(version, reason string)
	// noteNamespaceNotifier receives the namespaces change notifier, whose
	// workload readiness gates cooling. Nil in tests that don't need it.
	noteNamespaceNotifier  func(*snapshot.NamespaceChangeNotifier)
	noteAttentionIndex     func(*snapshot.ClusterAttentionIndex)
	noteBestPracticesIndex func(*snapshot.ClusterBestPracticesIndex)
	// bestPracticesIndex returns the index noteBestPracticesIndex received, or
	// nil when cluster-best-practices is not registered. Object details read
	// it when they build, after every domain has registered.
	bestPracticesIndex func() snapshot.ObjectBestPracticesJoiner
}

// domainRegistration describes a single domain registration entry.
type domainRegistration struct {
	name               string                 // Name of the domain
	list               *listDomainConfig      // List-based domain configuration
	listWatch          *listWatchDomainConfig // List-watch-based domain configuration
	preflightList      []listCheck            // Preflight checks for list operations
	preflightListWatch []listWatchCheck       // Preflight checks for list-watch operations
	direct             func() error           // Direct registration function
	skipIf             func() bool            // Function to determine if registration should be skipped
	// skipRuntimePolicy exempts the registration from the domain runtime
	// permission policy. Set ONLY when the domain's data source needs no
	// cluster permission for this configuration (the scoped namespaces
	// domain serves synthesized names) — the permission gate must always
	// match the data source's actual scope.
	skipRuntimePolicy bool
	// feedIndependent marks a domain whose rows come from no object feed (the
	// catalog service, live GETs, metrics, the maintenance store). It declares
	// an empty readiness set, so its builds never wait on feed sync. API
	// Resources reads CRD classification and LIST denials from the catalog.
	feedIndependent bool
}

// registerDomains registers refresh domains in a fixed order to preserve behavior.
// The checker is used for a universal runtime permission check before each registration.
func registerDomains(ctx context.Context, gate *permissionGate, checker *permissions.Checker, registrations []domainRegistration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runner := domainRegistrationRunner{
		gate:    gate,
		checker: checker,
		access:  domainpermissions.NewRuntimeAccess(),
	}
	for _, registration := range registrations {
		if err := runner.run(ctx, registration); err != nil {
			return err
		}
	}
	return nil
}

type domainRegistrationRunner struct {
	gate    *permissionGate
	checker *permissions.Checker
	access  domainpermissions.RuntimeAccess
}

func (r domainRegistrationRunner) run(ctx context.Context, registration domainRegistration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if registration.skipIf != nil && registration.skipIf() {
		return nil
	}
	denied, err := r.registerPermissionDenied(ctx, registration)
	if err != nil || denied {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.register(ctx, registration); err != nil {
		return err
	}
	return ctx.Err()
}

func (r domainRegistrationRunner) registerPermissionDenied(ctx context.Context, registration domainRegistration) (bool, error) {
	if r.checker == nil || registration.skipRuntimePolicy {
		return false, nil
	}
	check := r.access.Check
	if registration.listWatch != nil && registration.listWatch.registerFallback != nil {
		// Let the gate choose the source before requiring a watch grant.
		check = r.access.CheckDirectList
	}
	decision, err := check(ctx, registration.name, r.checker)
	if err != nil || decision.Allowed {
		return false, nil
	}
	err = snapshot.RegisterPermissionDeniedDomain(r.gate.registry, registration.name, decision.DeniedReason)
	return true, err
}

func (r domainRegistrationRunner) register(ctx context.Context, registration domainRegistration) error {
	if registrationKindCount(registration) != 1 {
		return fmt.Errorf("domain registration %q must provide exactly one registration kind", registration.name)
	}
	if registration.list != nil {
		return r.gate.registerListDomain(ctx, *registration.list)
	}
	if registration.listWatch != nil {
		return r.gate.registerListWatchDomain(ctx, *registration.listWatch)
	}
	return registration.direct()
}

func registrationKindCount(registration domainRegistration) int {
	count := 0
	if registration.list != nil {
		count++
	}
	if registration.listWatch != nil {
		count++
	}
	if registration.direct != nil {
		count++
	}
	return count
}

// preflightRequests collects permission requests used to prime permission caches.
// It merges requirements from the registration table, the shared domain access
// contract, and any extra requests such as metrics.
func preflightRequests(registrations []domainRegistration, extra []permissions.Request) []permissions.Request {
	collector := permissionRequestCollector{
		requests: make([]permissions.Request, 0, len(extra)),
		seen:     make(map[string]struct{}),
	}
	collector.addAll(extra)
	// Add the shared domain permission contract so runtime and stream checks are pre-warmed.
	collector.addRequirements(domainpermissions.PreflightRequirements())
	for _, registration := range registrations {
		collector.addRegistration(registration)
	}
	return collector.requests
}

type permissionRequestCollector struct {
	requests []permissions.Request
	seen     map[string]struct{}
}

func (c *permissionRequestCollector) add(group, resource, verb string) {
	key := fmt.Sprintf("%s/%s/%s", group, resource, verb)
	if _, ok := c.seen[key]; ok {
		return
	}
	c.seen[key] = struct{}{}
	c.requests = append(c.requests, permissions.Request{Group: group, Resource: resource, Verb: verb})
}

func (c *permissionRequestCollector) addAll(requests []permissions.Request) {
	for _, request := range requests {
		c.add(request.Group, request.Resource, request.Verb)
	}
}

func (c *permissionRequestCollector) addRequirements(requirements []permissions.ResourceRequirement) {
	for _, requirement := range requirements {
		c.add(requirement.Group, requirement.Resource, requirement.Verb)
	}
}

func (c *permissionRequestCollector) addRegistration(registration domainRegistration) {
	if registration.list != nil {
		for _, check := range registration.list.checks {
			c.add(check.group, check.resource, "list")
		}
	}
	if registration.listWatch != nil {
		for _, check := range registration.listWatch.checks {
			c.add(check.group, check.resource, "list")
			c.add(check.group, check.resource, "watch")
		}
	}
	for _, check := range registration.preflightList {
		c.add(check.group, check.resource, "list")
	}
	for _, check := range registration.preflightListWatch {
		c.add(check.group, check.resource, "list")
		c.add(check.group, check.resource, "watch")
	}
}

// Report every feed a domain reads. Optional joins never block a build,
// even when the stream or registration also declares the resource.
// TestEveryDomainDeclaresItsFeedReadiness keeps every domain declared.
func domainReadinessResources(registrations []domainRegistration) map[string]snapshot.DomainReadiness {
	compositions := domainpermissions.CompositionByDomain()
	result := make(map[string]snapshot.DomainReadiness, len(registrations))
	for _, registration := range registrations {
		resources := make(readinessResourceSet)
		composition := compositions[registration.name]
		resources.addComposition(composition.Runtime)
		resources.addComposition(composition.Stream)
		resources.addComposition(composition.Optional)
		resources.addRegistration(registration)
		if len(resources) == 0 && !registration.feedIndependent {
			continue
		}
		reported := resources.sorted()
		if composition.OptionalWatch {
			// Direct LIST is available even during the initial reflector sync.
			clear(resources)
		}
		for _, resource := range composition.Optional {
			delete(resources, permissions.ResourceKey(resource.Group, resource.Resource))
		}
		result[registration.name] = snapshot.DomainReadiness{Blocking: resources.sorted(), Reported: reported}
	}
	return result
}

type readinessResourceSet map[string]struct{}

func (s readinessResourceSet) add(group, resource string) {
	s[permissions.ResourceKey(group, resource)] = struct{}{}
}

func (s readinessResourceSet) addComposition(resources []domainpermissions.Resource) {
	for _, resource := range resources {
		s.add(resource.Group, resource.Resource)
	}
}

func (s readinessResourceSet) addRegistration(registration domainRegistration) {
	if registration.list != nil {
		s.addListChecks(registration.list.checks)
	}
	if registration.listWatch != nil {
		s.addListWatchChecks(registration.listWatch.checks)
	}
	s.addListChecks(registration.preflightList)
	s.addListWatchChecks(registration.preflightListWatch)
}

func (s readinessResourceSet) addListChecks(checks []listCheck) {
	for _, check := range checks {
		s.add(check.group, check.resource)
	}
}

func (s readinessResourceSet) addListWatchChecks(checks []listWatchCheck) {
	for _, check := range checks {
		s.add(check.group, check.resource)
	}
}

func (s readinessResourceSet) sorted() []string {
	keys := make([]string, 0, len(s))
	for key := range s {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// domainRegistrations binds executable registration callbacks by domain, then
// applies the generated backend order from refresh-domain-contract.json.
func domainRegistrations(ctx context.Context, deps registrationDeps) []domainRegistration {
	clusterMeta := snapshot.ClusterMeta{ClusterID: deps.cfg.ClusterID, ClusterName: deps.cfg.ClusterName}
	catalogConfig := snapshot.CatalogConfig{
		CatalogService:  deps.cfg.ObjectCatalogService,
		NamespaceGroups: deps.cfg.ObjectCatalogNamespaces,
	}

	yamlProvider, yamlOK := deps.cfg.ObjectDetailsProvider.(snapshot.ObjectYAMLProvider)
	helmProvider, helmOK := deps.cfg.ObjectDetailsProvider.(snapshot.HelmContentProvider)
	runtimeAccess := domainpermissions.NewRuntimeAccess()

	callbacks := map[string]domainRegistration{
		// Unscoped: fail fast on missing list permission — a restricted user
		// gets an explicit permission-denied snapshot (the sidebar renders
		// "You do not have permission to list namespaces." plus the scope
		// editor) instead of an empty list. Scoped
		// (cfg.AllowedNamespaces non-empty, docs/architecture/namespace-scope.md):
		// rows are synthesized from the configured names, so the domain
		// needs no cluster permission at all — it registers directly, with
		// the runtime policy exempted to match its permissionless data
		// source.
		"namespaces":        namespacesRegistration(ctx, deps),
		"namespace-metrics": namespaceMetricsRegistration(deps),

		// Cluster overview degrades per resource (issue #244): the feed path
		// needs only the namespaces reflector — nodes, pods, and the workload
		// counts come from ingest stores that are permission-skipped when the
		// identity cannot read them, and the builder marks those sources
		// unavailable in the payload. Identities without namespaces watch fall
		// back to the polling list builder when ANY primary resource is
		// listable, so a nodes-only or pods-only identity still gets a partial
		// overview instead of a permission-denied placeholder.
		"cluster-overview": listWatchRegistration(listWatchDomainConfig{
			name:          "cluster-overview",
			issueResource: coreNamespacesPermissionResource,
			logGroup:      "",
			logResource:   "nodes/namespaces",
			checks: []listWatchCheck{
				{group: "", resource: "namespaces"},
			},
			registerListWatch: func() error {
				return snapshot.RegisterClusterOverviewDomain(
					deps.registry,
					deps.cfg.KubernetesClient,
					deps.metricsProvider,
					deps.serverHost,
					deps.ingestManager,
				)
			},
			fallbackChecks: []listCheck{
				{group: "", resource: "nodes"},
				{group: "", resource: "pods"},
				{group: "", resource: "namespaces"},
			},
			fallbackAllowAny: true,
			registerFallback: func() error {
				return snapshot.RegisterClusterOverviewDomainList(
					deps.registry,
					deps.cfg.KubernetesClient,
					deps.cfg.AllowedNamespaces,
					deps.metricsProvider,
					deps.serverHost,
				)
			},
			fallbackLog:  "Registering cluster overview domain using list fallback due to missing list/watch permissions",
			deniedReason: "cluster overview requires nodes, pods, or namespaces",
		}),

		"cluster-attention": clusterAttentionRegistration(deps, runtimeAccess),

		snapshot.ClusterBestPracticesDomainName: clusterBestPracticesRegistration(deps, runtimeAccess),

		"catalog": withSkipUnless(feedIndependentRegistration("catalog", func() error {
			return snapshot.RegisterCatalogDomain(deps.registry, catalogConfig)
		}), func() bool { return deps.cfg.ObjectCatalogService != nil }),
		"catalog-diff": withSkipUnless(feedIndependentRegistration("catalog-diff", func() error {
			return snapshot.RegisterCatalogDiffDomain(deps.registry, catalogConfig)
		}), func() bool { return deps.cfg.ObjectCatalogService != nil }),

		snapshot.ClusterAPIResourcesDomainName: withSkipUnless(feedIndependentRegistration(snapshot.ClusterAPIResourcesDomainName, func() error {
			return snapshot.RegisterClusterAPIResourcesDomain(deps.registry, deps.cfg.ObjectCatalogService)
		}), func() bool { return deps.cfg.ObjectCatalogService != nil }),

		"nodes": listWatchRegistration(listWatchDomainConfig{
			name:          "nodes",
			issueResource: "core/nodes,pods",
			logGroup:      "",
			logResource:   "nodes/pods",
			checks: []listWatchCheck{
				{group: "", resource: "nodes"},
				{group: "", resource: "pods"},
			},
			registerListWatch: func() error {
				return snapshot.RegisterNodeDomain(
					deps.registry,
					deps.metricsProvider,
					clusterMeta,
					deps.ingestManager,
					deps.bell,
				)
			},
			fallbackChecks: []listCheck{
				{group: "", resource: "nodes"},
			},
			registerFallback: func() error {
				return snapshot.RegisterNodeDomainList(
					deps.registry,
					deps.cfg.KubernetesClient,
					deps.cfg.AllowedNamespaces,
					deps.metricsProvider,
					deps.ingestManager,
					deps.bell,
				)
			},
			fallbackLog:  "Registering nodes domain using list fallback due to missing list/watch permissions",
			deniedReason: "core/nodes (and pods)",
		}),

		"cluster-config": accessListRegistration(runtimeAccess, listDomainConfig{
			name: "cluster-config",
			register: func(allowed domainpermissions.AllowedResources) error {
				return snapshot.RegisterClusterConfigDomain(
					deps.registry,
					allowed,
					clusterMeta,
					deps.ingestManager,
					deps.bell,
				)
			},
		}),

		"cluster-events": directRegistration("cluster-events", func() error {
			_, err := snapshot.RegisterClusterEventsDomain(deps.registry, deps.ingestManager, clusterMeta, deps.bell)
			return err
		}),

		snapshot.ClusterIdentitiesDomainName: accessListRegistration(runtimeAccess, listDomainConfig{
			name: snapshot.ClusterIdentitiesDomainName,
			register: func(allowed domainpermissions.AllowedResources) error {
				return snapshot.RegisterClusterIdentitiesDomain(deps.registry, allowed, deps.ingestManager)
			},
		}),

		"cluster-rbac": accessListRegistration(runtimeAccess, listDomainConfig{
			name: "cluster-rbac",
			register: func(allowed domainpermissions.AllowedResources) error {
				return snapshot.RegisterClusterRBACDomain(
					deps.registry,
					allowed,
					clusterMeta,
					deps.ingestManager,
					deps.bell,
				)
			},
		}),

		"cluster-storage": listWatchRegistration(listWatchDomainConfig{
			name:          "cluster-storage",
			issueResource: "core/persistentvolumes",
			logGroup:      "",
			logResource:   "persistentvolumes",
			checks: []listWatchCheck{
				{group: "", resource: "persistentvolumes"},
			},
			registerListWatch: func() error {
				return snapshot.RegisterClusterStorageDomain(
					deps.registry,
					clusterMeta,
					deps.ingestManager,
					deps.bell,
				)
			},
			deniedReason: "core/persistentvolumes",
		}),

		"namespace-workloads": accessListRegistration(runtimeAccess, listDomainConfig{
			name: "namespace-workloads",
			register: func(allowed domainpermissions.AllowedResources) error {
				return snapshot.RegisterNamespaceWorkloadsDomain(
					deps.registry,
					deps.metricsProvider,
					snapshot.NamespaceWorkloadsPermissions{
						IncludePods:         allowed.Allows("", "pods"),
						IncludeDeployments:  allowed.Allows("apps", "deployments"),
						IncludeStatefulSets: allowed.Allows("apps", "statefulsets"),
						IncludeDaemonSets:   allowed.Allows("apps", "daemonsets"),
						IncludeJobs:         allowed.Allows("batch", "jobs"),
						IncludeCronJobs:     allowed.Allows("batch", "cronjobs"),
					},
					clusterMeta,
					deps.ingestManager,
					deps.views.ScaleTargets,
					deps.bell,
				)
			},
		}),
		"namespace-autoscaling": directRegistration("namespace-autoscaling", func() error {
			return snapshot.RegisterNamespaceAutoscalingDomain(
				deps.registry,
				clusterMeta,
				deps.ingestManager,
				deps.bell,
			)
		}),
		"namespace-config": accessListRegistration(runtimeAccess, listDomainConfig{
			name: "namespace-config",
			register: func(allowed domainpermissions.AllowedResources) error {
				return snapshot.RegisterNamespaceConfigDomain(
					deps.registry,
					allowed,
					clusterMeta,
					deps.ingestManager,
					deps.bell,
				)
			},
		}),

		"namespace-events": directRegistration("namespace-events", func() error {
			_, err := snapshot.RegisterNamespaceEventsDomain(deps.registry, deps.ingestManager, clusterMeta, deps.bell)
			return err
		}),
		"namespace-helm": directRegistration("namespace-helm", func() error {
			return snapshot.RegisterNamespaceHelmDomain(
				deps.registry,
				deps.ingestManager,
				clusterMeta,
				deps.bell,
			)
		}),
		"namespace-network": accessListRegistration(runtimeAccess, listDomainConfig{
			name: "namespace-network",
			register: func(allowed domainpermissions.AllowedResources) error {
				return snapshot.RegisterNamespaceNetworkDomain(
					deps.registry,
					allowed,
					clusterMeta,
					deps.ingestManager,
					deps.views.ServiceEndpoints,
					deps.bell,
				)
			},
		}),
		"namespace-quotas": accessListRegistration(runtimeAccess, listDomainConfig{
			name: "namespace-quotas",
			register: func(allowed domainpermissions.AllowedResources) error {
				return snapshot.RegisterNamespaceQuotasDomain(
					deps.registry,
					allowed,
					clusterMeta,
					deps.ingestManager,
					deps.bell,
				)
			},
		}),

		"namespace-rbac": accessListRegistration(runtimeAccess, listDomainConfig{
			name: "namespace-rbac",
			register: func(allowed domainpermissions.AllowedResources) error {
				return snapshot.RegisterNamespaceRBACDomain(
					deps.registry,
					allowed,
					clusterMeta,
					deps.ingestManager,
					deps.bell,
				)
			},
		}),

		"namespace-storage": directRegistration("namespace-storage", func() error {
			return snapshot.RegisterNamespaceStorageDomain(
				deps.registry,
				clusterMeta,
				deps.ingestManager,
				deps.bell,
			)
		}),

		"pods": directRegistration("pods", func() error {
			return snapshot.RegisterPodDomain(
				deps.registry,
				deps.metricsProvider,
				clusterMeta,
				deps.ingestManager,
				deps.bell,
			)
		}),

		"object-details": feedIndependentRegistration("object-details", func() error {
			return snapshot.RegisterObjectDetailsDomain(
				deps.registry,
				deps.cfg.ObjectDetailsProvider,
				deps.bestPracticesIndex,
				serviceAccountPermissions(deps, clusterMeta, runtimeAccess),
			)
		}),
		"object-yaml": withSkipUnless(feedIndependentRegistration("object-yaml", func() error {
			return snapshot.RegisterObjectYAMLDdomain(deps.registry, yamlProvider)
		}), func() bool { return yamlOK }),
		"object-helm-manifest": withSkipUnless(feedIndependentRegistration("object-helm-manifest", func() error {
			return snapshot.RegisterObjectHelmManifestDomain(deps.registry, helmProvider)
		}), func() bool { return helmOK }),
		"object-helm-values": withSkipUnless(feedIndependentRegistration("object-helm-values", func() error {
			return snapshot.RegisterObjectHelmValuesDomain(deps.registry, helmProvider)
		}), func() bool { return helmOK }),
		"object-events": directRegistration("object-events", func() error {
			_, err := snapshot.RegisterObjectEventsDomain(deps.registry, deps.cfg.KubernetesClient, deps.ingestManager, deps.bell)
			return err
		}),
		"object-map": directRegistration("object-map", func() error {
			cfg := snapshot.ObjectMapDomainConfig{
				CatalogService:    deps.cfg.ObjectCatalogService,
				AllowedNamespaces: deps.cfg.AllowedNamespaces,
				HelmManifests:     helmProvider,
			}
			if deps.ingestManager != nil {
				cfg.IngestSource = deps.ingestManager
			}
			return snapshot.RegisterObjectMapDomain(deps.registry, cfg)
		}),
		"object-maintenance": feedIndependentRegistration("object-maintenance", func() error {
			return snapshot.RegisterNodeMaintenanceDomain(deps.registry, deps.cfg.NodeMaintenanceStore)
		}),
	}
	return mustOrderDomainRegistrationCallbacks(callbacks)
}

func mustOrderDomainRegistrationCallbacks(callbacks map[string]domainRegistration) []domainRegistration {
	registrations, err := orderDomainRegistrationCallbacks(domain.Policies(), callbacks)
	if err != nil {
		panic(err)
	}
	return registrations
}

func orderDomainRegistrationCallbacks(
	policies []domain.DomainPolicy,
	callbacks map[string]domainRegistration,
) ([]domainRegistration, error) {
	remaining := make(map[string]domainRegistration, len(callbacks))
	for domainName, callback := range callbacks {
		remaining[domainName] = callback
	}
	registrations := make([]domainRegistration, 0, len(callbacks))
	for _, policy := range policies {
		if policy.Backend.Registration == domain.BackendRegistrationStreamOnly {
			continue
		}
		callback, ok := remaining[policy.Domain]
		if !ok {
			return nil, fmt.Errorf("refresh registration callback missing for %s", policy.Domain)
		}
		if callback.name != policy.Domain {
			return nil, fmt.Errorf("refresh registration callback %s returns domain %s", policy.Domain, callback.name)
		}
		registrations = append(registrations, callback)
		delete(remaining, policy.Domain)
	}
	if len(remaining) > 0 {
		unknown := make([]string, 0, len(remaining))
		for domainName := range remaining {
			unknown = append(unknown, domainName)
		}
		sort.Strings(unknown)
		return nil, fmt.Errorf("refresh registration callbacks have unknown domains: %s", strings.Join(unknown, ", "))
	}
	return registrations, nil
}

func clusterAttentionRegistration(deps registrationDeps, access domainpermissions.RuntimeAccess) domainRegistration {
	registration := accessListRegistration(access, listDomainConfig{
		name:           "cluster-attention",
		alwaysRegister: true,
		register: func(allowed domainpermissions.AllowedResources) error {
			index, err := snapshot.RegisterClusterAttentionDomain(
				deps.registry,
				snapshot.ClusterAttentionPermissions{
					IncludePods:           allowed.Allows("", "pods"),
					IncludeDeployments:    allowed.Allows("apps", "deployments"),
					IncludeStatefulSets:   allowed.Allows("apps", "statefulsets"),
					IncludeDaemonSets:     allowed.Allows("apps", "daemonsets"),
					IncludeJobs:           allowed.Allows("batch", "jobs"),
					IncludeCronJobs:       allowed.Allows("batch", "cronjobs"),
					IncludeNodes:          allowed.Allows("", "nodes"),
					IncludeEvents:         allowed.Allows("", "events"),
					IncludeServices:       allowed.Allows("", "services"),
					IncludeEndpointSlices: allowed.Allows("discovery.k8s.io", "endpointslices"),
				},
				snapshot.ClusterMeta{ClusterID: deps.cfg.ClusterID, ClusterName: deps.cfg.ClusterName},
				deps.ingestManager,
				snapshot.ClusterAttentionOptions{
					ServiceEndpoints:    deps.views.ServiceEndpoints,
					IgnoreRules:         deps.cfg.AttentionIgnoreRules,
					IgnoredObjectPruner: deps.cfg.AttentionIgnoredObjectPruner,
					CatalogService:      deps.cfg.ObjectCatalogService,
				},
				deps.bell,
			)
			if err == nil && deps.noteAttentionIndex != nil {
				deps.noteAttentionIndex(index)
			}
			return err
		},
	})
	return registration
}

// serviceAccountPermissions joins service accounts' bindings from the stores
// Identities reads, so it takes Identities' access check: the one the snapshot
// service runs before each Identities build. Its change sinks are added here,
// before ingestion starts. Without an ingest manager it serves no section.
func serviceAccountPermissions(deps registrationDeps, meta snapshot.ClusterMeta, access domainpermissions.RuntimeAccess) snapshot.ObjectPermissionsJoiner {
	permissions := snapshot.NewServiceAccountPermissions(meta, deps.ingestManager, deps.cfg.KubernetesClient, deps.bell, deps.cfg.ObjectCatalogService,
		func(ctx context.Context) (domainpermissions.AccessDecision, error) {
			return access.Check(ctx, snapshot.ClusterIdentitiesDomainName, deps.runtimePerms)
		})
	// A nil joiner must stay a nil interface, or Details would join through it.
	if permissions == nil {
		return nil
	}
	return permissions
}

func clusterBestPracticesRegistration(deps registrationDeps, access domainpermissions.RuntimeAccess) domainRegistration {
	return accessListRegistration(access, listDomainConfig{
		name: snapshot.ClusterBestPracticesDomainName,
		register: func(allowed domainpermissions.AllowedResources) error {
			index, err := snapshot.RegisterClusterBestPracticesDomain(
				deps.registry,
				allowed,
				snapshot.ClusterMeta{ClusterID: deps.cfg.ClusterID, ClusterName: deps.cfg.ClusterName},
				deps.ingestManager,
				deps.cfg.AttentionIgnoreRules,
				deps.bell,
				// The same check the snapshot service runs before each build.
				func(ctx context.Context) (domainpermissions.AccessDecision, error) {
					return access.Check(ctx, snapshot.ClusterBestPracticesDomainName, deps.runtimePerms)
				},
			)
			if err == nil && deps.noteBestPracticesIndex != nil {
				deps.noteBestPracticesIndex(index)
			}
			return err
		},
	})
}

func directRegistration(name string, register func() error) domainRegistration {
	return domainRegistration{name: name, direct: register}
}

func listRegistration(cfg listDomainConfig) domainRegistration {
	return domainRegistration{name: cfg.name, list: &cfg}
}

func accessListRegistration(access domainpermissions.RuntimeAccess, cfg listDomainConfig) domainRegistration {
	plan, ok := access.RegistrationPlan(cfg.name)
	if !ok {
		panic(fmt.Sprintf("registration access plan missing for %s", cfg.name))
	}
	cfg.checks = listChecksFromRegistrationPlan(plan)
	cfg.allowAny = plan.AllowAny()
	cfg = applyRegistrationPlanMeta(cfg, plan)
	cfg.deniedReason = plan.DeniedReason
	return listRegistration(cfg)
}

func applyRegistrationPlanMeta(cfg listDomainConfig, plan domainpermissions.RegistrationAccessPlan) listDomainConfig {
	if cfg.issueResource == "" {
		cfg.issueResource = permissionIssueResource(plan.Requirements)
	}
	if cfg.logResource == "" {
		cfg.logResource = permissionLogResource(plan.Requirements)
	}
	if cfg.logGroup == "" {
		cfg.logGroup = permissionLogGroup(plan.Requirements)
	}
	return cfg
}

func permissionIssueResource(reqs []permissions.ResourceRequirement) string {
	parts := make([]string, 0, len(reqs))
	for _, req := range reqs {
		parts = append(parts, permissions.ResourceKey(req.Group, req.Resource))
	}
	return strings.Join(parts, ",")
}

func permissionLogResource(reqs []permissions.ResourceRequirement) string {
	parts := make([]string, 0, len(reqs))
	for _, req := range reqs {
		if req.Resource == "" {
			continue
		}
		parts = append(parts, req.Resource)
	}
	return strings.Join(parts, "/")
}

func permissionLogGroup(reqs []permissions.ResourceRequirement) string {
	group := ""
	for _, req := range reqs {
		if req.Group == "" {
			continue
		}
		if group != "" && req.Group != group {
			return "*"
		}
		group = req.Group
	}
	return group
}

func listChecksFromRegistrationPlan(plan domainpermissions.RegistrationAccessPlan) []listCheck {
	checks := make([]listCheck, 0, len(plan.Requirements))
	for _, req := range plan.Requirements {
		if req.Verb != "list" {
			panic(fmt.Sprintf("registration access plan %s contains non-list requirement %s", plan.Domain, req.Verb))
		}
		checks = append(checks, listCheck{group: req.Group, resource: req.Resource})
	}
	return checks
}

// namespacesRegistration builds the namespaces-domain registration entry.
// Scoped clusters (allowedNamespaces set) register directly and exempt the
// runtime policy: the rows are synthesized from configuration, so requiring
// the cluster-wide namespaces LIST would deny exactly the restricted user
// the scope exists for. Unscoped clusters keep the fail-fast list+watch gate.
func namespacesRegistration(ctx context.Context, deps registrationDeps) domainRegistration {
	registerScopedOrUnscoped := func() error {
		eventsExpected := deps.permissionGrants != nil && deps.permissionGrants.CanListWatchWithContext(ctx, "", "events")
		notifier, err := snapshot.RegisterNamespaceDomain(
			deps.registry,
			deps.ingestManager,
			snapshot.NamespaceDomainOptions{
				AllowedNamespaces: deps.cfg.AllowedNamespaces,
				Client:            deps.cfg.KubernetesClient,
				EventsExpected:    eventsExpected,
			},
			deps.bell,
			deps.afterNamespacesRing,
		)
		if err != nil {
			return err
		}
		if deps.noteNamespaceNotifier != nil {
			deps.noteNamespaceNotifier(notifier)
		}
		return nil
	}
	if len(deps.cfg.AllowedNamespaces) > 0 {
		return domainRegistration{
			name:              "namespaces",
			direct:            registerScopedOrUnscoped,
			skipRuntimePolicy: true,
		}
	}
	return listWatchRegistration(listWatchDomainConfig{
		name:          "namespaces",
		issueResource: coreNamespacesPermissionResource,
		logGroup:      "",
		logResource:   "namespaces",
		checks: []listWatchCheck{
			{group: "", resource: "namespaces"},
		},
		registerListWatch: registerScopedOrUnscoped,
		deniedReason:      coreNamespacesPermissionResource,
	})
}

func namespaceMetricsRegistration(deps registrationDeps) domainRegistration {
	return domainRegistration{
		name: "namespace-metrics",
		direct: func() error {
			return snapshot.RegisterNamespaceMetricsDomain(
				deps.registry,
				deps.metricsProvider,
				snapshot.ClusterMeta{ClusterID: deps.cfg.ClusterID, ClusterName: deps.cfg.ClusterName},
			)
		},
		skipRuntimePolicy: true,
		feedIndependent:   true,
	}
}

func listWatchRegistration(cfg listWatchDomainConfig) domainRegistration {
	return domainRegistration{name: cfg.name, listWatch: &cfg}
}

// feedIndependentRegistration is directRegistration for a domain that reads no
// object feed.
func feedIndependentRegistration(name string, register func() error) domainRegistration {
	registration := directRegistration(name, register)
	registration.feedIndependent = true
	return registration
}

func withSkipUnless(registration domainRegistration, available func() bool) domainRegistration {
	registration.skipIf = func() bool { return !available() }
	return registration
}
