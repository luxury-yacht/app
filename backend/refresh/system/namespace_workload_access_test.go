package system

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/luxury-yacht/app/backend/refresh/ingest/ingesttest"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// workloadPresence maps each listed namespace to what the row claims about its
// workloads: "present", "none" (which dims it), or "unknown".
func workloadPresence(t *testing.T, h *reflectorHarness) map[string]string {
	t.Helper()
	snap, err := h.subsystem.SnapshotService.Build(context.Background(), "namespaces", "c1|")
	require.NoError(t, err)
	out := make(map[string]string)
	for _, row := range snap.Payload.(snapshot.NamespaceSnapshot).Namespaces {
		switch {
		case row.WorkloadsUnknown:
			out[row.Ref.Name] = "unknown"
		case row.HasWorkloads:
			out[row.Ref.Name] = "present"
		default:
			out[row.Ref.Name] = "none"
		}
	}
	return out
}

func isWorkloadResource(attrs authorizationv1.ResourceAttributes) bool {
	switch attrs.Group + "/" + attrs.Resource {
	case "/pods", "apps/deployments", "apps/statefulsets", "apps/daemonsets", "batch/jobs", "batch/cronjobs":
		return true
	default:
		return false
	}
}

// A namespace reads as having no workloads only when the identity could have
// seen every kind of them there. Otherwise its absence is a guess, and the
// sidebar would dim a namespace that may be busy.
func TestNamespaceWorkloadAbsenceNeedsAccessToEveryWorkloadKind(t *testing.T) {
	scoped := func(cfg *Config) { cfg.AllowedNamespaces = []string{"busy", "idle", "locked"} }
	tests := []struct {
		name    string
		allow   func(attrs authorizationv1.ResourceAttributes) bool
		options []func(*Config)
		want    map[string]string
	}{
		{
			name:    "one configured namespace denies every workload kind",
			allow:   func(attrs authorizationv1.ResourceAttributes) bool { return attrs.Namespace != "locked" },
			options: []func(*Config){scoped},
			want:    map[string]string{"busy": "present", "idle": "none", "locked": "unknown"},
		},
		{
			name: "every configured namespace denies every workload kind",
			allow: func(attrs authorizationv1.ResourceAttributes) bool {
				return !isWorkloadResource(attrs)
			},
			options: []func(*Config){scoped},
			want:    map[string]string{"busy": "unknown", "idle": "unknown", "locked": "unknown"},
		},
		{
			name: "one configured namespace denies only CronJobs",
			allow: func(attrs authorizationv1.ResourceAttributes) bool {
				return attrs.Resource != "cronjobs" || attrs.Namespace != "locked"
			},
			options: []func(*Config){scoped},
			want:    map[string]string{"busy": "present", "idle": "none", "locked": "unknown"},
		},
		{
			name: "the whole cluster denies every workload kind",
			allow: func(attrs authorizationv1.ResourceAttributes) bool {
				return !isWorkloadResource(attrs)
			},
			want: map[string]string{"busy": "unknown", "idle": "unknown", "locked": "unknown"},
		},
		{
			name:  "the whole cluster is readable",
			allow: func(authorizationv1.ResourceAttributes) bool { return true },
			want:  map[string]string{"busy": "present", "idle": "none", "locked": "present"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := ingesttest.NewAPIServer(t, reflectedBuiltinKinds...)
			server.Allow(func(attrs authorizationv1.ResourceAttributes) bool {
				return attrs.Group != "metrics.k8s.io" && tc.allow(attrs)
			})
			for _, name := range []string{"busy", "idle", "locked"} {
				server.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
			}
			server.Create(t, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "busy"}})
			// The only workload in "locked" is one the identity may not be told about.
			server.Create(t, &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "locked"}})
			h := newReflectorHarness(t, server, "", tc.options...)

			require.Equal(t, tc.want, workloadPresence(t, h))
		})
	}
}

// heldTransport blocks requests for one resource until release closes, as a
// slow LIST would.
type heldTransport struct {
	next     http.RoundTripper
	resource string
	release  <-chan struct{}
}

func (h heldTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/"+h.resource) {
		select {
		case <-h.release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return h.next.RoundTrip(r)
}

// Configured namespaces are listed one by one, and an empty one arrives with no
// row change. The list must still be told, or it goes on showing the namespace
// as unknown or loading until something unrelated changes in the cluster.
func TestConfiguredNamespacesSettleWhenTheirFirstListIsEmpty(t *testing.T) {
	tests := []struct {
		name string
		// held is the one resource that is slow; the identity can read nothing
		// else that feeds a row, so nothing else can ring for it.
		held     string
		readable func(attrs authorizationv1.ResourceAttributes) bool
		settled  func(row snapshot.NamespaceSummary) bool
	}{
		{
			name:     "workloads",
			held:     "cronjobs",
			readable: isWorkloadResource,
			settled:  func(row snapshot.NamespaceSummary) bool { return !row.WorkloadsUnknown },
		},
		{
			name:     "warning events",
			held:     "events",
			readable: func(attrs authorizationv1.ResourceAttributes) bool { return attrs.Resource == "events" },
			settled: func(row snapshot.NamespaceSummary) bool {
				return row.WarningEventsState == snapshot.NamespaceSignalAvailable
			},
		},
		{
			name:     "quota pressure",
			held:     "resourcequotas",
			readable: func(attrs authorizationv1.ResourceAttributes) bool { return attrs.Resource == "resourcequotas" },
			settled: func(row snapshot.NamespaceSummary) bool {
				return row.QuotaPressureState == snapshot.NamespaceSignalAvailable
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := ingesttest.NewAPIServer(t, reflectedBuiltinKinds...)
			server.Allow(tc.readable)
			server.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "idle"}})
			release := make(chan struct{})
			config := server.Config()
			config.WrapTransport = func(next http.RoundTripper) http.RoundTripper {
				return heldTransport{next: next, resource: tc.held, release: release}
			}
			client, err := kubernetes.NewForConfig(config)
			require.NoError(t, err)
			h := newUnstartedReflectorHarness(t, server, "", func(cfg *Config) {
				cfg.KubernetesClient = client
				cfg.AllowedNamespaces = []string{"idle"}
			})
			sub := h.subscribe(t, "namespaces", "")
			h.subsystem.IngestManager.Start(h.ctx)
			require.False(t, tc.settled(onlyNamespaceRow(t, h)), "%s have not been listed yet", tc.held)

			close(release)

			awaitNamespaceRow(t, h, sub, tc.settled)
		})
	}
}

// awaitNamespaceRow reads the row only after a ring, as the frontend does.
func awaitNamespaceRow(t *testing.T, h *reflectorHarness, sub *resourcestream.Subscription, settled func(snapshot.NamespaceSummary) bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-sub.Updates:
			if settled(onlyNamespaceRow(t, h)) {
				return
			}
		case <-deadline:
			t.Fatal("no ring was followed by a read that knows the namespace is empty")
		}
	}
}

func onlyNamespaceRow(t *testing.T, h *reflectorHarness) snapshot.NamespaceSummary {
	t.Helper()
	snap, err := h.subsystem.SnapshotService.Build(context.Background(), "namespaces", "c1|")
	require.NoError(t, err)
	rows := snap.Payload.(snapshot.NamespaceSnapshot).Namespaces
	require.Len(t, rows, 1)
	return rows[0]
}
