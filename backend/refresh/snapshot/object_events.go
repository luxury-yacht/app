package snapshot

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	eventres "github.com/luxury-yacht/app/backend/resources/events"
)

const objectEventsDomain = "object-events"

// ObjectEventsBuilder reads each Event partition from its authorized,
// synced reflector or directly from the API with LIST permission.
type ObjectEventsBuilder struct {
	client kubernetes.Interface
	events eventStore
}

// ObjectEventSummary captures the fields the frontend needs for object events.
type ObjectEventSummary struct {
	Ref                     resourcemodel.ResourceRef            `json:"ref"`
	Metadata                *resourcemodel.ResourceTableMetadata `json:"metadata,omitempty"`
	ResourceVersion         string                               `json:"resourceVersion"`
	EventType               string                               `json:"eventType"`
	Reason                  string                               `json:"reason"`
	Message                 string                               `json:"message"`
	Count                   int32                                `json:"count"`
	FirstTimestamp          time.Time                            `json:"firstTimestamp"`
	LastTimestamp           time.Time                            `json:"lastTimestamp"`
	Source                  string                               `json:"source"`
	InvolvedObjectName      string                               `json:"involvedObjectName"`
	InvolvedObjectKind      string                               `json:"involvedObjectKind"`
	InvolvedObjectNamespace string                               `json:"involvedObjectNamespace"`
	InvolvedObjectUID       string                               `json:"involvedObjectUid"`
	InvolvedObject          *resourcemodel.ResourceLink          `json:"involvedObject,omitempty"`
}

// ObjectEventsSnapshotPayload contains the events list for the object.
type ObjectEventsSnapshotPayload struct {
	ClusterMeta
	Events     []ObjectEventSummary `json:"events"`
	directList bool
}

// NeedsRecheck keeps an observed page current when a direct LIST supplied
// any of its partitions. Those partitions have no Event change signal.
func (p ObjectEventsSnapshotPayload) NeedsRecheck() bool { return p.directList }

// RegisterObjectEventsDomain registers the object-events domain.
//
// It returns the change notifier that replaces the Object Panel Events tab's
// poll: the events store the builder reads feeds it (the sink is added here,
// before the reflectors start), and it rings bell. The notifier is nil when
// there is no ingest manager (unit tests; the API-list path has no push
// source, and the poll covers it).
func RegisterObjectEventsDomain(
	reg *domain.Registry,
	client kubernetes.Interface,
	ingestManager *ingest.IngestManager,
	bell doorbell.Bell,
) (*ObjectEventsChangeNotifier, error) {
	if client == nil {
		return nil, fmt.Errorf("kubernetes client is required for object events domain")
	}
	builder := &ObjectEventsBuilder{client: client}
	var notifier *ObjectEventsChangeNotifier
	if ingestManager != nil {
		notifier = NewObjectEventsChangeNotifier(bell)
		if !ingestManager.AddBundleSink(EventGVR, notifier) {
			return nil, fmt.Errorf("%s: events ingest store is unavailable", objectEventsDomain)
		}
		builder.events = ingestManager
	}
	if err := reg.Register(refresh.DomainConfig{
		Name:          objectEventsDomain,
		BuildSnapshot: builder.Build,
	}); err != nil {
		return nil, err
	}
	return notifier, nil
}

func (b *ObjectEventsBuilder) Build(ctx context.Context, scope string) (*refresh.Snapshot, error) {
	identity, err := refresh.ParseObjectScope(scope)
	if err != nil {
		return nil, err
	}
	if err := requireEventAccess(ctx, objectEventsDomain, identity.Namespace); err != nil {
		return nil, err
	}
	sources, err := b.eventSources(ctx, identity.Namespace)
	if err != nil {
		return nil, err
	}
	meta := ClusterMetaFromContext(ctx)
	var records []eventRecord
	if len(sources.stored) > 0 {
		records = storedEventRecords(b.events, func(fact *EventFact) bool {
			return fact.involves(identity.Namespace, identity.GVK.Group, identity.GVK.Kind, identity.Name)
		})
		records = slices.DeleteFunc(records, func(record eventRecord) bool {
			return !sources.stored[""] && !sources.stored[record.summary.Ref.Namespace]
		})
	}
	version := maxEventRecordVersion(records)
	for _, ns := range sources.list {
		listed, rv, err := b.listEventsFromAPI(ctx, meta, ns, identity)
		if err != nil {
			return nil, err
		}
		records = append(records, listed...)
		version = max(version, rv)
	}
	return buildObjectEventsSnapshot(meta, scope, records, version, len(sources.list) > 0), nil
}

