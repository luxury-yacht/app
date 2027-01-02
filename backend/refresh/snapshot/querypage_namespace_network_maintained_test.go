package snapshot

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/cache"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/luxury-yacht/app/backend/kind/kindregistry"
	"github.com/luxury-yacht/app/backend/kind/streamspec"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/service"
)

type changingNetworkSource struct {
	networkSource
	onRead func()
}

func (s changingNetworkSource) Snapshot(namespace string) ingest.Counts {
	s.onRead()
	return s.networkSource.Snapshot(namespace)
}

// A watch add publishes the Service count before notifying the table sink.
// A page racing that add must return both changes or neither, with the
// corresponding object clock for an export that spans several pages.
func TestNetworkPagePublishesEndpointCountAndSliceTogether(t *testing.T) {
	t.Parallel()
	meta := testClusterMeta()
	manager := ingestManagerForTest(t)
	require.True(t, manager.RegisterReflector(EndpointSliceGVR, EndpointSliceGVK, NewEndpointSliceIngestProjector(meta), false))
	views, err := RegisterRelationshipViews(manager, meta.ClusterID)
	require.NoError(t, err)
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team", ResourceVersion: "1"}}
	builder := &NamespaceNetworkBuilder{networkIngest: newFakeNetworkIngestSource(meta, svc), includeServices: true, includeEndpointSlices: true}
	seedNetworkMaintained(builder, meta, networkCollectIndexer(networkIndexers{}))
	require.True(t, manager.AddBundleSink(EndpointSliceGVR, unpublishedSink(builder.maintained, "EndpointSlice")))
	source := indexedSource{manager, views.ServiceEndpoints}
	builder.networkIngest = source
	read := func() *refresh.Snapshot {
		t.Helper()
		page, err := builder.Build(WithClusterMeta(t.Context(), meta), meta.ClusterID+"|namespace:team?limit=10")
		require.NoError(t, err)
		return page
	}
	before := read()
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Name: "web-a", Namespace: "team", ResourceVersion: "2", Labels: map[string]string{discoveryv1.LabelServiceName: "web"}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.1.0.1"}, Conditions: discoveryv1.EndpointConditions{Ready: new(true)}}},
	}
	counted, resume := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	views.ServiceEndpoints.Observe(func(string, string) {
		close(counted)
		<-resume
	})
	store := manager.StoreFor(EndpointSliceGVR)
	builder.networkIngest = changingNetworkSource{source, func() {
		go func() { done <- store.Add(slice) }()
		// An in-progress read can hold the watch back until its copy is complete.
		select {
		case <-counted:
		case <-time.After(50 * time.Millisecond):
		}
	}}
	during := read()
	close(resume)
	require.NoError(t, <-done)
	builder.networkIngest = source
	after := read()
	require.Greater(t, after.Version, before.Version)
	require.Len(t, before.Payload.(NamespaceNetworkSnapshot).Rows, 1)
	rows := after.Payload.(NamespaceNetworkSnapshot).Rows
	require.Len(t, rows, 2)
	web, ok := findNetworkSummary(rows, "Service", "web")
	require.True(t, ok)
	require.Contains(t, resourcemodel.DetailSegmentsText(web.Details), "Endpoints: 1")
	published := map[uint64]any{before.Version: before.Payload, after.Version: after.Payload}
	require.Equal(t, published[during.Version], during.Payload)
}

func TestNetworkWithoutEndpointCountsStillServesServices(t *testing.T) {
	meta := testClusterMeta()
	manager := ingestManagerForTest(t)
	require.True(t, manager.RegisterReflector(ServiceGVR, ServiceGVK, NewServiceIngestProjector(meta), false))
	reg := domain.New()
	allowed := domainpermissions.AllowedResources{permissions.ResourceKey("", "services"): true}
	require.NoError(t, RegisterNamespaceNetworkDomain(reg, allowed, meta, manager, nil, nil))
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team", ResourceVersion: "1"}}
	require.NoError(t, manager.StoreFor(ServiceGVR).Add(svc))
	page, err := reg.Build(WithClusterMeta(t.Context(), meta), namespaceNetworkDomainName, meta.ClusterID+"|namespace:team?limit=10&kinds=Service")
	require.NoError(t, err)
	result := page.Payload.(NamespaceNetworkSnapshot)
	require.Len(t, result.Rows, 1)
	require.Equal(t, "web", result.Rows[0].Ref.Name)
	require.False(t, result.TotalIsExact)
}

