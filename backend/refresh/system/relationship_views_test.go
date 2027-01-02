package system

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luxury-yacht/app/backend/kind/kindregistry"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
)

// Let the page serve before its optional HPA join. An empty first LIST
// still has to clear the scale guard for this namespace.
func TestWorkloadsObserveAnEmptyDelayedAutoscalerPartition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newIngestHarness(t, "team-a")
		for _, descriptor := range kindregistry.All {
			gvr := descriptor.Identity.GVR()
			if store := h.subsystem.IngestManager.StoreFor(gvr); store != nil && gvr != snapshot.HPAGVR {
				store.MarkPartitionSynced("team-a")
			}
		}
		require.NoError(t, h.store(t, deploymentGVR).Add(teamDeployment("web")))
		sub, err := h.subsystem.ResourceStream.WatchQuery(t.Context(), h.subsystem.SnapshotService, "namespace-workloads", "c1|namespace:team-a")
		require.NoError(t, err)
		defer sub.Cancel()
		read := func() *bool {
			t.Helper()
			select {
			case msg := <-sub.Updates:
				require.NotNil(t, msg.Result)
				page := msg.Result.Payload.(snapshot.NamespaceWorkloadsSnapshot)
				require.Len(t, page.Rows, 1)
				return page.Rows[0].HPAManaged
			case <-time.After(6 * time.Second):
				t.Fatal("missing updated HPA management status")
				return nil
			}
		}
		require.Nil(t, read())
		require.NoError(t, h.store(t, snapshot.HPAGVR).PartitionView("team-a").Replace(nil, "2"))
		managed := read()
		require.NotNil(t, managed)
		require.False(t, *managed)
	})
}

// An HPA move changes two workloads. A second HPA keeps the old target
// managed until the last controller is gone, even across a resumed watch.
func TestWorkloadPageTracksSharedAndRetargetedAutoscalers(t *testing.T) {
	const domain = "namespace-workloads"
	const page = "namespace:team-a?limit=50&sort=name&sortDirection=asc"
	server := newReflectorAPIServer(t)
	server.Create(t, teamDeployment("api"))
	server.Create(t, teamDeployment("web"))
	one := &autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "one"},
		Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: "api"},
			MaxReplicas:    4,
		},
	}
	server.Create(t, one)
	managed := func(api, web bool) func(snapshot.NamespaceWorkloadsSnapshot) bool {
		return func(s snapshot.NamespaceWorkloadsSnapshot) bool {
			return len(s.Rows) == 2 && s.Rows[0].Ref.Name == "api" && s.Rows[1].Ref.Name == "web" &&
				s.Rows[0].HPAManaged != nil && *s.Rows[0].HPAManaged == api &&
				s.Rows[1].HPAManaged != nil && *s.Rows[1].HPAManaged == web
		}
	}
	first := newReflectorHarness(t, server, "")
	snap, err := first.subsystem.SnapshotService.Build(t.Context(), domain, "c1|"+page)
	require.NoError(t, err)
	require.True(t, managed(true, false)(snap.Payload.(snapshot.NamespaceWorkloadsSnapshot)))
	h := newReflectorHarness(t, server, first.spill(t))
	sub := h.subscribe(t, domain, "namespace:team-a")
	second := one.DeepCopy()
	second.Name = "two"
	server.Create(t, second)
	awaitPage(t, h, sub, domain, page, managed(true, false))
	second.Spec.ScaleTargetRef.Name = "web"
	server.Update(t, second)
	awaitPage(t, h, sub, domain, page, managed(true, true))
	server.Delete(t, one)
	awaitPage(t, h, sub, domain, page, managed(false, true))
	server.Delete(t, second)
	awaitPage(t, h, sub, domain, page, managed(false, false))
}

// A Service has no endpoint count of its own. Its page must reflect both the
// old and new groups on a label change and drop the last deleted slice.
func TestNetworkPageMovesReadyAddressesBetweenServices(t *testing.T) {
	const domain = "namespace-network"
	const page = "namespace:team-a?limit=50"
	server := newReflectorAPIServer(t)
	server.Create(t, service("api", "team-a", ""))
	server.Create(t, service("web", "team-a", ""))
	slice := func(name string) *discoveryv1.EndpointSlice {
		s := endpointSlice(name, "team-a", "")
		s.Labels = map[string]string{discoveryv1.LabelServiceName: "api"}
		s.Endpoints = []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.2"}, Conditions: discoveryv1.EndpointConditions{Ready: new(true)}}}
		return s
	}
	one, two := slice("one"), slice("two")
	server.Create(t, one)
	h := newReflectorHarness(t, server, "")
	sub := h.subscribe(t, domain, "namespace:team-a")
	counts := func(api, web int) func(snapshot.NamespaceNetworkSnapshot) bool {
		return func(s snapshot.NamespaceNetworkSnapshot) bool {
			services := map[string]int{}
			for _, row := range s.Rows {
				if row.Ref.Kind != "Service" {
					continue
				}
				services[row.Ref.Name] = 0
				for _, segment := range row.Details {
					if segment.Slot == resourcemodel.DetailSlotCounts {
						services[row.Ref.Name], _ = strconv.Atoi(segment.Value)
					}
				}
			}
			return len(services) == 2 && services["api"] == api && services["web"] == web
		}
	}
	snap, err := h.subsystem.SnapshotService.Build(t.Context(), domain, "c1|"+page)
	require.NoError(t, err)
	require.True(t, counts(1, 0)(snap.Payload.(snapshot.NamespaceNetworkSnapshot)))
	server.Create(t, two)
	awaitPage(t, h, sub, domain, page, counts(2, 0))
	two.Labels[discoveryv1.LabelServiceName] = "web"
	server.Update(t, two)
	awaitPage(t, h, sub, domain, page, counts(1, 1))
	server.Delete(t, one)
	awaitPage(t, h, sub, domain, page, counts(0, 1))
	server.Delete(t, two)
	awaitPage(t, h, sub, domain, page, counts(0, 0))
}
