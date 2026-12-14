/*
 * backend/refresh/ingest/manager.go
 *
 * IngestManager owns the owned-reflector ingestion path for one cluster: a
 * ProjectingStore + client-go reflector per built-in kind, holding ONLY
 * projected bundles, never the typed object. It is generic over the kind registry:
 * it loops kindregistry.StreamDescriptors(), and the only per-group code is the
 * finite group/version -> RESTClient mapping every typed client needs anyway.
 *
 * Runtime-discovered sources use the same projected stores and permission-filtered
 * partitions. CRD reconciliation and threshold admission for other dynamic APIs
 * supply their source specifications; these sources do not gate global readiness.
 */

package ingest

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/parallel"
	"github.com/luxury-yacht/app/backend/kind/kindregistry"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/kind/streamspec"
	"github.com/luxury-yacht/app/backend/refresh"

	apiextensionsclientset "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apiextensionsscheme "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset/scheme"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	apiruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"

	gatewayversioned "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned"
	gatewayscheme "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned/scheme"
)

// gatewayGroup is the API group whose example objects and REST client come from
// the Gateway API client rather than the core kube client.
const gatewayGroup = "gateway.networking.k8s.io"

// GatewaySource is the Gateway API client plus the kinds discovery reports as
// served. A Gateway kind gets a reflector only when Presence serves it, so a
// partial install never LISTs an unserved resource. A nil source disables every
// Gateway kind. Presence.Absent confirms a kind the cluster does not serve.
type GatewaySource struct {
	Client   gatewayversioned.Interface
	Presence interface {
		Has(kind string) bool
		Absent(kind string) bool
	}
}

// serves reports whether the source can watch kind.
func (g *GatewaySource) serves(kind string) bool {
	return g != nil && g.Client != nil && g.Presence != nil && g.Presence.Has(kind)
}

// absent reports whether discovery confirmed the cluster does not serve kind.
func (g *GatewaySource) absent(kind string) bool {
	return g != nil && g.Presence != nil && g.Presence.Absent(kind)
}

// apiextensionsGroup is the API group served by the apiextensions client.
const apiextensionsGroup = "apiextensions.k8s.io"

// CatalogProjector projects a reflector-decoded object to its object-catalog row.
// It is supplied per kind by the catalog so the catalog half of the bundle is
// built at intake, alongside the table half, from one ingestion.
type CatalogProjector func(obj metav1.Object) interface{}

// ObjectMapProjector projects a reflector-decoded object to its object-map graph
// node. It is supplied per kind (built from the kind's descriptor collector + edges)
// so the object-map half of the bundle is built at intake. The clusterID is closed
// over from the manager's meta so the projector matches the object-map's signature.
type ObjectMapProjector func(obj metav1.Object) interface{}

// entry is one ingested kind: the reflector that drives intake and the store
// that holds its projected rows.
type entry struct {
	desc streamspec.Descriptor
	// gvr is the concrete resource identity used to register this entry. Bespoke
	// reflectors have no stream descriptor, so readiness warnings must use this
	// field rather than desc.GVR() (whose zero value logs as /, Resource=).
	gvr   schema.GroupVersionResource
	store *ProjectingStore

	// parts are the kind's reflectors: one per configured scope namespace for
	// a namespaced kind under a namespace scope (docs/architecture/namespace-scope.md),
	// or a single cluster-wide "" part otherwise — the unscoped path is the
	// same code with a one-element list. All parts feed the ONE shared store
	// through per-namespace partition views.
	parts []*ingestPart

	// example is the empty typed object for this kind, retained so registerGobTypes can
	// project it through the store's projection to discover (and gob.Register) the concrete
	// Bundle-half types the spill encodes — types the ingest package cannot import directly.
	example apiruntime.Object

	// catalogProject, when set, builds the bundle's Catalog half for this kind.
	// It is registered before Start via RegisterCatalogProjector and read by the
	// store's projection; nil leaves the Catalog half nil.
	catalogProject CatalogProjector

	// objectMapProject, when set, builds the bundle's ObjectMap half for this kind.
	// It is registered before Start via RegisterObjectMapProjector and read by the
	// store's projection; nil leaves the ObjectMap half nil.
	objectMapProject ObjectMapProjector

	// degraded latches true when this kind's store has not synced within the manager's
	// sync deadline, so a single never-syncing reflector (RBAC denial, hung initial LIST,
	// projection error) is excluded from the readiness gate instead of blocking it
	// forever (issue #225). The reflector keeps retrying LIST+WATCH in the
	// background, so the store still delivers data if it later syncs.
	degraded atomic.Bool

	// onDemand marks a reflector added lazily AFTER Start for a dynamic (CRD-backed) kind
	// the catalog promoted on demand (RegisterDynamicCatalogReflector). On-demand entries
	// are EXCLUDED from the whole-manager HasSynced gate — they are added once the cluster
	// already serves, so they must not perturb readiness or the metrics poller that gate
	// blocks (the issue-#225 class) — while HasSyncedFor still reports their real per-gvr
	// sync so the catalog can serve-when-synced-else-LIST.
	onDemand atomic.Bool

	// dynamic is present only for sources admitted after startup.
	dynamic *dynamicSource

	// partitionsDecided latches once the permission filter has decided which
	// parts run: at RestoreStores when a spill is restored, otherwise at
	// Start. Both must agree, or rows restored for a part Start then skips
	// would never be relisted away.
	partitionsDecided atomic.Bool
}

type ingestLaunchEntry struct {
	gvr schema.GroupVersionResource
	e   *entry
}

// ingestPart is one reflector of an entry: the cluster-wide "" part, or one
// configured namespace's part under a namespace scope. Each part writes the
// shared store through its own partition view, so its relists fully define
// only its own partition.
type ingestPart struct {
	namespace string
	lw        cache.ListerWatcher
	reflector *cache.Reflector
	view      *StorePartitionView

	// resumeRV, when set (RestoreStores, before Start), makes Start attempt a
	// delta resume of THIS part's watch from the persisted resourceVersion
	// before the reflector's full sync. Empty launches the reflector directly.
	resumeRV string

	// skipped latches true when the permission filter reports the identity
	// cannot list/watch the kind in the part's namespace, so Start does not
	// launch it. A skipped part is excluded from the store's expected
	// partitions, so one denied namespace never blanks or blocks the others.
	skipped atomic.Bool
	// restorable latches true when the permission filter confirmed access, so
	// rows cached for the part may be restored and kept. A part whose check
	// failed still runs, but is filled only by its own LIST.
	restorable atomic.Bool
}

// allPartsSkipped reports whether every part of the entry was
// permission-skipped — the per-kind "permanently empty for this identity"
// state PermissionSkippedFor exposes.
func (e *entry) allPartsSkipped() bool {
	if len(e.parts) == 0 {
		return false
	}
	for _, part := range e.parts {
		if !part.skipped.Load() {
			return false
		}
	}
	return true
}

