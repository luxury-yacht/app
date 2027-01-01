package system

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clienttesting "k8s.io/client-go/testing"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// The page TTL can outlive a permission. Losing WATCH must switch away
// from the stored page before the next read, even while it is cached.
func TestObjectEventCacheRechecksWatchAndListSeparately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newIngestHarness(t)
		event := &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Namespace: "prod", Name: "web.1"},
			InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: "prod", Name: "web"},
		}
		require.NoError(t, h.store(t, eventGVR).Add(event))
		start := time.Now()
		checker := permissions.NewCheckerWithReview("c1", time.Second, func(_ context.Context, _, _, verb, _ string) (bool, error) {
			return time.Since(start) < time.Second || verb == "list" && time.Since(start) < 3*time.Second, nil
		})
		service := snapshot.NewServiceWithPermissions(h.subsystem.Registry, nil, h.subsystem.ClusterMeta, checker)
		service.SetFeedHub(NewCooledFeedHub())
		defer service.Retire()
		read := func() (*refresh.Snapshot, error) {
			return service.Build(t.Context(), "object-events", "c1|prod:/v1:Pod:web")
		}
		before, err := read()
		require.NoError(t, err)
		require.Len(t, before.Payload.(snapshot.ObjectEventsSnapshotPayload).Events, 1)
		time.Sleep(2 * time.Second)
		after, err := read()
		require.NoError(t, err)
		require.Empty(t, after.Payload.(snapshot.ObjectEventsSnapshotPayload).Events)
		time.Sleep(2 * time.Second)
		_, err = read()
		require.True(t, errorstatus.IsPermissionDenied(err))
	})
}

// Only the direct source lacks an Event change signal. The same watch must
// see additions and removals before the old page expires, then stop on close.
func TestObjectEventWatchRefreshesOnlyTheListFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newIngestHarnessReviewing(t, func(a authorizationv1.ResourceAttributes) bool {
			return a.Resource != "events" || a.Namespace == "watched" || a.Verb == "list"
		}, "listed", "watched")
		h.store(t, eventGVR).MarkPartitionSynced("watched")
		open := func(ns string) *resourcestream.Subscription {
			t.Helper()
			sub, err := h.subsystem.ResourceStream.WatchQuery(t.Context(), h.subsystem.SnapshotService, "object-events", "c1|"+ns+":/v1:Pod:web")
			require.NoError(t, err)
			t.Cleanup(sub.Cancel)
			return sub
		}
		read := func(sub *resourcestream.Subscription) []snapshot.ObjectEventSummary {
			t.Helper()
			select {
			case msg := <-sub.Updates:
				require.NotNil(t, msg.Result, "error %v", msg.ErrorDetails)
				return msg.Result.Payload.(snapshot.ObjectEventsSnapshotPayload).Events
			case <-time.After(4 * time.Second):
				t.Fatal("no replacement for observed Event list")
				return nil
			}
		}
		listed, watched := open("listed"), open("watched")
		require.Empty(t, read(listed))
		require.Empty(t, read(watched))
		client := h.kube.CoreV1().Events("listed")
		event, err := client.Create(t.Context(), &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Namespace: "listed", Name: "web.1", ResourceVersion: "1"},
			InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: "listed", Name: "web"},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
		require.Len(t, read(listed), 1)
		event.Count = 2
		event.ResourceVersion = "2"
		_, err = client.Update(t.Context(), event, metav1.UpdateOptions{})
		require.NoError(t, err)
		updated := read(listed)
		require.Len(t, updated, 1)
		require.Equal(t, int32(2), updated[0].Count)
		require.NoError(t, client.Delete(t.Context(), "web.1", metav1.DeleteOptions{}))
		require.Empty(t, read(listed))
		listed.Cancel()
		synctest.Wait()
		h.kube.ClearActions()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		require.Empty(t, watched.Updates)
		require.Empty(t, h.kube.Actions())
	})
}