// A Service can disappear while the table reads its EndpointSlice counts.
// Two export pages with the same object clock must see the same Services.
func TestNetworkPageKeepsTheServiceClockDuringAnEndpointJoin(t *testing.T) {
	meta := testClusterMeta()
	ctx := WithClusterMeta(t.Context(), meta)
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team", ResourceVersion: "1"}}
	source := newFakeNetworkIngestSource(meta, svc)
	builder := &NamespaceNetworkBuilder{networkIngest: source, includeServices: true, includeEndpointSlices: true}
	seedNetworkMaintained(builder, meta, networkCollectIndexer(networkIndexers{}))
	read := func() (int, uint64) {
		t.Helper()
		page, err := builder.Build(ctx, meta.ClusterID+"|namespace:team?limit=10")
		require.NoError(t, err)
		return len(page.Payload.(NamespaceNetworkSnapshot).Rows), page.Version
	}
	before, old := read()
	require.Equal(t, 1, before)
	builder.networkIngest = changingNetworkSource{source, func() {
		unpublishedSink(builder.maintained, "Service").DeleteBundle(source.bundles[ServiceGVR][0])
	}}
	during, current := read()
	builder.networkIngest = source
	after, next := read()
	require.Zero(t, after)
	require.Greater(t, next, old)
	published := map[uint64]int{old: before, next: after}
	require.Contains(t, published, current)
	require.Equal(t, published[current], during)
}

// seedNetworkMaintained wires a fresh Sink-fed maintained store onto the builder and feeds it
// the domain's OWN-rows the builder's own test sources carry — exactly the production wiring:
//
//   - the Service/EndpointSlice/Ingress/NetworkPolicy Table-half NetworkSummary rows are
//     delivered to the store's Sink from the builder's fake ingest source;
//   - the Gateway API kinds' rows are delivered to the SAME Sink as their descriptor StreamRow
//     projection, which is the Table half their owned reflectors produce in production
//     (RegisterNamespaceNetworkDomain's feedMaintainedFromIngest).
//
// After seeding, Build serves every own-row from the store and re-joins the EndpointSlice
// endpoint count onto Service rows at serve. meta stamps the store's cluster identity (the rows
// carry their own ClusterMeta from the projector / StreamRow).
func seedNetworkMaintained(b *NamespaceNetworkBuilder, meta ClusterMeta, indexerFor func(streamspec.Descriptor) cache.Indexer) {
	b.maintained = newTypedMaintainedStore(meta, networkQuerypageSchema(), networkTableQueryAdapter())
	sink := unpublishedSink(b.maintained, "")
	if src, ok := b.networkIngest.(fakeNetworkIngestSource); ok {
		for _, gvr := range []schema.GroupVersionResource{ServiceGVR, EndpointSliceGVR, IngressGVR, NetworkPolicyGVR} {
			for _, raw := range src.Rows(gvr) {
				bundle, ok := raw.(ingest.Bundle)
				if !ok {
					continue
				}
				if row, ok := bundle.Table.(NetworkSummary); ok {
					sink.Upsert(row)
				}
			}
		}
	}
	for _, d := range kindregistry.StreamDescriptorsForDomain(namespaceNetworkDomainName) {
		indexer := indexerFor(d)
		if indexer == nil {
			continue
		}
		for _, obj := range indexer.List() {
			sink.Upsert(d.StreamRow(meta, obj.(metav1.Object)))
		}
	}
}

