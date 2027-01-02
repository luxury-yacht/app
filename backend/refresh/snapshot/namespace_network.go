package snapshot

import (
	"context"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/querypage"
	"github.com/luxury-yacht/app/backend/resources/backendtlspolicy"
	"github.com/luxury-yacht/app/backend/resources/endpointslice"
	"github.com/luxury-yacht/app/backend/resources/gateway"
	"github.com/luxury-yacht/app/backend/resources/grpcroute"
	"github.com/luxury-yacht/app/backend/resources/httproute"
	"github.com/luxury-yacht/app/backend/resources/ingress"
	"github.com/luxury-yacht/app/backend/resources/listenerset"
	"github.com/luxury-yacht/app/backend/resources/networkpolicy"
	"github.com/luxury-yacht/app/backend/resources/referencegrant"
	"github.com/luxury-yacht/app/backend/resources/service"
	"github.com/luxury-yacht/app/backend/resources/tlsroute"
)

const (
	namespaceNetworkDomainName       = "namespace-network"
	errNamespaceNetworkScopeRequired = "namespace scope is required"
	namespaceNetworkDiscoveryGroup   = "discovery.k8s.io"
)

type networkSource interface {
	Snapshot(namespace string) ingest.Counts
	ReadPublication(gvr schema.GroupVersionResource, copySinks func()) uint64
}

// NamespaceNetworkBuilder serves maintained rows joined with the same
// per-Service counts Attention consumes.
type NamespaceNetworkBuilder struct {
	networkIngest         networkSource
	includeServices       bool
	includeEndpointSlices bool

	available kindAvailability
	// maintained holds ALL the domain's OWN-rows (NetworkSummary), each kind's Table half
	// fed by its GVR's ingest Sink. Build reads every own-row from it (scope + allowed-kind
	// filtered) and re-joins the EndpointSlice endpoint count onto Service rows at serve. nil in
	// a unit test with no store wired, in which case no own-rows are served (the SAME no-fallback
	// contract nodes/workloads use; tests seed the store via the Sink).
	maintained *typedMaintainedStore[NetworkSummary]
}

// NamespaceNetworkSnapshot payload for the network tab.
type NamespaceNetworkSnapshot struct {
	ClusterMeta
	ResourceQueryEnvelope
	Rows []NetworkSummary `json:"rows"`
}

func namespaceNetworkQueryCapabilities() ResourceQueryCapabilities {
	return newTypedResourceCapabilities(
		[]string{"name", "kind", "namespace", "context", "network", "age"},
		[]string{"kinds", "namespaces"},
		[]string{"kind", "name", "namespace", "context", "network", "summary"},
		[]string{service.Identity.Kind, ingress.Identity.Kind, endpointslice.Identity.Kind, networkpolicy.Identity.Kind, gateway.Identity.Kind, httproute.Identity.Kind, grpcroute.Identity.Kind, tlsroute.Identity.Kind, listenerset.Identity.Kind, referencegrant.Identity.Kind, backendtlspolicy.Identity.Kind},
	)
}

// networkQuerypageSchema derives the querypage Schema for the network table from its
// typed-table adapter (reusing the adapter's exact sort encoder + row key), so the
// engine orders rows byte-identically to the live executor.
func networkQuerypageSchema() querypage.Schema[NetworkSummary] {
	return querypageSchemaFromAdapter(networkTableQueryAdapter(), namespaceNetworkQueryCapabilities().SortableFields)
}

// NetworkSummary lives in the streamrows leaf so the kind packages can build it;
// this alias keeps the snapshot-side name and wire JSON unchanged.
type NetworkSummary = streamrows.NetworkSummary

// RegisterNamespaceNetworkDomain registers the network domain.
//
// Every network kind is an owned-reflector ingest kind, so each kind's projected
// OWN-row (its Table-half NetworkSummary) is fed into one maintained store from
// its ingest Sink. Service and EndpointSlice are bespoke (no
// streamspec.Descriptor), so feedMaintainedFromIngest (which loops
// StreamDescriptors) cannot reach them and they are wired explicitly here;
// Ingress, NetworkPolicy, and the Gateway API kinds are stream-backed and fed by
// feedMaintainedFromIngest. Build serves every own-row from the one store and
// re-joins the EndpointSlice endpoint count onto Service rows at serve. The
// per-kind include flags gate which kinds the request may read. When
// ingestManager is nil (a unit test) the store has no feed.
func RegisterNamespaceNetworkDomain(
	reg *domain.Registry,
	allowed domainpermissions.AllowedResources,
	clusterMeta ClusterMeta,
	ingestManager *ingest.IngestManager,
	endpoints *ingest.CountView,
	bell doorbell.Bell,
) error {
	available := ingestAvailability(allowed, namespaceNetworkDomainName, ingestManager)

	// One store holds ALL the domain's own-rows. Each kind's bundle sink is scoped
	// to its kind, so one kind's relist replaces only that kind's rows. The sinks
	// are registered BEFORE the ingest manager starts (this runs during
	// registration), so the snapshot sync gate guarantees the store is populated
	// before the first Build serves from it.
	maintained := newTypedMaintainedStore(clusterMeta, networkQuerypageSchema(), networkTableQueryAdapter())
	if ingestManager != nil {
		for _, nk := range []struct {
			GVR  schema.GroupVersionResource
			Kind string
		}{
			{ServiceGVR, service.Identity.Kind},
			{EndpointSliceGVR, endpointslice.Identity.Kind},
		} {
			ingestManager.AddBundleSink(nk.GVR, maintained.sinkFor(nk.Kind, namespacedRowPublication(maintained, namespaceNetworkDomainName, bell)))
		}
	}
	feedMaintainedFromIngest(maintained, namespaceNetworkDomainName, ingestManager, bell, rowDerivation[NetworkSummary]{})
	reg.RegisterMaintainedStore(namespaceNetworkDomainName, maintained) // spill/restore across Cold/re-warm

	builder := &NamespaceNetworkBuilder{
		includeServices:       allowed.Allows("", "services"),
		includeEndpointSlices: allowed.Allows(namespaceNetworkDiscoveryGroup, "endpointslices"),

		available:  available,
		maintained: maintained,
	}
	if ingestManager != nil && endpoints != nil && builder.includeEndpointSlices {
		builder.networkIngest = indexedSource{ingestManager, endpoints}
	}
	return reg.Register(refresh.DomainConfig{
		Name:          namespaceNetworkDomainName,
		BuildSnapshot: builder.Build,
	})
}