// IngestManager owns one ProjectingStore + client-go reflector per built-in
// streamed kind for a single cluster. The stores hold projected stream Summaries
// (the StreamRow output), never the typed objects the reflector decodes.
type IngestManager struct {
	meta    streamrows.ClusterMeta
	kube    kubernetes.Interface
	apiext  apiextensionsclientset.Interface
	gateway *GatewaySource
	// dynamic serves runtime-discovered resources. Registry sources use their typed
	// group clients; a nil dynamic client disables admission of discovered sources.
	dynamic dynamic.Interface

	entries             map[schema.GroupVersionResource]*entry
	dynamicAdmissions   map[schema.GroupResource]*dynamicAdmission
	dynamicGeneration   uint64
	dynamicListeners    map[uint64]*dynamicSubscription
	nextDynamicListener uint64
	dynamicCatalogSink  Sink
	definitions         *dynamicDefinitions

	mu      sync.Mutex
	cancel  context.CancelFunc
	stopped bool
	// runDone is the cancellation signal for the running reflectors, retained so a
	// reflector registered AFTER Start (an on-demand dynamic reflector) can launch on the
	// same lifetime — Stop or cancelling Start's ctx winds it down with the rest. nil
	// before Start and after Stop.
	runDone <-chan struct{}

	// syncDeadline bounds how long a kind's store may take to complete its initial
	// relist before it is degraded out of the readiness gate (so one never-syncing
	// reflector cannot wedge the whole cluster's readiness). Measured from startedAt,
	// which Start stamps once. now is the clock, injectable in tests.
	syncDeadline time.Duration
	now          func() time.Time
	startedAtMu  sync.Mutex
	startedAt    time.Time

	// permissionFilter, when set, answers whether the identity may list+watch a kind
	// in the given namespace ("" = cluster-wide). RestoreStores or Start, whichever
	// runs first, skips (does not restore or launch) any part it denies, so a denied
	// kind — or a single denied namespace of a scoped kind — is excluded from
	// readiness immediately rather than 403-retrying for the whole sync deadline. nil
	// allows every part (the default for tests and any caller that does not gate on
	// permissions).
	permissionFilter PermissionFilter

	// scope is the cluster's configured namespace scope
	// (docs/architecture/namespace-scope.md); empty means cluster-wide reflectors.
	scope []string
	// namespacedGVR reports which registry kinds are namespaced, so only those
	// fan out over the scope; cluster-scoped kinds always keep one "" part.
	namespacedGVR map[schema.GroupVersionResource]bool
}

// NewIngestManager builds an IngestManager for the cluster identified by meta.
// apiext and gateway may be
// nil; descriptors the cluster cannot serve are skipped (logged once, see
// sourceFor). It builds — but does not start — a reflector + store per remaining
// kind. Start runs them.
func NewIngestManager(
	meta streamrows.ClusterMeta,
	kube kubernetes.Interface,
	apiext apiextensionsclientset.Interface,
	gateway *GatewaySource,
	allowedNamespaces ...string,
) *IngestManager {
	namespaced := make(map[schema.GroupVersionResource]bool)
	for _, d := range kindregistry.All {
		namespaced[d.Identity.GVR()] = d.Identity.Namespaced
	}
	m := &IngestManager{
		meta:          meta,
		kube:          kube,
		apiext:        apiext,
		gateway:       gateway,
		entries:       make(map[schema.GroupVersionResource]*entry),
		syncDeadline:  config.RefreshSyncDeadline,
		now:           time.Now,
		scope:         append([]string(nil), allowedNamespaces...),
		namespacedGVR: namespaced,
	}
	for _, desc := range kindregistry.StreamDescriptors() {
		m.addDescriptor(desc)
	}
	return m
}

// partitionNamespaces returns the namespaces gvr's reflectors run in: the
// configured scope for a namespaced kind under a namespace scope, otherwise
// the single cluster-wide "" — the unscoped degenerate of the same loop.
func (m *IngestManager) partitionNamespaces(gvr schema.GroupVersionResource) []string {
	if len(m.scope) == 0 || !m.namespacedGVR[gvr] {
		return []string{""}
	}
	return append([]string(nil), m.scope...)
}

// addDescriptor builds the reflector + projecting store for one streamed kind.
// It skips (logging once) a descriptor whose group has no available client or
// whose GVK the scheme cannot instantiate, so a nil Gateway client or an unknown
// kind never panics or blocks the rest.
func (m *IngestManager) addDescriptor(desc streamspec.Descriptor) {
	gvk := schema.GroupVersionKind{Group: desc.Group, Version: desc.Version, Kind: desc.Kind}
	restClient, example, ok := m.sourceFor(gvk)
	if !ok {
		return
	}
	e := &entry{desc: desc}
	e.store = newIngestProjectingStore(projectionFor(m.meta, e))
	m.installReflector(e, desc.GVR(), gvk, restClient, example)
}

// NotServed reports whether discovery confirmed the cluster does not serve gvk,
// so a table can leave the kind out instead of reporting its data missing. Of
// the reasons sourceFor skips a kind, only this one describes the cluster; a
// missing client or scheme still reads as unavailable.
func (m *IngestManager) NotServed(gvk schema.GroupVersionKind) bool {
	return gvk.Group == gatewayGroup && m.gateway.absent(gvk.Kind)
}

// sourceFor resolves the REST client and example object a kind's reflector
// needs. It reports false (logged once) when the cluster cannot serve the kind:
// a Gateway kind discovery did not find, a group with no available client, or a
// GVK no scheme knows. The caller then builds no entry for the kind.
func (m *IngestManager) sourceFor(gvk schema.GroupVersionKind) (rest.Interface, apiruntime.Object, bool) {
	if gvk.Group == gatewayGroup && !m.gateway.serves(gvk.Kind) {
		klog.V(2).Infof("ingest: %s is not served by this cluster; skipping (logged once)", gvk.String())
		return nil, nil, false
	}
	restClient, ok := m.restClientFor(gvk.Group, gvk.Version)
	if !ok {
		klog.V(2).Infof("ingest: no client for %s; skipping (logged once)", gvk.String())
		return nil, nil, false
	}
	example, ok := exampleObjectFor(gvk)
	if !ok {
		klog.V(2).Infof("ingest: scheme does not know %s; skipping (logged once)", gvk.String())
		return nil, nil, false
	}
	return restClient, example, true
}