func TestNamespaceNetworkMaintainedGatewayRowsRespectCurrentAccess(t *testing.T) {
	meta := testClusterMeta()
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"}}
	route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: "default"}}
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	require.NoError(t, indexer.Add(route))
	indexers := networkCollectIndexer(networkIndexers{httproute: indexer})
	builder := &NamespaceNetworkBuilder{
		networkIngest:   newFakeNetworkIngestSource(meta, svc),
		includeServices: true,
		available:       availableFromIndexers(indexers),
	}
	seedNetworkMaintained(builder, meta, indexers)
	routeKey := permissions.ResourceKey("gateway.networking.k8s.io", "httproutes")
	allowed := domainpermissions.AllowedResources{permissions.ResourceKey("", "services"): true, routeKey: true}
	ctx := domainpermissions.WithAllowedResources(WithClusterMeta(context.Background(), meta), namespaceNetworkDomainName, allowed)
	for _, suffix := range []string{"", "?sort=name"} {
		t.Run("scope"+suffix, func(t *testing.T) {
			scope := meta.ClusterID + "|namespace:default" + suffix
			read := func(ctx context.Context) NamespaceNetworkSnapshot {
				snap, err := builder.Build(ctx, scope)
				require.NoError(t, err)
				return snap.Payload.(NamespaceNetworkSnapshot)
			}
			require.Len(t, read(ctx).Rows, 2)
			denied := domainpermissions.WithAllowedResources(ctx, namespaceNetworkDomainName, domainpermissions.AllowedResources{
				permissions.ResourceKey("", "services"): true, routeKey: false,
			})
			unavailable := withResourceReadiness(ctx, map[string]refresh.ResourceReadiness{routeKey: refresh.ResourceReadinessUnavailable})
			for _, blocked := range []context.Context{denied, unavailable} {
				payload := read(blocked)
				require.Len(t, payload.Rows, 1, "retained route rows must obey the current source access")
				require.Equal(t, "Service", payload.Rows[0].Ref.Kind)
				require.Equal(t, meta.ClusterID, payload.Rows[0].Ref.ClusterID)
				require.NotContains(t, payload.Capabilities.KindVocabulary, "HTTPRoute")
			}
			// Access recovery can serve the retained route without rebuilding its store.
			require.Len(t, read(ctx).Rows, 2)
		})
	}
}

// TestNamespaceNetworkBuilderMaintainedMatchesIngestSource is the namespace-network maintained-
// store cutover gate: a builder serving every own-row from the Sink-fed maintained
// store — the four cut kinds' Table halves via the Sink plus the uncut Gateway-API rows via
// store.ingest — must produce the byte-identical NamespaceNetworkSnapshot a builder serving the
// same projected rows produces. Both builders are wired identically and seeded from the same
// sources; the gate proves the store holds the same own-rows the projectors/StreamRow emit and
// that the serve-time EndpointSlice re-join is preserved.
func TestNamespaceNetworkBuilderMaintainedMatchesIngestSource(t *testing.T) {
	now := time.Now()
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default", ResourceVersion: "61", CreationTimestamp: metav1.NewTime(now.Add(-30 * time.Minute))},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.1", Ports: []corev1.ServicePort{{Port: 443, Protocol: corev1.ProtocolTCP}}},
	}
	ready := true
	port := int32(443)
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Name: "api-abcde", Namespace: "default", ResourceVersion: "62", CreationTimestamp: metav1.NewTime(now.Add(-29 * time.Minute)), Labels: map[string]string{discoveryv1.LabelServiceName: "api"}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Port: &port}},
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.1.0.1"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}},
	}
	ing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", ResourceVersion: "63", CreationTimestamp: metav1.NewTime(now.Add(-20 * time.Minute))},
		Spec:       networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: "app.example.com"}}},
	}
	hr1 := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: "route-1", Namespace: "default", ResourceVersion: "70", CreationTimestamp: metav1.NewTime(now.Add(-10 * time.Minute))}}
	hr2 := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: "route-2", Namespace: "app", ResourceVersion: "71", CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Minute))}}

	hrIndexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	require.NoError(t, hrIndexer.Add(hr1))
	require.NoError(t, hrIndexer.Add(hr2))

	mk := func() *NamespaceNetworkBuilder {
		indexers := networkCollectIndexer(networkIndexers{
			ingress:   emptyIndexer, // cut kind: sentinel marks it available; rows come from ingest
			httproute: hrIndexer,
		})
		b := &NamespaceNetworkBuilder{
			networkIngest:         newFakeNetworkIngestSource(ClusterMeta{}, svc, slice, ing),
			includeServices:       true,
			includeEndpointSlices: true,

			available: availableFromIndexers(indexers),
		}
		seedNetworkMaintained(b, ClusterMeta{}, indexers)
		return b
	}
	a := mk()
	b := mk()

	scopes := []string{
		"namespace:default",
		"namespace:all",
		"namespace:default?sortField=kind&sortDirection=asc",
		"namespace:all?search=route",
		"namespace:all?kinds=HTTPRoute",
	}
	for _, scope := range scopes {
		as, err := a.Build(context.Background(), scope)
		require.NoError(t, err, "build a %q", scope)
		bs, err := b.Build(context.Background(), scope)
		require.NoError(t, err, "build b %q", scope)
		require.Equal(t,
			as.Payload.(NamespaceNetworkSnapshot),
			bs.Payload.(NamespaceNetworkSnapshot),
			"scope %q: the two Sink-fed builds must be equal", scope)
	}
}

