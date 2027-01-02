// Package domainpermissions owns the shared refresh-domain resource contracts
// used by runtime permission checks, registration gates, and resource streams.
package domainpermissions

import (
	"github.com/luxury-yacht/app/backend/kind/kindregistry"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/resourcekind"
	admissionpkg "github.com/luxury-yacht/app/backend/resources/admission"
	"github.com/luxury-yacht/app/backend/resources/backendtlspolicy"
	"github.com/luxury-yacht/app/backend/resources/clusterrole"
	"github.com/luxury-yacht/app/backend/resources/clusterrolebinding"
	"github.com/luxury-yacht/app/backend/resources/configmap"
	"github.com/luxury-yacht/app/backend/resources/cronjob"
	"github.com/luxury-yacht/app/backend/resources/daemonset"
	"github.com/luxury-yacht/app/backend/resources/deployment"
	"github.com/luxury-yacht/app/backend/resources/endpointslice"
	"github.com/luxury-yacht/app/backend/resources/events"
	gatewaypkg "github.com/luxury-yacht/app/backend/resources/gateway"
	"github.com/luxury-yacht/app/backend/resources/gatewayclass"
	"github.com/luxury-yacht/app/backend/resources/grpcroute"
	"github.com/luxury-yacht/app/backend/resources/hpa"
	"github.com/luxury-yacht/app/backend/resources/httproute"
	"github.com/luxury-yacht/app/backend/resources/ingress"
	"github.com/luxury-yacht/app/backend/resources/ingressclass"
	"github.com/luxury-yacht/app/backend/resources/job"
	"github.com/luxury-yacht/app/backend/resources/limitrange"
	"github.com/luxury-yacht/app/backend/resources/listenerset"
	"github.com/luxury-yacht/app/backend/resources/namespaces"
	"github.com/luxury-yacht/app/backend/resources/networkpolicy"
	"github.com/luxury-yacht/app/backend/resources/nodes"
	"github.com/luxury-yacht/app/backend/resources/persistentvolume"
	"github.com/luxury-yacht/app/backend/resources/persistentvolumeclaim"
	"github.com/luxury-yacht/app/backend/resources/poddisruptionbudget"
	"github.com/luxury-yacht/app/backend/resources/pods"
	"github.com/luxury-yacht/app/backend/resources/referencegrant"
	"github.com/luxury-yacht/app/backend/resources/replicaset"
	"github.com/luxury-yacht/app/backend/resources/resourcequota"
	"github.com/luxury-yacht/app/backend/resources/role"
	"github.com/luxury-yacht/app/backend/resources/rolebinding"
	secretpkg "github.com/luxury-yacht/app/backend/resources/secret"
	"github.com/luxury-yacht/app/backend/resources/service"
	"github.com/luxury-yacht/app/backend/resources/serviceaccount"
	"github.com/luxury-yacht/app/backend/resources/statefulset"
	"github.com/luxury-yacht/app/backend/resources/storageclass"
	"github.com/luxury-yacht/app/backend/resources/tlsroute"
)

// Mode describes how a domain's runtime permission requirements are evaluated.
type Mode string

const (
	ModeAll      Mode = "all"
	ModeAny      Mode = "any"
	ModeOptional Mode = "optional"
)

// Policy is the shared permission contract for one refresh domain. Runtime
// requirements gate snapshot reads; optional requirements are read sources the
// domain does not require, checked per read without gating it; stream
// requirements describe resources that resource streams must be able to list
// and watch.
type Policy struct {
	Partitions    permissions.PartitionAccess
	OptionalWatch bool
	Domain        string
	Mode          Mode
	Reason        string
	Runtime       []permissions.ResourceRequirement
	Optional      []permissions.ResourceRequirement
	Stream        []permissions.ResourceRequirement
}