// A skipped Event reflector leaves no store for the Object Panel to read.
// A direct LIST can still supply the tab, including later changes.
func TestObjectEventsWithoutWatchUseCurrentLists(t *testing.T) {
	server := newReflectorAPIServer(t)
	server.Allow(func(a authorizationv1.ResourceAttributes) bool {
		return a.Group != "metrics.k8s.io" && (a.Resource != "events" || a.Verb == "list")
	})
	event := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: "prod", Name: "orders.1"},
		InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Name: "orders", Namespace: "prod"},
	}
	server.Create(t, event)
	h := newReflectorHarness(t, server, "")
	require.True(t, h.subsystem.IngestManager.PermissionSkippedFor(eventGVR))
	const scope = "prod:/v1:Pod:orders"
	require.Equal(t, []string{"orders.1"}, objectEventNames(t, h, scope))
	server.Delete(t, event)
	result, err := h.subsystem.SnapshotService.Build(refresh.WithCacheBypass(t.Context()), "object-events", "c1|"+scope)
	require.NoError(t, err)
	require.Empty(t, result.Payload.(snapshot.ObjectEventsSnapshotPayload).Events)
	_, err = h.subsystem.SnapshotService.Build(t.Context(), "namespace-events", "c1|namespace:prod")
	require.True(t, errorstatus.IsPermissionDenied(err))
}

func TestObjectEventsSelectStoreOrListPerNamespace(t *testing.T) {
	h := newIngestHarnessReviewing(t, func(a authorizationv1.ResourceAttributes) bool {
		return a.Resource != "events" || a.Namespace == "watched" || a.Namespace == "listed" && a.Verb == "list"
	}, "watched", "listed", "blocked")
	event := func(namespace, name string, involved corev1.ObjectReference) *corev1.Event {
		return &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, InvolvedObject: involved}
	}
	node := corev1.ObjectReference{APIVersion: "v1", Kind: "Node", Name: "worker"}
	for _, ns := range []string{"watched", "listed", "blocked", "outside"} {
		h.store(t, eventGVR).MarkPartitionSynced(ns)
		pod := corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Name: "orders", Namespace: ns}
		for _, obj := range []corev1.ObjectReference{pod, node} {
			require.NoError(t, h.store(t, eventGVR).Add(event(ns, "old-"+obj.Name, obj)))
			_, err := h.kube.CoreV1().Events(ns).Create(t.Context(), event(ns, "current-"+obj.Name, obj), metav1.CreateOptions{})
			require.NoError(t, err)
		}
	}
	h.kube.ClearActions()
	read := func(scope string) []string {
		t.Helper()
		result, err := h.subsystem.SnapshotService.Build(t.Context(), "object-events", "c1|"+scope)
		require.NoError(t, err)
		var names []string
		for _, row := range result.Payload.(snapshot.ObjectEventsSnapshotPayload).Events {
			names = append(names, row.Ref.Namespace+"/"+row.Ref.Name)
		}
		return names
	}
	require.Equal(t, []string{"watched/old-orders"}, read("watched:/v1:Pod:orders"))
	require.Equal(t, []string{"listed/current-orders"}, read("listed:/v1:Pod:orders"))
	require.ElementsMatch(t, []string{"watched/old-worker", "listed/current-worker"}, read("__cluster__:/v1:Node:worker"))
	for _, ns := range []string{"blocked", "outside"} {
		_, err := h.subsystem.SnapshotService.Build(t.Context(), "object-events", "c1|"+ns+":/v1:Pod:orders")
		require.True(t, errorstatus.IsPermissionDenied(err))
	}
	for _, action := range h.kube.Actions() {
		if action.Matches("list", "events") {
			require.Equal(t, "listed", action.GetNamespace())
		}
	}
	// A slow watch in another namespace cannot delay a direct read.
	h.subsystem.SnapshotService.(*snapshot.Service).SetFeedHub(newIngestHub(&recordingHubManager{
		stores:    map[schema.GroupVersionResource]*ingest.ProjectingStore{eventGVR: h.store(t, eventGVR)},
		readiness: refresh.ResourceReadinessPending,
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	snap, err := h.subsystem.SnapshotService.Build(ctx, "object-events", "c1|listed:/v1:Pod:orders")
	require.NoError(t, err)
	require.Len(t, snap.Payload.(snapshot.ObjectEventsSnapshotPayload).Events, 1)
}

func TestClusterObjectEventsListOnlyTheUnsyncedAuthorizedPartition(t *testing.T) {
	h := newUnstartedIngestHarness(t, func(a authorizationv1.ResourceAttributes) authorizationv1.SubjectAccessReviewStatus {
		return authorizationv1.SubjectAccessReviewStatus{Allowed: a.Namespace != "blocked"}
	}, "ready", "pending", "blocked")
	store := h.store(t, eventGVR)
	event := func(ns, name string) *corev1.Event {
		return &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Namespace: ns, Name: name},
			InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Node", Name: "worker"},
		}
	}
	require.NoError(t, store.PartitionView("ready").Replace([]any{event("ready", "stored")}, "1"))
	require.NoError(t, store.Add(event("pending", "stale")))
	require.False(t, store.HasSynced())
	require.NoError(t, h.kube.Tracker().Add(event("pending", "listed")))
	h.kube.ClearActions()
	read := func() []string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		page, err := h.subsystem.SnapshotService.Build(ctx, "object-events", "c1|__cluster__:/v1:Node:worker")
		require.NoError(t, err)
		var names []string
		for _, event := range page.Payload.(snapshot.ObjectEventsSnapshotPayload).Events {
			names = append(names, event.Ref.Namespace+"/"+event.Ref.Name)
		}
		return names
	}
	require.ElementsMatch(t, []string{"ready/stored", "pending/listed"}, read())
	require.NoError(t, store.PartitionView("pending").Replace([]any{event("pending", "synced")}, "2"))
	require.ElementsMatch(t, []string{"ready/stored", "pending/synced"}, read())
	var lists []string
	for _, action := range h.kube.Actions() {
		if action.Matches("list", "events") {
			lists = append(lists, action.GetNamespace())
			selector := action.(clienttesting.ListAction).GetListRestrictions().Fields
			name, ok := selector.RequiresExactMatch("involvedObject.name")
			require.True(t, ok)
			require.Equal(t, "worker", name)
			kind, ok := selector.RequiresExactMatch("involvedObject.kind")
			require.True(t, ok)
			require.Equal(t, "Node", kind)
		}
	}
	require.Equal(t, []string{"pending"}, lists)
}