// installReflector wires the per-namespace ListWatches + reflectors for an
// already-built entry whose store is set, then registers the entry under gvr.
// It is the shared tail of both the generic descriptor path (addDescriptor)
// and the bespoke-projector path (RegisterReflector), so the ListWatch/
// WatchList wiring lives in exactly one place. Unscoped (or cluster-scoped
// kinds) build a single cluster-wide part; a namespace scope fans one part
// per configured namespace, each writing its own store partition.
func (m *IngestManager) installReflector(e *entry, gvr schema.GroupVersionResource, gvk schema.GroupVersionKind, restClient rest.Interface, example apiruntime.Object) {
	e.gvr = gvr
	e.example = example
	for _, namespace := range m.partitionNamespaces(gvr) {
		lw := cache.NewListWatchFromClient(restClient, gvr.Resource, namespace, fields.Everything())
		// Preserve client-go's capability metadata on the ListWatcher just as generated
		// informers do. The process-wide startup transport policy currently disables
		// WatchList before any reflector is constructed.
		wrapped := cache.ToListWatcherWithWatchListSemantics(lw, restClient)
		e.addPartition(gvk, namespace, wrapped, example)
	}
	m.entries[gvr] = e
}

// RegisterReflector builds a reflector + projecting store for a kind that is NOT a
// directly-streamed descriptor (it has no streamspec.Descriptor in the registry), so
// NewIngestManager's StreamDescriptors loop never adds it. The pod kind uses this: its
// row projection needs a ReplicaSet lister and produces a four-half Bundle (PodSummary
// Table + PodAggregate + catalog Summary + object-map node) the generic StreamRow
// projection cannot express. project is the kind's full bundle projector. retainTable keeps
// the Bundle's Table half in the STORED row (pods read the stored Table half for standalone
// synthesis + live notify); every other reflector passes false so the redundant Table half
// is dropped once fanned to the maintained store. It must be called before Start so the
// reflector is included when reflectors launch. It is a no-op (returns false) when the
// cluster cannot serve the kind (see sourceFor) or an entry for gvr already exists (the
// generic loop already added it — preventing a double reflector).
func (m *IngestManager) RegisterReflector(gvr schema.GroupVersionResource, gvk schema.GroupVersionKind, project ProjectFunc, retainTable bool) bool {
	restClient, example, ok := m.sourceFor(gvk)
	if !ok {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.entries[gvr]; exists {
		return false
	}
	store := newIngestProjectingStore(project)
	store.SetRetainTable(retainTable)
	e := &entry{store: store}
	m.installReflector(e, gvr, gvk, restClient, example)
	return true
}

// RegisterDynamicCatalogReflector admits a discovered source whose CRD definition
// is unavailable, including non-CRD APIs. Catalog retains threshold selection for
// these sources; ingest owns their permissions, workers and generation lifetime.
func (m *IngestManager) RegisterDynamicCatalogReflector(gvr schema.GroupVersionResource, gvk schema.GroupVersionKind, project CatalogProjector, namespaced bool) bool {
	return m.ReconcileDynamicCatalogSource(DynamicCatalogSpec{GVR: gvr, GVK: gvk, Namespaced: namespaced}, project)
}

// addPartition gives typed and dynamic reflectors the same partition-local store view.
func (e *entry) addPartition(gvk schema.GroupVersionKind, namespace string, lw cache.ListerWatcher, example apiruntime.Object, afterChange ...func(interface{}, bool)) {
	name := gvk.String()
	if namespace != "" {
		name += " ns=" + namespace
	}
	view := e.store.PartitionView(namespace)
	var target cache.Store = view
	if len(afterChange) > 0 {
		target = dynamicStore{Store: view, changed: afterChange[0]}
	}
	e.parts = append(e.parts, &ingestPart{
		namespace: namespace,
		lw:        lw,
		reflector: cache.NewNamedReflector(name, lw, example, target, resyncDisabled),
		view:      view,
	})
}

// dynamicListWatch builds a ListerWatcher over the dynamic client for gvr in
// namespace ("" = all namespaces) — the on-demand dynamic-CRD equivalent of the
// typed ListWatch NewListWatchFromClient builds in installReflector. The
// reflector decodes results as *unstructured.Unstructured, which the catalog
// projection consumes as a metav1.Object. The context-aware callbacks propagate
// reflector cancellation into list and watch requests.
func dynamicListWatch(client dynamic.Interface, gvr schema.GroupVersionResource, namespace string) cache.ListerWatcher {
	if namespace == "" {
		namespace = metav1.NamespaceAll
	}
	resource := client.Resource(gvr).Namespace(namespace)
	return &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, options metav1.ListOptions) (apiruntime.Object, error) {
			return resource.List(ctx, options)
		},
		WatchFuncWithContext: func(ctx context.Context, options metav1.ListOptions) (watch.Interface, error) {
			options.Watch = true
			return resource.Watch(ctx, options)
		},
	}
}

// catalogProjectionFor adapts a CatalogProjector to a ProjectFunc yielding a Bundle that
// carries only the Catalog half, so an on-demand reflector's store serves its rows through
// CatalogRows exactly as the descriptor reflectors' catalog half does.
func catalogProjectionFor(project CatalogProjector) ProjectFunc {
	return func(obj interface{}) (interface{}, error) {
		m, err := metaObjectOf(obj)
		if err != nil {
			return nil, err
		}
		return Bundle{Catalog: project(m)}, nil
	}
}

// newIngestProjectingStore applies the shared projection-at-intake cleanup
// before any table, catalog, aggregate, or object-map projector sees an object.
// The source object is dropped immediately after this projection, so doing the
// cleanup here covers LIST, WatchList, and subsequent watch updates uniformly.
func newIngestProjectingStore(project ProjectFunc) *ProjectingStore {
	return NewProjectingStore(func(obj interface{}) (interface{}, error) {
		transformed, err := stripManagedFields(obj)
		if err != nil {
			return nil, err
		}
		return project(transformed)
	})
}

// projectionFor returns the ProjectFunc for an entry: it asserts the
// reflector-decoded object to metav1.Object, runs the kind's StreamRow for the
// bundle's Table half, and runs the entry's catalog projector (when registered)
// for the Catalog half — so one ingestion serves both consumers and the store
// keeps only the bundle, never the typed object. The concrete type assertion
// lives in the kind package's StreamRow closure; the manager handles only
// metav1.Object.
func projectionFor(meta streamrows.ClusterMeta, e *entry) ProjectFunc {
	streamRow := e.desc.StreamRow
	return func(obj interface{}) (interface{}, error) {
		m, err := metaObjectOf(obj)
		if err != nil {
			return nil, err
		}
		bundle := Bundle{Table: streamRow(meta, m)}
		if e.desc.AggregateRow != nil {
			bundle.Aggregate = e.desc.AggregateRow(m)
		}
		if e.desc.PracticesRow != nil {
			bundle.Practices = e.desc.PracticesRow(m)
		}
		if e.catalogProject != nil {
			bundle.Catalog = e.catalogProject(m)
		}
		if e.objectMapProject != nil {
			bundle.ObjectMap = e.objectMapProject(m)
		}
		return bundle, nil
	}
}