// Resource describes one Kubernetes resource used by a refresh domain. Group
// and Resource drive permission requirements; Version and Kind let resource
// stream projection descriptors reuse the same domain composition.
type Resource struct {
	Group    string
	Version  string
	Kind     string
	Resource string
}

// Composition is the Kubernetes resource composition for one refresh domain
// before it is converted into verb-specific permission requirements.
type Composition struct {
	Partitions permissions.PartitionAccess
	// A LIST can supply this domain directly. Retained rows additionally
	// need a confirmed WATCH in the same partition.
	OptionalWatch bool
	Domain        string
	Mode          Mode
	Reason        string
	Runtime       []Resource
	// Optional resources are read sources the domain does not require: each is
	// checked per read and reported in AllowedResources, but never denies the
	// domain or holds its feed readiness.
	Optional []Resource
	Stream   []Resource
}

// Compositions returns the shared resource composition for refresh domains.
func Compositions() []Composition {
	result := make([]Composition, 0, len(policySpecs))
	for _, spec := range policySpecs {
		spec.Runtime = copyResources(spec.Runtime)
		spec.Optional = copyResources(spec.Optional)
		spec.Stream = copyResources(spec.Stream)
		result = append(result, spec)
	}
	return result
}

// CompositionByDomain returns the resource composition keyed by domain.
func CompositionByDomain() map[string]Composition {
	result := make(map[string]Composition, len(policySpecs))
	for _, composition := range Compositions() {
		result[composition.Domain] = composition
	}
	return result
}

// StreamDomains returns the domains with resource-stream list/watch resources.
func StreamDomains() []string {
	result := make([]string, 0, len(policySpecs))
	for _, spec := range policySpecs {
		if len(spec.Stream) == 0 {
			continue
		}
		result = append(result, spec.Domain)
	}
	return result
}

// RuntimePoliciesByDomain returns the runtime permission policies keyed by domain.
func RuntimePoliciesByDomain() map[string]Policy {
	result := make(map[string]Policy)
	for _, policy := range buildPolicies() {
		if len(policy.Runtime) == 0 {
			continue
		}
		result[policy.Domain] = copyPolicy(policy)
	}
	return result
}

// StreamRequirementsByDomain returns the resource stream list/watch contract keyed by domain.
func StreamRequirementsByDomain() map[string][]permissions.ResourceRequirement {
	result := make(map[string][]permissions.ResourceRequirement)
	for _, policy := range buildPolicies() {
		if len(policy.Stream) == 0 {
			continue
		}
		result[policy.Domain] = append([]permissions.ResourceRequirement(nil), policy.Stream...)
	}
	return result
}

// PartitionResources lists the sources whose domains need exact namespace
// decisions for both live reads and generation revalidation.
func PartitionResources() map[string]bool {
	resources := make(map[string]bool)
	for _, spec := range policySpecs {
		if spec.Partitions == permissions.Unpartitioned {
			continue
		}
		for _, group := range [][]Resource{spec.Runtime, spec.Optional} {
			for _, r := range group {
				resources[permissions.ResourceKey(r.Group, r.Resource)] = true
			}
		}
	}
	return resources
}

// PreflightRequirements returns the full domain permission set used to warm the
// permission cache before registration and runtime checks.
func PreflightRequirements() []permissions.ResourceRequirement {
	var reqs []permissions.ResourceRequirement
	seen := make(map[string]struct{})
	add := func(req permissions.ResourceRequirement) {
		key := permissions.RequirementKey(req)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		reqs = append(reqs, req)
	}
	for _, policy := range buildPolicies() {
		for _, req := range policy.Runtime {
			add(req)
		}
		for _, req := range policy.Optional {
			add(req)
		}
		for _, req := range policy.Stream {
			add(req)
		}
	}
	return reqs
}