func objectEventNames(t *testing.T, h *reflectorHarness, scope string) []string {
	t.Helper()
	snap, err := h.subsystem.SnapshotService.Build(context.Background(), "object-events", "c1|"+scope)
	require.NoError(t, err)
	payload, ok := snap.Payload.(snapshot.ObjectEventsSnapshotPayload)
	require.True(t, ok, "payload %T", snap.Payload)
	names := make([]string, 0, len(payload.Events))
	for _, event := range payload.Events {
		names = append(names, event.Ref.Name)
	}
	return names
}

// An Event change rings the involved object's Events tab after the events
// store holds it, and the ring invalidates the cached object-events page first,
// so the refetch it triggers serves the change. A sibling object's tab stays
// silent.
func TestObjectEventsDoorbellRefetchServesTheStoredEvent(t *testing.T) {
	server := newReflectorAPIServer(t)
	h := newReflectorHarness(t, server, "")
	sub := h.subscribe(t, "object-events", "team-a:/v1:Pod:web-1")
	other := h.subscribe(t, "object-events", "team-a:/v1:Pod:other")
	require.Empty(t, objectEventNames(t, h, "team-a:/v1:Pod:web-1"), "prime the cache")

	server.Create(t, &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: "team-a", Name: "web-1.evt"},
		InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: "team-a", Name: "web-1"},
		Reason:         "BackOff",
		Type:           corev1.EventTypeWarning,
		LastTimestamp:  metav1.NewTime(time.Now()),
	})

	select {
	case update := <-sub.Updates:
		require.Equal(t, "object-events", update.Domain)
		require.Equal(t, "team-a:/v1:Pod:web-1", update.Scope)
		require.Equal(t, resourcestream.SourceEvent, update.Source)
		require.Equal(t, resourcestream.SignalChanged, update.Signal)
		require.NotEmpty(t, update.Version)
	case <-time.After(3 * time.Second):
		t.Fatal("expected an object-events doorbell update")
	}
	require.Equal(t, []string{"web-1.evt"}, objectEventNames(t, h, "team-a:/v1:Pod:web-1"),
		"the doorbell must have invalidated the cached object-events page")
	requireQuiet(t, 750*time.Millisecond, map[string]*resourcestream.Subscription{"sibling object": other})
}
