package snapshot

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
)

func TestEventScopeOneReadableNamespaceDoesNotAuthorizeAnother(t *testing.T) {
	ctx := func(domain string) context.Context {
		checker := permissions.NewCheckerWithReview("red", 0, func(_ context.Context, _, _, verb, ns string) (bool, error) {
			if ns == "pending" {
				return false, context.DeadlineExceeded
			}
			return ns == "readable" || ns == "list-only" && verb == "list", nil
		})
		checker.SetScope([]string{"readable", "blocked", "list-only", "pending"}, func(_, resource string) bool { return resource == "events" })
		decision, err := domainpermissions.NewRuntimeAccess().Check(t.Context(), domain, checker)
		require.NoError(t, err)
		require.True(t, decision.Allowed)
		return domainpermissions.WithAllowedResources(t.Context(), domain, decision.AllowedResources)
	}
	var events []*corev1.Event
	for _, ns := range []string{"readable", "blocked", "list-only", "pending"} {
		for _, obj := range []corev1.ObjectReference{
			{APIVersion: "v1", Kind: "Node", Name: "worker"},
			{APIVersion: "v1", Kind: "Pod", Name: "demo", Namespace: ns},
		} {
			events = append(events, &corev1.Event{
				ObjectMeta:     metav1.ObjectMeta{Name: obj.Name, Namespace: ns},
				InvolvedObject: obj,
			})
		}
	}
	t.Run("object events", func(t *testing.T) {
		builder := &ObjectEventsBuilder{client: fake.NewClientset(), events: newEventStore(t, ClusterMeta{}, events...)}
		c := ctx(objectEventsDomain)
		_, err := builder.Build(c, "blocked:/v1:Pod:demo")
		require.True(t, errorstatus.IsPermissionDenied(err))
		snap, err := builder.Build(c, "readable:/v1:Pod:demo")
		require.NoError(t, err)
		require.Len(t, snap.Payload.(ObjectEventsSnapshotPayload).Events, 1)
		snap, err = builder.Build(c, "__cluster__:/v1:Node:worker")
		require.NoError(t, err)
		rows := snap.Payload.(ObjectEventsSnapshotPayload).Events
		require.Len(t, rows, 1)
		require.Equal(t, "readable", rows[0].Ref.Namespace)
	})
	t.Run("unsynced scoped store cannot fall back to a cluster-wide list", func(t *testing.T) {
		client := fake.NewClientset()
		for _, event := range events {
			require.NoError(t, client.Tracker().Add(event))
		}
		builder := &ObjectEventsBuilder{client: client, events: projectingEventStore{store: ingest.NewProjectingStore(NewEventIngestProjector(ClusterMeta{}))}}
		page, err := builder.Build(ctx(objectEventsDomain), "__cluster__:/v1:Node:worker")
		require.NoError(t, err)
		var listed, returned []string
		for _, action := range client.Actions() {
			require.True(t, action.Matches("list", "events"))
			listed = append(listed, action.GetNamespace())
		}
		for _, row := range page.Payload.(ObjectEventsSnapshotPayload).Events {
			returned = append(returned, row.Ref.Namespace)
		}
		require.ElementsMatch(t, []string{"readable", "list-only"}, listed)
		require.ElementsMatch(t, listed, returned)
	})
	// Both tables share one reflector. Keep the denied partitions in its
	// initial list to model a warm store surviving a permission change.
	manager := ingestManagerForTest(t)
	meta := ClusterMeta{ClusterID: "red"}
	require.True(t, manager.RegisterReflector(EventGVR, EventGVK, NewEventIngestProjector(meta), false))
	reg := domain.New()
	bell := newRecordingBell()
	t.Cleanup(bell.Stop)
	_, err := RegisterNamespaceEventsDomain(reg, manager, meta, bell)
	require.NoError(t, err)
	_, err = RegisterClusterEventsDomain(reg, manager, meta, bell)
	require.NoError(t, err)
	list := make([]any, len(events))
	for i, event := range events {
		list[i] = event
	}
	require.NoError(t, manager.StoreFor(EventGVR).Replace(list, "1"))

	t.Run("namespace events", func(t *testing.T) {
		c := ctx(namespaceEventsDomainName)
		_, err := reg.Build(c, namespaceEventsDomainName, "namespace:blocked")
		require.True(t, errorstatus.IsPermissionDenied(err))
		_, err = reg.Build(c, namespaceEventsDomainName, "namespace:pending")
		require.Error(t, err)
		require.False(t, errorstatus.IsPermissionDenied(err))
		snap, err := reg.Build(c, namespaceEventsDomainName, "namespace:all")
		require.NoError(t, err)
		rows := snap.Payload.(NamespaceEventsSnapshot).Rows
		require.NotEmpty(t, snap.Payload.(NamespaceEventsSnapshot).Issues)
		require.Len(t, rows, 1)
		require.Equal(t, "readable", rows[0].Ref.Namespace)
	})
	t.Run("cluster events", func(t *testing.T) {
		snap, err := reg.Build(ctx(clusterEventsDomainName), clusterEventsDomainName, "")
		require.NoError(t, err)
		rows := snap.Payload.(ClusterEventsSnapshot).Rows
		require.NotEmpty(t, snap.Payload.(ClusterEventsSnapshot).Issues)
		require.Len(t, rows, 1)
		require.Equal(t, "readable", rows[0].Ref.Namespace)
	})
}