// TestNamespaceNetworkMaintainedEndpointJoinFromStore is the network-specific relationship gate:
// it proves the EndpointSlice service-join stays a SERVE-time cross-kind join after the
// conversion. The Service OWN-row is served FROM THE MAINTAINED STORE (built with nil slices, so
// it carries no "Addresses: N" segment), while the EndpointSlice ready-counts are read FROM THE
// INGEST SOURCE at serve and re-applied by reaggregateServiceSummary — so the served Service row
// must carry the correct "Addresses: 2" for two ready endpoints, byte-identical to the typed path.
func TestNamespaceNetworkMaintainedEndpointJoinFromStore(t *testing.T) {
	now := time.Now()
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default", ResourceVersion: "61", CreationTimestamp: metav1.NewTime(now.Add(-30 * time.Minute))},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.1", Ports: []corev1.ServicePort{{Port: 443, Protocol: corev1.ProtocolTCP}}},
	}
	ready := true
	port := int32(443)
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Name: "api-abcde", Namespace: "default", ResourceVersion: "62", CreationTimestamp: metav1.NewTime(now.Add(-29 * time.Minute)), Labels: map[string]string{discoveryv1.LabelServiceName: "api"}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Port: &port}},
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.1.0.1", "10.1.0.2"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}},
	}

	indexers := networkCollectIndexer(networkIndexers{})
	b := &NamespaceNetworkBuilder{
		networkIngest:         newFakeNetworkIngestSource(ClusterMeta{}, svc, slice),
		includeServices:       true,
		includeEndpointSlices: true,
		available:             availableFromIndexers(indexers),
	}
	seedNetworkMaintained(b, ClusterMeta{}, indexers)

	// Sanity: the Service OWN-row in the store carries NO endpoint-join segment (built with nil
	// slices), so the "Addresses: 2" below can only come from the serve-time ingest join.
	storeRows := b.maintained.rows("default", map[string]bool{service.Identity.Kind: true})
	require.Len(t, storeRows, 1)
	require.NotContains(t, resourcemodel.DetailSegmentsText(storeRows[0].Details), "Endpoints:",
		"the stored Service own-row must not carry the endpoint join; it is applied at serve")

	snap, err := b.Build(context.Background(), "namespace:default")
	require.NoError(t, err)
	payload := snap.Payload.(NamespaceNetworkSnapshot)
	serviceSummary, ok := findNetworkSummary(payload.Rows, "Service", "api")
	require.True(t, ok)
	require.Contains(t, resourcemodel.DetailSegmentsText(serviceSummary.Details), "Endpoints: 2",
		"the served Service row must re-join the two ready endpoints from the ingest source at serve")

	// The retained slice may remain in memory across a permission change.
	// Neither its own row nor the count it contributes may outlive that grant.
	key := permissions.ResourceKey(namespaceNetworkDiscoveryGroup, "endpointslices")
	serviceKey := permissions.ResourceKey("", "services")
	ctx := context.Background()
	for name, blocked := range map[string]context.Context{
		"denied": domainpermissions.WithAllowedResources(ctx, namespaceNetworkDomainName, domainpermissions.AllowedResources{
			serviceKey: true, key: false,
		}),
		"unavailable": withResourceReadiness(ctx, map[string]refresh.ResourceReadiness{key: refresh.ResourceReadinessUnavailable}),
		"other namespace only": domainpermissions.WithAllowedResources(ctx, namespaceNetworkDomainName, domainpermissions.AllowedResources{
			serviceKey: true, key: true, key + "@": true, key + "@other": true,
		}),
	} {
		t.Run(name, func(t *testing.T) {
			page, err := b.Build(blocked, "namespace:default?limit=50")
			require.NoError(t, err)
			rows := page.Payload.(NamespaceNetworkSnapshot).Rows
			require.Len(t, rows, 1)
			require.Equal(t, storeRows[0].Details, rows[0].Details)
		})
	}
	again, err := b.Build(ctx, "namespace:default?limit=50")
	require.NoError(t, err)
	row, ok := findNetworkSummary(again.Payload.(NamespaceNetworkSnapshot).Rows, "Service", "api")
	require.True(t, ok)
	require.Equal(t, serviceSummary.Details, row.Details)
}