type objectEventSources struct {
	stored map[string]bool
	list   []string
}

// The Event namespace and the involved object's namespace differ for
// cluster-scoped objects. Only an unscoped reader may issue Events("").
func (b *ObjectEventsBuilder) eventSources(ctx context.Context, namespace string) (objectEventSources, error) {
	grants, checked := domainpermissions.AllowedResourcesFromContext(ctx, objectEventsDomain)
	namespaces := grants.ScopedNamespaces(EventGVR.Group, EventGVR.Resource)
	scopedClusterObject := namespace == "" && len(namespaces) > 0
	if !scopedClusterObject {
		namespaces = []string{namespace}
	}
	ready := b.partitionReady(ctx)
	sources := objectEventSources{stored: make(map[string]bool)}
	for _, ns := range namespaces {
		if checked && !grants.AllowsInNamespace(EventGVR.Group, EventGVR.Resource, ns) {
			continue
		}
		watched := !checked || grants.AllowsWatchInNamespace(EventGVR.Group, EventGVR.Resource, ns)
		switch {
		case watched && ready(ns):
			sources.stored[ns] = true
		case watched && scopedClusterObject && !eventsStoreSynced(b.events):
			return objectEventSources{}, errorstatus.ClusterNotReady(fmt.Errorf("scoped events cache has not finished syncing"))
		default:
			sources.list = append(sources.list, ns)
		}
	}
	return sources, nil
}

func (b *ObjectEventsBuilder) partitionReady(ctx context.Context) func(string) bool {
	parts := namespaceReadinessFor(ctx, EventGVR.Group, EventGVR.Resource)
	if len(parts) > 0 {
		return func(ns string) bool { return parts[ns] == refresh.ResourceReadinessReady }
	}
	state := resourceReadinessFor(ctx, EventGVR.Group, EventGVR.Resource)
	ready := state == refresh.ResourceReadinessReady || state == refresh.ResourceReadinessUnknown && eventsStoreSynced(b.events)
	return func(string) bool { return ready }
}

func (b *ObjectEventsBuilder) listEventsFromAPI(ctx context.Context, meta ClusterMeta, namespace string, identity refresh.ObjectScopeIdentity) ([]eventRecord, uint64, error) {
	selectors := []fields.Selector{
		fields.OneTermEqualSelector("involvedObject.name", identity.Name),
		fields.OneTermEqualSelector("involvedObject.kind", identity.GVK.Kind),
	}
	if identity.Namespace != "" {
		selectors = append(selectors, fields.OneTermEqualSelector("involvedObject.namespace", identity.Namespace))
	}
	// A field selector cannot match a group across versions, so two CRDs
	// sharing a Kind+namespace+name are told apart after the list.
	fieldSelector := fields.AndSelectors(selectors...).String()

	list, err := b.client.CoreV1().Events(namespace).List(
		ctx,
		metav1.ListOptions{
			FieldSelector: fieldSelector,
		},
	)
	if err != nil {
		return nil, 0, err
	}

	project := newEventRecordProjector(meta.ClusterID)
	records := make([]eventRecord, 0, len(list.Items))
	for i := range list.Items {
		record := project(&list.Items[i])
		if record.fact.involves(identity.Namespace, identity.GVK.Group, identity.GVK.Kind, identity.Name) {
			records = append(records, record)
		}
	}
	version := parseSnapshotResourceVersion(list.ResourceVersion)
	return records, version, nil
}

// involves reports whether the Event is about the object: namespace, kind, and
// name match the way the object's event key does (case-insensitive namespace
// and kind, trimmed), then the group.
func (f *EventFact) involves(namespace, group, kind, name string) bool {
	involvedName := strings.TrimSpace(f.InvolvedName)
	if involvedName == "" || involvedName != strings.TrimSpace(name) {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(f.InvolvedNamespace), strings.TrimSpace(namespace)) ||
		!strings.EqualFold(strings.TrimSpace(f.InvolvedKind), strings.TrimSpace(kind)) {
		return false
	}
	return involvedAPIGroupMatches(f.InvolvedAPIVersion, group)
}