// metaObjectOf asserts obj to metav1.Object, the only shape the projection needs.
func metaObjectOf(obj interface{}) (metav1.Object, error) {
	m, ok := obj.(metav1.Object)
	if !ok {
		return nil, errors.New("ingest: reflector decoded an object that is not a metav1.Object")
	}
	return m, nil
}

// restClientFor maps a descriptor's API group/version to the matching typed group
// client's RESTClient. This is the one finite, group-keyed switch the design
// allows: every built-in reflector builds its ListWatch from exactly this client.
// It returns false when no client is available for the group (e.g. a nil Gateway
// or apiextensions client), so the caller skips that kind.
func (m *IngestManager) restClientFor(group, version string) (rest.Interface, bool) {
	switch group {
	case "":
		return m.kube.CoreV1().RESTClient(), true
	case "apps":
		return m.kube.AppsV1().RESTClient(), true
	case "batch":
		return m.kube.BatchV1().RESTClient(), true
	case "rbac.authorization.k8s.io":
		return m.kube.RbacV1().RESTClient(), true
	case "discovery.k8s.io":
		return m.kube.DiscoveryV1().RESTClient(), true
	case "storage.k8s.io":
		return m.kube.StorageV1().RESTClient(), true
	case "networking.k8s.io":
		return m.kube.NetworkingV1().RESTClient(), true
	case "policy":
		return m.kube.PolicyV1().RESTClient(), true
	case "admissionregistration.k8s.io":
		return m.kube.AdmissionregistrationV1().RESTClient(), true
	case "autoscaling":
		// Descriptors carry the concrete version (autoscaling/v1 or v2); honour it
		// so the reflector queries the version the kind registered.
		if version == "v2" {
			return m.kube.AutoscalingV2().RESTClient(), true
		}
		return m.kube.AutoscalingV1().RESTClient(), true
	case apiextensionsGroup:
		if m.apiext == nil {
			return nil, false
		}
		return m.apiext.ApiextensionsV1().RESTClient(), true
	case gatewayGroup:
		if m.gateway == nil || m.gateway.Client == nil {
			return nil, false
		}
		return m.gateway.Client.GatewayV1().RESTClient(), true
	default:
		return nil, false
	}
}

// exampleObjectFor instantiates the empty typed object for gvk from the client-go
// scheme, falling back to the Gateway API scheme for Gateway kinds the client-go
// scheme does not know. It reports false when no scheme knows the GVK, so the
// caller skips that kind rather than feeding the reflector an untyped example.
func exampleObjectFor(gvk schema.GroupVersionKind) (apiruntime.Object, bool) {
	if obj, err := clientgoscheme.Scheme.New(gvk); err == nil {
		return obj, true
	}
	if gvk.Group == gatewayGroup {
		if obj, err := gatewayscheme.Scheme.New(gvk); err == nil {
			return obj, true
		}
	}
	if gvk.Group == apiextensionsGroup {
		if obj, err := apiextensionsscheme.Scheme.New(gvk); err == nil {
			return obj, true
		}
	}
	return nil, false
}

// PartitionAccess is the permission filter's answer for one part of a kind.
type PartitionAccess uint8

const (
	// PartitionDenied is a confirmed denial: the part neither runs nor keeps
	// anything restored for it.
	PartitionDenied PartitionAccess = iota
	// PartitionUnconfirmed is a check that failed. The part still runs, so a
	// transient failure never excludes it, but only its own fresh LIST may
	// fill it: nothing cached for it is restored or kept.
	PartitionUnconfirmed
	// PartitionAllowed is confirmed access: rows cached for the part are
	// restored and kept, and its watch resumes.
	PartitionAllowed
)

// PermissionFilter answers whether the identity may list and watch a kind in a
// namespace ("" = cluster-wide).
type PermissionFilter func(ctx context.Context, group, resource, namespace string) PartitionAccess

// SetPermissionFilter installs the filter that decides which parts run and which
// keep restored rows. It must be called before RestoreStores and Start: the first
// of them decides, once per kind. A nil filter (the default) allows every part.
// See permissionFilter.
func (m *IngestManager) SetPermissionFilter(fn PermissionFilter) {
	m.mu.Lock()
	m.permissionFilter = fn
	m.mu.Unlock()
}

// SetDynamicClient installs the dynamic client used for runtime-discovered
// reflectors (RegisterDynamicCatalogReflector). It must be set before the first such
// registration. A nil client (the default) leaves the on-demand path disabled, so
// RegisterDynamicCatalogReflector returns false and the catalog keeps listing the kind.
func (m *IngestManager) SetDynamicClient(dyn dynamic.Interface) {
	m.mu.Lock()
	m.dynamic = dyn
	m.mu.Unlock()
}

// Start runs every permitted reflector on a goroutine bound to a context derived from
// ctx. Both Stop and cancelling ctx wind the reflectors down. Start is idempotent per
// manager: a second call is a no-op once reflectors are running. A kind the permission
// filter denies is marked skipped (settled, empty store) and its reflector is not
// launched.
func (m *IngestManager) Start(ctx context.Context) {
	runCtx, entries, filter, started := m.beginRun(ctx)
	if !started {
		return
	}
	m.markStarted()
	for _, launch := range entries {
		launchIngestEntry(runCtx, launch, filter)
	}

	m.startDynamicDefinitions()

	// One log line when the initial syncs settle, naming the slowest kinds — the
	// per-kind cold-start telemetry (see InitialSyncDurations).
	go m.logInitialSyncSummary(runCtx)
}