func buildPolicies() []Policy {
	result := make([]Policy, 0, len(policySpecs))
	for _, spec := range policySpecs {
		result = append(result, Policy{
			Partitions:    spec.Partitions,
			OptionalWatch: spec.OptionalWatch,
			Domain:        spec.Domain,
			Mode:          spec.Mode,
			Reason:        spec.Reason,
			Runtime:       listRequirements(spec.Runtime),
			Optional:      listRequirements(spec.Optional),
			Stream:        listWatchRequirements(spec.Stream),
		})
	}
	return result
}

func copyPolicy(policy Policy) Policy {
	policy.Runtime = append([]permissions.ResourceRequirement(nil), policy.Runtime...)
	policy.Optional = append([]permissions.ResourceRequirement(nil), policy.Optional...)
	policy.Stream = append([]permissions.ResourceRequirement(nil), policy.Stream...)
	return policy
}

func copyResources(src []Resource) []Resource {
	return append([]Resource(nil), src...)
}

func listRequirements(resources []Resource) []permissions.ResourceRequirement {
	result := make([]permissions.ResourceRequirement, 0, len(resources))
	for _, resource := range resources {
		result = append(result, permissions.ListRequirement(resource.Group, resource.Resource))
	}
	return result
}

func listWatchRequirements(resources []Resource) []permissions.ResourceRequirement {
	result := make([]permissions.ResourceRequirement, 0, len(resources)*2)
	for _, resource := range resources {
		result = append(result,
			permissions.ListRequirement(resource.Group, resource.Resource),
			permissions.WatchRequirement(resource.Group, resource.Resource),
		)
	}
	return result
}

// objectMapResources is every kind the object map collects, from the kind
// registry, so the domain's permission policy cannot drift from its collectors.
func objectMapResources() []Resource {
	identities := kindregistry.ObjectMapIdentities()
	out := make([]Resource, 0, len(identities))
	for _, id := range identities {
		out = append(out, fromIdentity(id))
	}
	return out
}

// fromIdentity builds a domain Resource from a kind package's canonical Identity,
// so a domain composition references each kind (e.g. deployment.Identity) instead
// of re-spelling its group/version/kind/resource.
func fromIdentity(id resourcekind.Identity) Resource {
	return Resource{
		Group:    id.Group,
		Version:  id.Version,
		Kind:     id.Kind,
		Resource: id.Resource,
	}
}