// involvedAPIGroupMatches reports whether an event's involved object belongs
// to the requested API group. An event recorded without an apiVersion cannot
// name a group, so it matches; kind, namespace, and name already did. API
// group names are case-sensitive per RFC 1123.
func involvedAPIGroupMatches(apiVersion, group string) bool {
	apiVersion = strings.TrimSpace(apiVersion)
	if apiVersion == "" {
		return true
	}
	eventGroup, _ := resourcemodel.SplitAPIVersion(apiVersion)
	return eventGroup == group
}

func buildObjectEventsSnapshot(meta ClusterMeta, scope string, records []eventRecord, version uint64, directList bool) *refresh.Snapshot {
	kept := make([]eventRecord, 0, len(records))
	for _, record := range records {
		if record.fact.InvolvedName != "" {
			kept = append(kept, record)
		}
	}
	// Truncation keeps the most recently observed events.
	sort.SliceStable(kept, func(i, j int) bool { return compareEventRecordOrder(kept[i], kept[j]) < 0 })
	totalItems := len(kept)
	summaries := make([]ObjectEventSummary, 0, min(totalItems, config.SnapshotObjectEventsLimit))
	for _, record := range kept[:min(totalItems, config.SnapshotObjectEventsLimit)] {
		summaries = append(summaries, convertObjectEvent(meta, record))
	}

	payload := ObjectEventsSnapshotPayload{ClusterMeta: meta, Events: summaries, directList: directList}

	stats := refresh.SnapshotStats{
		ItemCount: len(summaries),
	}
	if totalItems > len(summaries) {
		stats.Truncated = true
		stats.TotalItems = totalItems
		stats.Warnings = []string{fmt.Sprintf("Showing most recent %d of %d events", len(summaries), totalItems)}
	}

	return &refresh.Snapshot{
		Domain:  objectEventsDomain,
		Scope:   scope,
		Version: version,
		Payload: payload,
		Stats:   stats,
	}
}

func buildObjectEventIndexKey(namespace, kind, name string) string {
	return strings.ToLower(strings.TrimSpace(namespace)) +
		"|" +
		strings.ToLower(strings.TrimSpace(kind)) +
		"|" +
		strings.TrimSpace(name)
}

// maxEventRecordVersion is the newest resourceVersion among the records, or
// their newest creation time when none has a numeric resourceVersion.
func maxEventRecordVersion(records []eventRecord) uint64 {
	var version uint64
	for _, record := range records {
		if v := eventRecordVersion(record.summary); v > version {
			version = v
		}
	}
	return version
}

func eventRecordVersion(summary objectcatalog.Summary) uint64 {
	if parsed, err := strconv.ParseUint(summary.ResourceVersion, 10, 64); err == nil {
		return parsed
	}
	created, err := time.Parse(time.RFC3339, summary.CreationTimestamp)
	if err != nil {
		return 0
	}
	return uint64(created.UnixNano())
}

func convertObjectEvent(meta ClusterMeta, record eventRecord) ObjectEventSummary {
	fact := record.fact
	return ObjectEventSummary{
		Ref:                     record.summary.Ref,
		Metadata:                record.summary.Metadata,
		ResourceVersion:         record.summary.ResourceVersion,
		EventType:               fact.Type,
		Reason:                  strings.TrimSpace(fact.Reason),
		Message:                 strings.TrimSpace(fact.Message),
		Count:                   fact.Count,
		FirstTimestamp:          timeFromUnixNanos(fact.FirstObserved),
		LastTimestamp:           timeFromUnixNanos(fact.LastObserved),
		Source:                  fact.Source,
		InvolvedObjectName:      fact.InvolvedName,
		InvolvedObjectKind:      fact.InvolvedKind,
		InvolvedObjectNamespace: fact.InvolvedNamespace,
		InvolvedObjectUID:       fact.InvolvedUID,
		InvolvedObject:          eventres.ObjectLink(meta.ClusterID, fact.involvedObject()),
	}
}