func (m *IngestManager) beginRun(ctx context.Context) (context.Context, []ingestLaunchEntry, PermissionFilter, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil || m.stopped {
		return nil, nil, nil, false
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.runDone = runCtx.Done()
	filter := m.permissionFilter
	entries := make([]ingestLaunchEntry, 0, len(m.entries))
	for gvr, e := range m.entries {
		entries = append(entries, ingestLaunchEntry{gvr: gvr, e: e})
	}
	return runCtx, entries, filter, true
}

func (m *IngestManager) markStarted() {
	// Stamp the readiness deadline from a single moment, so a kind whose initial
	// relist never completes degrades out of the gate rather than blocking it.
	m.startedAtMu.Lock()
	m.startedAt = m.now()
	m.startedAtMu.Unlock()
}

func launchIngestEntry(runCtx context.Context, launch ingestLaunchEntry, filter PermissionFilter) {
	launched := decidePartitions(runCtx, launch.gvr, launch.e, filter).launched
	// Expected partitions must be declared BEFORE any reflector of the entry
	// runs, so the store's sync gate counts exactly the launched set.
	launch.e.store.SetExpectedPartitions(launched)
	launchIngestPartitions(runCtx, launch.e)
}

func launchIngestPartitions(runCtx context.Context, e *entry) {
	for _, part := range e.parts {
		if part.skipped.Load() {
			continue
		}
		go runIngestPartition(runCtx, part)
	}
}

func runIngestPartition(ctx context.Context, part *ingestPart) {
	runWithResume(ctx, part.lw, part.view, part.resumeRV, func() { part.reflector.Run(ctx.Done()) })
}

// partitionPlan is the permission filter's decision for an entry's parts:
// the namespaces whose reflectors run, and those whose cached rows may be
// restored and kept, a subset of them.
type partitionPlan struct {
	launched, restorable []string
}

// decidePartitions applies the permission filter to the entry's parts once and
// returns the decision.
func decidePartitions(ctx context.Context, gvr schema.GroupVersionResource, e *entry, filter PermissionFilter) partitionPlan {
	if e.partitionsDecided.CompareAndSwap(false, true) {
		for _, part := range e.parts {
			if ctx.Err() != nil {
				return partitionPlan{}
			}
			switch ingestPartitionAccess(ctx, gvr, part.namespace, filter) {
			case PartitionDenied:
				part.skipped.Store(true)
			case PartitionAllowed:
				part.restorable.Store(true)
			}
		}
	}
	return e.partitionPlan()
}

func (e *entry) partitionPlan() partitionPlan {
	plan := partitionPlan{launched: make([]string, 0, len(e.parts))}
	for _, part := range e.parts {
		if !part.skipped.Load() {
			plan.launched = append(plan.launched, part.namespace)
		}
		if part.restorable.Load() {
			plan.restorable = append(plan.restorable, part.namespace)
		}
	}
	return plan
}

// ingestNamespacePermitted reports whether a part may run: anything but a
// confirmed denial.
func ingestNamespacePermitted(ctx context.Context, gvr schema.GroupVersionResource, namespace string, filter PermissionFilter) bool {
	return ingestPartitionAccess(ctx, gvr, namespace, filter) != PartitionDenied
}

func ingestPartitionAccess(ctx context.Context, gvr schema.GroupVersionResource, namespace string, filter PermissionFilter) PartitionAccess {
	if filter == nil {
		return PartitionAllowed
	}
	access := filter(ctx, gvr.Group, gvr.Resource, namespace)
	if access == PartitionDenied {
		logSkippedIngestPart(gvr, namespace)
	}
	return access
}

func logSkippedIngestPart(gvr schema.GroupVersionResource, namespace string) {
	if namespace == "" {
		klog.V(2).Infof("ingest: skipping %s — identity cannot list/watch it", gvr)
		return
	}
	klog.V(2).Infof("ingest: skipping %s in %q — identity cannot list/watch it there", gvr, namespace)
}

// SetResumeResourceVersion records the resourceVersion gvr's reflector should resume its
// WATCH from on Start, instead of a full re-sync — the cold-start delta-resume path. It must
// be called before Start, and only when gvr's store has been restored full from disk (a
// resume on an empty store would leave it holding only the deltas since rv). It is a no-op
// (returns false) when the manager has no entry for gvr or rv is empty.
func (m *IngestManager) SetResumeResourceVersion(gvr schema.GroupVersionResource, rv string) bool {
	if rv == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[gvr]
	if !ok {
		return false
	}
	// The legacy single-RV resume applies to the cluster-wide part; scoped
	// parts resume from their per-partition RVs (RestoreStores).
	for _, part := range e.parts {
		if part.namespace == "" {
			part.resumeRV = rv
			return true
		}
	}
	return false
}

// Snapshot entry ownership before calling stores or projectors: those calls must
// run outside the manager's leaf lock. Store pointers never change after registration.
func (m *IngestManager) entriesSnapshot() map[schema.GroupVersionResource]*entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.entries)
}

// registerGobTypes gob-registers the concrete Bundle-half types every entry projects, by
// projecting each entry's example object through its store projection and registering each
// non-nil half. The ingest package cannot import those types (they live in consumer packages
// that import ingest), so it registers them from the runtime projection value instead. It is
// idempotent (re-registering a type is a no-op) and fully recover()-guarded: a kind whose
// zero-object projection panics or whose type conflicts is simply left unregistered, so its
// SpillBundles fails and it falls back to a full sync — never a crash.
func (m *IngestManager) registerGobTypes() {
	for _, e := range m.entriesSnapshot() {
		registerEntryGobTypes(e)
	}
}

func registerEntryGobTypes(e *entry) {
	defer func() { _ = recover() }()
	if e.example == nil || e.store == nil {
		return
	}
	projected, err := e.store.project(e.example)
	if err != nil {
		return
	}
	b, ok := projected.(Bundle)
	if !ok {
		return
	}
	gobRegisterIfNonNil(b.Table)
	gobRegisterIfNonNil(b.Catalog)
	gobRegisterIfNonNil(b.ObjectMap)
	gobRegisterIfNonNil(b.Aggregate)
	gobRegisterIfNonNil(b.Practices)
}

func gobRegisterIfNonNil(v interface{}) {
	if v == nil {
		return
	}
	defer func() { _ = recover() }() // gob.Register panics on a name conflict; ignore it
	gob.Register(v)
}

// SpillStores writes every (non-on-demand) entry's store to a per-GVR file under dir, so a
// restart can restore the full projected state and resume each watch from the persisted RV.
// It registers the projected types first. Best-effort: a per-store failure (an unregistered
// type) is collected and the rest still spill, so one bad kind only forgoes its own delta
// resume. On-demand dynamic reflectors are skipped (they are not resumed).
func (m *IngestManager) SpillStores(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("ingest: spill mkdir %q: %w", dir, err)
	}
	m.registerGobTypes()
	var errs []error
	for gvr, e := range m.entriesSnapshot() {
		if e.onDemand.Load() {
			continue
		}
		if err := e.store.SpillBundles(filepath.Join(dir, ingestSpillFileName(gvr))); err != nil {
			errs = append(errs, fmt.Errorf("spill %s: %w", gvr, err))
		}
	}
	return errors.Join(errs...)
}

// RestoreStores restores each (non-on-demand) entry's store from its per-GVR file under dir
// and, on success, sets each restored part's resumeRV so Start resumes that part's watch from
// the persisted RV instead of a full re-LIST. It registers the projected types first.
// Best-effort and safe-by-default: a missing/corrupt file or an unregistered type leaves
// resumeRV empty, so that kind full-syncs. It decides which parts run, as Start would, and
// restores only the parts whose access the filter confirmed, so SetPermissionFilter must come
// first. Sinks holding rows restored from their own spill are pruned the same way before it
// returns, because a published generation can serve them before Start, so it must run after
// any such restore (refresh_setup.go runs both). Must be called before Start.
func (m *IngestManager) RestoreStores(ctx context.Context, dir string) error {
	m.registerGobTypes()
	m.mu.Lock()
	filter := m.permissionFilter
	entries := make([]*spillRestore, 0, len(m.entries))
	for gvr, e := range m.entries {
		if !e.onDemand.Load() {
			entries = append(entries, &spillRestore{gvr: gvr, entry: e, path: filepath.Join(dir, ingestSpillFileName(gvr))})
		}
	}
	m.mu.Unlock()

	// Overlap permission checks outside the manager lock. Apply the results
	// serially since multiple sources can seed the same sink.
	const maxReviews = 8
	if err := parallel.ForEach(ctx, entries, maxReviews, func(ctx context.Context, r *spillRestore) error {
		return r.prepare(ctx, filter)
	}); err != nil {
		return err
	}
	for _, r := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		restored := r.restoreBaseline()
		for _, sink := range r.retainers {
			sink.RetainPartitions(slices.Clone(restored))
		}
	}
	return ctx.Err()
}