// Build gathers services, endpoint slices, and every descriptor-driven network
// kind for the namespace.
func (b *NamespaceNetworkBuilder) Build(ctx context.Context, scope string) (*refresh.Snapshot, error) {
	meta := ClusterMetaFromContext(ctx)
	clusterID, trimmed := refresh.SplitClusterScope(scope)
	baseScope, query, err := parseTypedTableQueryScope(clusterID, strings.TrimSpace(trimmed), namespaceNetworkDomainName, "")
	if err != nil {
		return nil, err
	}
	parsedScope, err := parseNamespaceSnapshotScope(namespaceNetworkDomainName, clusterID, baseScope, errNamespaceNetworkScopeRequired)
	if err != nil {
		return nil, err
	}
	namespace := parsedScope.Namespace

	sources := withTypedTableResourceReadiness(ctx, namespaceNetworkDomainName, []typedTableResourceSource{
		{Kind: service.Identity.Kind, Group: ServiceGVR.Group, Resource: ServiceGVR.Resource, State: typedTableSourceState(b.includeServices)},
		{Kind: endpointslice.Identity.Kind, Group: EndpointSliceGVR.Group, Resource: EndpointSliceGVR.Resource, State: typedTableSourceState(b.includeEndpointSlices), QueryKinds: []string{endpointslice.Identity.Kind, service.Identity.Kind}},
	})
	sources = append(sources, collectDescriptorSources(ctx, namespaceNetworkDomainName, b.available)...)
	resources, version := b.rows(ctx, namespace, sources)
	sortNetworkSummaries(resources)

	issues := typedTableQueryResourceIssues(ctx, namespaceNetworkDomainName, query, sources)
	resolved := resolveTypedSnapshotPageViaStore(
		namespaceNetworkDomainName,
		resources,
		query,
		networkTableQueryAdapter(),
		networkQuerypageSchema(),
		newTypedSnapshotPageConfig(
			capabilitiesWithAvailableKinds(namespaceNetworkQueryCapabilities(), sources),
			config.SnapshotNamespaceNetworkEntryLimit,
			"network resources",
			func(resource NetworkSummary) string { return resource.Ref.Kind },
			issues,
		),
	)

	return &refresh.Snapshot{
		Domain:  namespaceNetworkDomainName,
		Scope:   refresh.JoinClusterScope(clusterID, strings.TrimSpace(trimmed)),
		Version: version,
		Payload: NamespaceNetworkSnapshot{
			ClusterMeta:           meta,
			ResourceQueryEnvelope: resolved.Envelope,
			Rows:                  resolved.Rows,
		},
		Stats: resolved.Stats,
	}, nil
}

// A single visibility decision governs an EndpointSlice row and its
// contribution to the owning Service, including a retained row after denial.
func (b *NamespaceNetworkBuilder) rows(ctx context.Context, namespace string, sources []typedTableResourceSource) ([]NetworkSummary, uint64) {
	if b.maintained == nil {
		return nil, 0
	}
	visible := tableVisibility(ctx, namespaceNetworkDomainName, sources)
	rows, endpoints, version := b.snapshotRows(namespace)
	result := b.maintained.filterRows(rows, namespace, visible)
	for i, row := range result {
		ref := row.Ref
		if ref.Kind == service.Identity.Kind && visible(endpointslice.Identity.Kind, ref.Namespace) {
			result[i] = reaggregateServiceSummary(row, endpoints[ref.Namespace][ref.Name])
		}
	}
	return result, version
}

// EndpointSlice feeds both the count view and the table. Copy them under
// the source lock, then release it before filtering, joining and sorting.
func (b *NamespaceNetworkBuilder) snapshotRows(namespace string) ([]NetworkSummary, ingest.Counts, uint64) {
	if b.networkIngest == nil {
		rows, version := b.maintained.snapshotRows()
		return rows, nil, version
	}
	var rows []NetworkSummary
	var endpoints ingest.Counts
	var version uint64
	endpointVersion := b.networkIngest.ReadPublication(EndpointSliceGVR, func() {
		endpoints = b.networkIngest.Snapshot(namespace)
		rows, version = b.maintained.snapshotRows()
	})
	return rows, endpoints, version + endpointVersion
}

func sortNetworkSummaries(resources []NetworkSummary) {
	sort.SliceStable(resources, func(i, j int) bool {
		if resources[i].Ref.Namespace != resources[j].Ref.Namespace {
			return resources[i].Ref.Namespace < resources[j].Ref.Namespace
		}
		if resources[i].Ref.Name != resources[j].Ref.Name {
			return resources[i].Ref.Name < resources[j].Ref.Name
		}
		return resources[i].Ref.Kind < resources[j].Ref.Kind
	})
}