// TestNetworkMaintainedStoreSpillRestoreRoundTrip proves the network maintained store — the
// per-cluster store of NetworkSummary OWN-rows fed by each network GVR's Table-half Sink — spills to disk and restores into a fresh store with
// identical rows, the warm-paint capability the governor's Cold/re-warm uses. It goes through the
// network schema + adapter, so it proves the network store wiring round-trips, mirroring
// TestNodeMaintainedStoreSpillRestoreRoundTrip / TestWorkloadsMaintainedStoreSpillRestoreRoundTrip.
func TestNetworkMaintainedStoreSpillRestoreRoundTrip(t *testing.T) {
	meta := ClusterMeta{ClusterID: "c1", ClusterName: "cluster-one"}
	available := map[string]bool{"Service": true, "Ingress": true, "NetworkPolicy": true}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default", ResourceVersion: "1"},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.1"},
	}
	ing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "staging", ResourceVersion: "2"},
		Spec:       networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: "web.example.com"}}},
	}
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "deny-all", Namespace: "default", ResourceVersion: "3"},
	}
	src := newFakeNetworkIngestSource(meta, svc, ing, policy)

	orig := newTypedMaintainedStore(meta, networkQuerypageSchema(), networkTableQueryAdapter())
	sink := unpublishedSink(orig, "")
	for _, gvr := range []schema.GroupVersionResource{ServiceGVR, EndpointSliceGVR, IngressGVR, NetworkPolicyGVR} {
		for _, raw := range src.Rows(gvr) {
			if bundle, ok := raw.(ingest.Bundle); ok {
				if row, ok := bundle.Table.(NetworkSummary); ok {
					sink.Upsert(row)
				}
			}
		}
	}

	path := filepath.Join(t.TempDir(), "network.spill")
	require.NoError(t, orig.SpillTo(path))

	restored := newTypedMaintainedStore(meta, networkQuerypageSchema(), networkTableQueryAdapter())
	require.NoError(t, restored.RestoreFrom(path))

	require.ElementsMatch(t, orig.rows("", available), restored.rows("", available),
		"restored network maintained store must hold the same own-rows as the spilled one")
}