type spillRestore struct {
	gvr       schema.GroupVersionResource
	entry     *entry
	path      string
	retainers []PartitionRetainer
	plan      partitionPlan
}

func (r *spillRestore) prepare(ctx context.Context, filter PermissionFilter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.retainers = r.entry.store.partitionRetainers()
	if _, err := os.Stat(r.path); err != nil {
		return nil
	}
	for _, sink := range r.retainers {
		if !sink.HasRestoredBaseline() {
			return nil
		}
	}
	r.plan = decidePartitions(ctx, r.gvr, r.entry, filter)
	return ctx.Err()
}

// Keep independent rows only when both sides decoded. Without ingest keys a
// scoped LIST cannot identify deleted rows, and without table rows a resumed
// watch never supplies unchanged objects.
func (r *spillRestore) restoreBaseline() []string {
	if len(r.plan.restorable) == 0 {
		return nil
	}
	resume, err := r.entry.store.RestoreBundles(r.path, r.plan.restorable, r.plan.launched)
	if err != nil {
		return nil
	}
	for _, part := range r.entry.parts {
		part.resumeRV = resume[part.namespace]
	}
	return r.plan.restorable
}

// ingestSpillFileName renders a filesystem-safe per-GVR spill file name. The core group's
// empty string becomes "core"; group/version/resource are otherwise dot-safe.
func ingestSpillFileName(gvr schema.GroupVersionResource) string {
	group := gvr.Group
	if group == "" {
		group = "core"
	}
	return group + "." + gvr.Version + "." + gvr.Resource + ".bundles"
}

// Stop cancels every running reflector. It is safe to call when Start was never
// called or after a previous Stop.
func (m *IngestManager) Stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.stopped = true
	m.runDone = nil
	m.dynamicAdmissions = nil
	m.dynamicListeners = nil
	definitions := m.definitions
	dynamicEntries := make([]*entry, 0)
	for _, e := range m.entries {
		if e.dynamic != nil {
			e.dynamic.retired.Store(true)
			dynamicEntries = append(dynamicEntries, e)
		}
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if definitions != nil {
		// Drain queued lifecycle work; the stopped manager admits nothing.
		definitions.lifecycle.Stop()
	}
	for _, e := range dynamicEntries {
		e.dynamic.cancel()
		<-e.dynamic.done
	}
	m.mu.Lock()
	for _, e := range dynamicEntries {
		if m.entries[e.gvr] == e {
			delete(m.entries, e.gvr)
		}
	}
	m.mu.Unlock()
}

// HasSynced reports whether every kind's store has SETTLED — synced, permission-skipped,
// or degraded past the sync deadline. The feed hub's HasSynced reads it for the health
// endpoint and the whole-feed snapshot gate; gating it on raw sync alone would let a single
// never-syncing reflector (RBAC denial, hung initial LIST, projection error) wedge the
// whole subsystem's readiness (issue #225).
func (m *IngestManager) HasSynced() bool {
	for _, e := range m.entriesSnapshot() {
		if e.onDemand.Load() {
			// On-demand dynamic reflectors are added after the cluster is already serving;
			// they must not gate (or un-settle) the whole-manager readiness the metrics
			// poller waits on. Their readiness is observed per-gvr via HasSyncedFor.
			continue
		}
		if !m.entrySettled(e) {
			return false
		}
	}
	return true
}

// entrySettled reports whether one kind's store has stopped gating readiness: it has
// synced, was permission-skipped, or exceeded the initial-sync deadline (flipped to
// degraded here, logged once). A degraded reflector keeps retrying LIST+WATCH, so a
// later real sync replaces the degraded data state. Degradation only stops the source
// BLOCKING the initial gate.
func (m *IngestManager) entrySettled(e *entry) bool {
	if e.allPartsSkipped() {
		// Permission-skipped: reflector never launched, store stays empty; settled so it
		// does not block readiness (the domain serves degraded for this kind).
		return true
	}
	if e.store.HasSynced() {
		return true
	}
	if e.degraded.Load() {
		return true
	}
	if m.syncDeadlineExceeded() {
		// The CAS only elects the one caller that logs; a caller that LOSES the
		// race (a concurrent evaluation degraded the entry first) must still
		// report settled — the entry IS degraded either way. Folding the CAS
		// into the settled decision made a raced HasSynced return a false
		// negative, which can block Manager.Start's readiness wait.
		if e.degraded.CompareAndSwap(false, true) {
			klog.Warningf("ingest data for %s in cluster %s did not sync within the deadline — marking degraded and excluding from readiness (LIST+WATCH retries continue in the background)",
				e.gvr, m.meta.ClusterName)
		}
		return true
	}
	return false
}

// syncDeadlineExceeded reports whether the per-cluster ingest sync deadline has passed
// since Start stamped startedAt. A zero startedAt (Start not yet called) or a
// non-positive deadline never fires, so the deadline can only degrade a store after its
// reflector has been launched.
func (m *IngestManager) syncDeadlineExceeded() bool {
	if m.syncDeadline <= 0 {
		return false
	}
	m.startedAtMu.Lock()
	startedAt := m.startedAt
	m.startedAtMu.Unlock()
	if startedAt.IsZero() {
		return false
	}
	return m.now().Sub(startedAt) > m.syncDeadline
}

// StoreFor returns the ProjectingStore holding the projected rows for gvr, or nil
// when the manager has no entry for that resource (its kind was skipped or is not
// a built-in streamed kind).
func (m *IngestManager) StoreFor(gvr schema.GroupVersionResource) *ProjectingStore {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[gvr]; ok {
		return e.store
	}
	return nil
}

// RegisterCatalogProjector sets the catalog projector for gvr so the store builds
// the bundle's Catalog half from each intake. It is a no-op when the manager has
// no entry for gvr. It must be called before Start so every object — including the
// initial relist — carries the catalog half. Reports whether an entry was found.
func (m *IngestManager) RegisterCatalogProjector(gvr schema.GroupVersionResource, project CatalogProjector) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[gvr]
	if !ok {
		return false
	}
	e.catalogProject = project
	return true
}