var policySpecs = []Composition{
	{
		Domain:  "namespaces",
		Mode:    ModeAll,
		Runtime: []Resource{fromIdentity(namespaces.Identity)},
	},
	{
		Domain:     "namespace-workloads",
		Partitions: permissions.PartitionListWatch,
		Optional:   []Resource{fromIdentity(hpa.Identity), fromIdentity(replicaset.Identity)},
		Mode:       ModeAny,
		Reason:     "workload resources",
		Runtime: []Resource{
			fromIdentity(pods.Identity),
			fromIdentity(deployment.Identity),
			fromIdentity(statefulset.Identity),
			fromIdentity(daemonset.Identity),
			fromIdentity(job.Identity),
			fromIdentity(cronjob.Identity),
		},
		Stream: []Resource{
			fromIdentity(pods.Identity),
			fromIdentity(replicaset.Identity),
			fromIdentity(deployment.Identity),
			fromIdentity(statefulset.Identity),
			fromIdentity(daemonset.Identity),
			fromIdentity(job.Identity),
			fromIdentity(cronjob.Identity),
			fromIdentity(hpa.Identity),
		},
	},
	{
		Domain:     "namespace-config",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "core/configmaps,secrets",
		Runtime:    []Resource{fromIdentity(configmap.Identity), fromIdentity(secretpkg.Identity)},
		Stream:     []Resource{fromIdentity(configmap.Identity), fromIdentity(secretpkg.Identity)},
	},
	{
		Domain:     "namespace-network",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "network resources",
		Runtime: []Resource{
			fromIdentity(service.Identity),
			fromIdentity(endpointslice.Identity),
			fromIdentity(ingress.Identity),
			fromIdentity(networkpolicy.Identity),
			fromIdentity(gatewaypkg.Identity),
			fromIdentity(httproute.Identity),
			fromIdentity(grpcroute.Identity),
			fromIdentity(tlsroute.Identity),
			fromIdentity(listenerset.Identity),
			fromIdentity(referencegrant.Identity),
			fromIdentity(backendtlspolicy.Identity),
		},
		Stream: []Resource{
			fromIdentity(service.Identity),
			fromIdentity(endpointslice.Identity),
			fromIdentity(ingress.Identity),
			fromIdentity(networkpolicy.Identity),
			fromIdentity(gatewaypkg.Identity),
			fromIdentity(httproute.Identity),
			fromIdentity(grpcroute.Identity),
			fromIdentity(tlsroute.Identity),
			fromIdentity(listenerset.Identity),
			fromIdentity(referencegrant.Identity),
			fromIdentity(backendtlspolicy.Identity),
		},
	},
	{
		Domain:     "namespace-storage",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAll,
		Runtime:    []Resource{fromIdentity(persistentvolumeclaim.Identity)},
		Stream:     []Resource{fromIdentity(persistentvolumeclaim.Identity)},
	},
	{
		Domain:     "namespace-autoscaling",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAll,
		Runtime:    []Resource{fromIdentity(hpa.Identity)},
		Stream:     []Resource{fromIdentity(hpa.Identity)},
	},
	{
		Domain:     "namespace-quotas",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "quota resources",
		Runtime: []Resource{
			fromIdentity(resourcequota.Identity),
			fromIdentity(limitrange.Identity),
			fromIdentity(poddisruptionbudget.Identity),
		},
		Stream: []Resource{
			fromIdentity(resourcequota.Identity),
			fromIdentity(limitrange.Identity),
			fromIdentity(poddisruptionbudget.Identity),
		},
	},
	{
		Domain:     "namespace-rbac",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "rbac.authorization.k8s.io/roles,rolebindings,serviceaccounts",
		Runtime: []Resource{
			fromIdentity(role.Identity),
			fromIdentity(rolebinding.Identity),
			fromIdentity(serviceaccount.Identity),
		},
		Stream: []Resource{
			fromIdentity(role.Identity),
			fromIdentity(rolebinding.Identity),
			fromIdentity(serviceaccount.Identity),
		},
	},
	{
		Domain:     "namespace-helm",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAll,
		Runtime:    []Resource{fromIdentity(secretpkg.Identity)},
		// Runtime Helm list operations are secret-backed in the normal Helm
		// storage path. Streams also watch ConfigMaps so configmap-backed Helm
		// release storage can trigger namespace-level resyncs when permitted.
		Stream: []Resource{fromIdentity(secretpkg.Identity), fromIdentity(configmap.Identity)},
	},
	{
		Domain:     "namespace-events",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAll,
		Runtime:    []Resource{fromIdentity(events.Identity)},
	},
	{
		Domain:     "pods",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAll,
		Runtime:    []Resource{fromIdentity(pods.Identity)},
		Optional:   []Resource{fromIdentity(replicaset.Identity), fromIdentity(job.Identity)},
		Stream:     []Resource{fromIdentity(pods.Identity)},
	},
	{
		Domain:     "nodes",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAll,
		Runtime:    []Resource{fromIdentity(nodes.Identity)},
		// Each node's pod counts come from pods; without them the table is partial.
		Optional: []Resource{fromIdentity(pods.Identity)},
		Stream:   []Resource{fromIdentity(nodes.Identity)},
	},
	{
		// ModeAny: the overview stays useful for identities without node access
		// (issue #244 — the standard view role has pods+namespaces but no nodes).
		// The builder marks the denied sources in the payload instead of the
		// domain failing outright.
		Domain:     "cluster-overview",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "Cluster Overview requires access to nodes, pods, or namespaces",
		Runtime: []Resource{
			fromIdentity(nodes.Identity),
			fromIdentity(pods.Identity),
			fromIdentity(namespaces.Identity),
		},
		Optional: []Resource{
			fromIdentity(deployment.Identity), fromIdentity(statefulset.Identity),
			fromIdentity(daemonset.Identity), fromIdentity(cronjob.Identity),
			fromIdentity(events.Identity), fromIdentity(replicaset.Identity),
		},
	},
	{
		Domain:     "cluster-attention",
		Partitions: permissions.PartitionListWatch,
		// Attention's catalog source owns RBAC for its open discovery set.
		// These fixed sources add operational health when readable but must
		// never gate catalog-backed findings.
		Mode:   ModeOptional,
		Reason: "optional attention health resources",
		Runtime: []Resource{
			fromIdentity(service.Identity),
			fromIdentity(endpointslice.Identity),
			fromIdentity(pods.Identity),
			fromIdentity(deployment.Identity),
			fromIdentity(statefulset.Identity),
			fromIdentity(daemonset.Identity),
			fromIdentity(job.Identity),
			fromIdentity(cronjob.Identity),
			fromIdentity(nodes.Identity),
			fromIdentity(events.Identity),
		},
	},
	{
		// ModeAny: each readable source adds its findings. Namespaces only set
		// Security levels; without them every namespace is held to baseline.
		// Services and budgets only feed the join checks, which are skipped
		// without them.
		Domain:     "cluster-best-practices",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "best practices sources",
		Runtime: []Resource{
			fromIdentity(pods.Identity),
			fromIdentity(deployment.Identity),
			fromIdentity(statefulset.Identity),
			fromIdentity(daemonset.Identity),
			fromIdentity(job.Identity),
			fromIdentity(cronjob.Identity),
			fromIdentity(namespaces.Identity),
			fromIdentity(service.Identity),
			fromIdentity(poddisruptionbudget.Identity),
		},
	},
	{
		Domain:     "cluster-identities",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "identity source bindings",
		Runtime:    []Resource{fromIdentity(rolebinding.Identity), fromIdentity(clusterrolebinding.Identity)},
	},
	{
		Domain:     "cluster-rbac",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "rbac.authorization.k8s.io",
		Runtime:    []Resource{fromIdentity(clusterrole.Identity), fromIdentity(clusterrolebinding.Identity)},
		Stream:     []Resource{fromIdentity(clusterrole.Identity), fromIdentity(clusterrolebinding.Identity)},
	},
	{
		Domain:     "cluster-storage",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAll,
		Runtime:    []Resource{fromIdentity(persistentvolume.Identity)},
		Stream:     []Resource{fromIdentity(persistentvolume.Identity)},
	},
	{
		Domain:     "cluster-config",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "cluster configuration resources",
		Runtime: []Resource{
			fromIdentity(storageclass.Identity),
			fromIdentity(ingressclass.Identity),
			fromIdentity(gatewayclass.Identity),
			fromIdentity(admissionpkg.ValidatingIdentity),
			fromIdentity(admissionpkg.MutatingIdentity),
		},
		Stream: []Resource{
			fromIdentity(storageclass.Identity),
			fromIdentity(ingressclass.Identity),
			fromIdentity(gatewayclass.Identity),
			fromIdentity(admissionpkg.ValidatingIdentity),
			fromIdentity(admissionpkg.MutatingIdentity),
		},
	},
	{
		Domain:     "cluster-events",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAll,
		Runtime:    []Resource{fromIdentity(events.Identity)},
	},
	{
		Domain:        "object-events",
		Partitions:    permissions.PartitionList,
		OptionalWatch: true,
		Mode:          ModeAll,
		Runtime:       []Resource{fromIdentity(events.Identity)},
	},
	{
		Domain:     "object-map",
		Partitions: permissions.PartitionListWatch,
		Mode:       ModeAny,
		Reason:     "object map resources",
		Runtime:    objectMapResources(),
	},
}