// RegisterObjectMapProjector sets the object-map projector for gvr so the store
// builds the bundle's ObjectMap half from each intake. It is a no-op when the
// manager has no entry for gvr. It must be called before Start so every object —
// including the initial relist — carries the object-map half. Reports whether an
// entry was found.
func (m *IngestManager) RegisterObjectMapProjector(gvr schema.GroupVersionResource, project ObjectMapProjector) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[gvr]
	if !ok {
		return false
	}
	e.objectMapProject = project
	return true
}

// AddSink registers a Table-half sink for gvr's store so a consumer (a maintained
// store, a response-cache invalidator) is fed incrementally as the reflector
// mutates it. Multiple sinks may be registered per gvr. It is a no-op when the
// manager has no entry for gvr. It must be called before Start so no mutation is
// missed. Reports whether an entry was found.
func (m *IngestManager) AddSink(gvr schema.GroupVersionResource, sink Sink) bool {
	store := m.StoreFor(gvr)
	if store == nil {
		return false
	}
	// Outside the manager lock: the store call acquires the store's write lock, and a
	// store's sink delivery may legally call back into the manager (the pods notify
	// sink does) — holding both wedged the whole ingest layer (ABBA deadlock, see
	// TestSinkRegistrationDoesNotDeadlockWithSinkManagerCallback). The manager mutex
	// is a leaf lock: it guards the entries map only and is never held across a store
	// call. The store is set once at entry construction and never reassigned, so its
	// pointer stays valid after unlock.
	store.AddSink(sink)
	return true
}

// AddBundleSink registers a whole-Bundle sink for gvr's store so a consumer that needs
// more than one bundle half of the same object (the pod live-stream notify) is fed both
// halves together as the reflector mutates it. It is a no-op when the manager has no
// entry for gvr. It must be called before Start so no mutation is missed. Reports whether
// an entry was found.
func (m *IngestManager) AddBundleSink(gvr schema.GroupVersionResource, sink BundleSink) bool {
	store := m.StoreFor(gvr)
	if store == nil {
		return false
	}
	// Store call outside the manager lock — see AddSink for the leaf-lock rule.
	store.AddBundleSink(sink)
	return true
}

// AddCatalogSink registers a Catalog-half sink for gvr's store so the object catalog
// is fed the kind's Summary incrementally as the reflector mutates it. It is a no-op when the manager has no entry for gvr.
// It must be called before Start so no mutation is missed. Reports whether an entry
// was found.
func (m *IngestManager) AddCatalogSink(gvr schema.GroupVersionResource, sink Sink) bool {
	store := m.StoreFor(gvr)
	if store == nil {
		return false
	}
	// Store call outside the manager lock — see AddSink for the leaf-lock rule. This
	// is the wrapper that wedged production: the catalog registers its sinks right
	// after a failed initial sync, racing the pods reflector's initial Replace whose
	// bundle sink calls back into the manager (goroutines-20260701-152259 dump).
	store.AddCatalogSink(sink)
	return true
}

// TableRows returns the Table half of every projected row for gvr (the
// directly-streamed/summary-table rows), or nil when the manager has no entry for
// gvr.
func (m *IngestManager) TableRows(gvr schema.GroupVersionResource) []interface{} {
	store := m.StoreFor(gvr)
	if store == nil {
		return nil
	}
	return store.TableRows()
}

// CatalogRows returns the Catalog half of every projected row for gvr (the
// object-catalog Summaries), or nil when the manager has no entry for gvr or no
// catalog projector was registered.
func (m *IngestManager) CatalogRows(gvr schema.GroupVersionResource) []interface{} {
	store := m.StoreFor(gvr)
	if store == nil {
		return nil
	}
	return store.CatalogRows()
}

// ObjectMapRows returns the ObjectMap half of every projected row for gvr (the
// object-map graph nodes), or nil when the manager has no entry for gvr or no
// object-map projector was registered.
func (m *IngestManager) ObjectMapRows(gvr schema.GroupVersionResource) []interface{} {
	store := m.StoreFor(gvr)
	if store == nil {
		return nil
	}
	return store.ObjectMapRows()
}

// AggregateRows returns the Aggregate half of every projected row for gvr (a kind's
// bespoke aggregation rows — the pod kind's PodAggregate), or nil when the manager has
// no entry for gvr or no aggregate half was projected.
func (m *IngestManager) AggregateRows(gvr schema.GroupVersionResource) []interface{} {
	store := m.StoreFor(gvr)
	if store == nil {
		return nil
	}
	return store.AggregateRows()
}

// Rows returns the full projected value of every object in gvr's store — the per-object
// Bundle (or table-only projection) — in ONE consistent locked read, or nil when the
// manager has no entry for gvr. A consumer that needs more than one bundle half for the
// SAME object (the workloads domain reading a pod's Table and Aggregate halves together)
// reads here rather than pairing separate TableRows/AggregateRows calls, which could
// desync across a concurrent reflector mutation.
func (m *IngestManager) Rows(gvr schema.GroupVersionResource) []interface{} {
	store := m.StoreFor(gvr)
	if store == nil {
		return nil
	}
	return store.List()
}

// AddIndex registers a secondary index on gvr's store (ProjectingStore.AddIndex), so
// RowsByIndex and RewriteBundlesByIndex can address its bundles by the values index
// derives. Like the projector registrations it belongs before Start, although the
// store also indexes rows it already holds. The store call runs outside the manager
// lock. Reports whether an entry was found.
func (m *IngestManager) AddIndex(gvr schema.GroupVersionResource, name string, index BundleIndexFunc) bool {
	store := m.StoreFor(gvr)
	if store == nil {
		return false
	}
	store.AddIndex(name, index)
	return true
}

// RowsByIndex returns the full projected values whose index values under indexName
// include one of the supplied values, or nil when the manager has no entry for gvr.
func (m *IngestManager) RowsByIndex(gvr schema.GroupVersionResource, indexName string, values []string) []interface{} {
	store := m.StoreFor(gvr)
	if store == nil {
		return nil
	}
	return store.RowsByIndex(indexName, values)
}

// RewriteBundlesByIndex applies rewrite to gvr's stored bundles reachable through
// indexName/values — the out-of-band projection correction path (the pod owner
// heal; see ProjectingStore.RewriteBundlesByIndex) — and returns the new bundles,
// or nil when the manager has no entry for gvr. The store call runs outside the
// manager lock (StoreFor resolves the entry under the leaf mutex): the rewrite's
// sink delivery may legally call back into the manager, exactly like a reflector
// mutation — see AddSink for the leaf-lock rule.
func (m *IngestManager) RewriteBundlesByIndex(
	gvr schema.GroupVersionResource,
	indexName string,
	values []string,
	rewrite func(Bundle) (Bundle, bool),
) []Bundle {
	store := m.StoreFor(gvr)
	if store == nil {
		return nil
	}
	return store.RewriteBundlesByIndex(indexName, values, rewrite)
}

// StoreResourceVersion returns the latest list/watch resourceVersion gvr's store has
// observed (from its relist or a watch bookmark), or "" when the manager has no entry
// for gvr. It is the ingest equivalent of the highest object resourceVersion a typed
// lister would expose: for a kind whose objects share one cluster-wide RV counter (the
// core group), it advances on every add/update/delete the reflector sees, so a snapshot
// domain can fold it into its monotonic version watermark in place of the per-object RV
// it can no longer read from the dropped typed objects.
func (m *IngestManager) StoreResourceVersion(gvr schema.GroupVersionResource) string {
	store := m.StoreFor(gvr)
	if store == nil {
		return ""
	}
	return store.LastStoreSyncResourceVersion()
}

// Tracks reports whether the manager has an entry (a registered reflector + store) for gvr.
// A consumer that waits on per-GVR sync uses this to avoid blocking on a kind the manager has
// no entry for — whose HasSyncedFor is false forever (an unavailable client/scheme at
// registration), which would otherwise wedge a wait-for-all-synced gate.
func (m *IngestManager) Tracks(gvr schema.GroupVersionResource) bool {
	m.mu.Lock()
	_, ok := m.entries[gvr]
	m.mu.Unlock()
	return ok
}

// HasSyncedFor reports whether gvr's store has SETTLED — synced or degraded past the
// sync deadline (see entrySettled) — or false when the manager has no entry for gvr.
// Consumers that read only specific GVRs (the catalog reading the quotas kinds, the
// cut domains' per-GVR ResourcesSettled gate) use this rather than the whole-manager
// HasSynced, so one stuck kind degrades only the domains that need it.
func (m *IngestManager) HasSyncedFor(gvr schema.GroupVersionResource) bool {
	m.mu.Lock()
	e, ok := m.entries[gvr]
	m.mu.Unlock()
	if !ok {
		return false
	}
	if e.onDemand.Load() {
		// On-demand reflectors are excluded from the deadline-degrade (the catalog falls
		// back to LIST until they sync, so there is nothing to degrade); report the raw
		// store sync directly.
		return e.store.HasSynced()
	}
	return m.entrySettled(e)
}

// ResourceReadinessFor reports the data-availability state for one ingest
// source. Unlike HasSyncedFor, deadline degradation is not reported as ready:
// it releases the liveness gate while keeping downstream snapshot envelopes
// visibly partial until the store completes a real initial sync.
func (m *IngestManager) ResourceReadinessFor(gvr schema.GroupVersionResource) refresh.ResourceReadiness {
	m.mu.Lock()
	e, ok := m.entries[gvr]
	m.mu.Unlock()
	if !ok {
		return refresh.ResourceReadinessUnavailable
	}
	if e.allPartsSkipped() {
		return refresh.ResourceReadinessUnavailable
	}
	if e.store.HasSynced() {
		return refresh.ResourceReadinessReady
	}
	if e.onDemand.Load() {
		return refresh.ResourceReadinessPending
	}
	// entrySettled owns the one-shot deadline transition and warning. Re-check
	// the concrete state afterward rather than treating settlement itself as
	// data availability.
	_ = m.entrySettled(e)
	if e.store.HasSynced() {
		return refresh.ResourceReadinessReady
	}
	if e.degraded.Load() {
		return refresh.ResourceReadinessDegraded
	}
	return refresh.ResourceReadinessPending
}

// RawHasSyncedFor reports whether gvr's store has completed an actual initial
// sync. Unlike HasSyncedFor it does not treat deadline degradation as data
// availability, so aggregate consumers can distinguish loading from unavailable.
func (m *IngestManager) RawHasSyncedFor(gvr schema.GroupVersionResource) bool {
	store := m.StoreFor(gvr)
	return store != nil && store.HasSynced()
}

// PermissionSkippedFor reports whether gvr's reflector was permission-skipped at Start —
// the identity cannot list+watch the kind, so its store is settled but PERMANENTLY empty
// for this identity (until a rebuild re-evaluates permissions). Consumers use this to
// mark the kind's data as permission-unavailable instead of rendering silent zeros; it is
// deliberately distinct from deadline-degrade, which is a liveness state, not a
// permission state. False for untracked GVRs and before Start.
func (m *IngestManager) PermissionSkippedFor(gvr schema.GroupVersionResource) bool {
	m.mu.Lock()
	e, ok := m.entries[gvr]
	m.mu.Unlock()
	if !ok {
		return false
	}
	return e.allPartsSkipped()
}

// resyncDisabled documents that ingest reflectors run with no periodic resync:
// the store is always current, and a relist only happens on watch expiry/error.
// It exists so the 0 passed to cache.NewNamedReflector reads as a deliberate
// choice rather than a magic number.
const resyncDisabled = time.Duration(0)

// InitialSyncDurations reports, per tracked GVR, how long the kind's initial relist
// took from Start to the store's first sync. Kinds that have not synced (skipped,
// degraded, still listing) are absent. It exists to answer, from a live run, WHICH
// kinds dominate the cold-start window — the per-kind relist telemetry the startup
// perf work needs before any transport-level parallelization is attempted.
func (m *IngestManager) InitialSyncDurations() map[schema.GroupVersionResource]time.Duration {
	m.startedAtMu.Lock()
	startedAt := m.startedAt
	m.startedAtMu.Unlock()
	if startedAt.IsZero() {
		return nil
	}
	entries := m.entriesSnapshot()
	out := make(map[schema.GroupVersionResource]time.Duration, len(entries))
	for gvr, e := range entries {
		if syncedAt := e.store.SyncedAt(); !syncedAt.IsZero() && syncedAt.After(startedAt) {
			out[gvr] = syncedAt.Sub(startedAt)
		}
	}
	return out
}

// logInitialSyncSummary logs ONE per-cluster line naming the slowest initial relists
// once the manager settles, so a live run can identify the kinds that dominate the
// first-connect window without a debugger. It exits quietly when ctx ends first.
func (m *IngestManager) logInitialSyncSummary(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for !m.HasSynced() {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	durations := m.InitialSyncDurations()
	type kindDuration struct {
		gvr schema.GroupVersionResource
		d   time.Duration
	}
	sorted := make([]kindDuration, 0, len(durations))
	for gvr, d := range durations {
		sorted = append(sorted, kindDuration{gvr: gvr, d: d})
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].d > sorted[j].d })
	const maxNamed = 8
	parts := make([]string, 0, maxNamed)
	for i, kd := range sorted {
		if i == maxNamed {
			break
		}
		parts = append(parts, fmt.Sprintf("%s=%dms", kd.gvr.Resource, kd.d.Milliseconds()))
	}
	klog.Infof("ingest initial sync settled for cluster %s: %d kind(s) synced; slowest: %s",
		m.meta.ClusterName, len(durations), strings.Join(parts, " "))
}
