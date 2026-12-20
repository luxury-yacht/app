package helm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	releasecommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"

	"github.com/luxury-yacht/app/backend/resources/common"
)

// helmCluster serves the Secrets and ConfigMaps of one namespace over HTTP, so
// a test can run Helm's own client, storage and discovery, as production does.
type helmCluster struct {
	server *httptest.Server

	mu      sync.Mutex
	objects map[string]runtime.Object
	// configMapWrites are the requests that changed a ConfigMap.
	configMapWrites []*http.Request
}

func newHelmCluster(t *testing.T) *helmCluster {
	t.Helper()
	c := &helmCluster{objects: map[string]runtime.Object{}}
	c.server = httptest.NewServer(c)
	t.Cleanup(c.server.Close)
	// Helm caches discovery under the user's home unless told otherwise.
	t.Setenv("KUBECACHEDIR", t.TempDir())
	return c
}

const helmClusterNamespace = "/api/v1/namespaces/default/"

func (c *helmCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	reply := func(value any) { _ = json.NewEncoder(w).Encode(value) }
	switch r.URL.Path {
	case "/version":
		reply(map[string]string{"major": "1", "minor": "38", "gitVersion": "v1.38.0"})
		return
	case "/api":
		reply(metav1.APIVersions{TypeMeta: metav1.TypeMeta{Kind: "APIVersions"}, Versions: []string{"v1"}})
		return
	case "/apis":
		reply(metav1.APIGroupList{TypeMeta: metav1.TypeMeta{Kind: "APIGroupList", APIVersion: "v1"}})
		return
	case "/api/v1":
		verbs := metav1.Verbs{"get", "list", "create", "update", "patch", "delete"}
		reply(metav1.APIResourceList{
			TypeMeta: metav1.TypeMeta{Kind: "APIResourceList", APIVersion: "v1"}, GroupVersion: "v1",
			APIResources: []metav1.APIResource{
				{Name: "configmaps", SingularName: "configmap", Namespaced: true, Kind: "ConfigMap", Verbs: verbs},
				{Name: "secrets", SingularName: "secret", Namespaced: true, Kind: "Secret", Verbs: verbs},
			},
		})
		return
	}
	key, ok := strings.CutPrefix(r.URL.Path, helmClusterNamespace)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet && strings.HasPrefix(key, "configmaps") {
		c.configMapWrites = append(c.configMapWrites, r)
	}
	c.serveObject(w, r, key)
}

func (c *helmCluster) serveObject(w http.ResponseWriter, r *http.Request, key string) {
	reply := func(value any) { _ = json.NewEncoder(w).Encode(value) }
	fail := func(code int32, reason metav1.StatusReason) {
		w.WriteHeader(int(code))
		reply(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Reason: reason, Code: code})
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut:
		object, name, err := sentObject(r)
		if err != nil {
			fail(http.StatusBadRequest, metav1.StatusReasonBadRequest)
			return
		}
		if r.Method == http.MethodPost {
			key += "/" + name
		}
		c.objects[key] = object
		reply(object)
		return
	}
	if key == "secrets" {
		items := []runtime.Object{}
		for name, object := range c.objects {
			if strings.HasPrefix(name, "secrets/") {
				items = append(items, object)
			}
		}
		reply(map[string]any{"kind": "SecretList", "apiVersion": "v1", "metadata": map[string]string{"resourceVersion": "1"}, "items": items})
		return
	}
	object, ok := c.objects[key]
	if !ok {
		fail(http.StatusNotFound, metav1.StatusReasonNotFound)
		return
	}
	if r.Method == http.MethodDelete {
		delete(c.objects, key)
	}
	reply(object)
}

// sentObject decodes a written object, which typed clients send as protobuf.
func sentObject(r *http.Request) (runtime.Object, string, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "", err
	}
	object, gvk, err := clientgoscheme.Codecs.UniversalDeserializer().Decode(body, nil, nil)
	if err != nil {
		return nil, "", err
	}
	object.GetObjectKind().SetGroupVersionKind(*gvk)
	accessor, err := meta.Accessor(object)
	if err != nil {
		return nil, "", err
	}
	return object, accessor.GetName(), nil
}

func (c *helmCluster) put(key string, object runtime.Object) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.objects[key] = object
}

func (c *helmCluster) has(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.objects[key]
	return ok
}

// store writes a release revision with Helm's own storage driver.
func (c *helmCluster) store(t *testing.T, rel *release.Release) {
	t.Helper()
	client, err := kubernetes.NewForConfig(&rest.Config{Host: c.server.URL})
	require.NoError(t, err)
	key := "sh.helm.release.v1." + rel.Name + ".v" + string(rune('0'+rel.Version))
	require.NoError(t, driver.NewSecrets(client.CoreV1().Secrets(rel.Namespace)).Create(key, rel))
}

// service is the production service: nothing between it and the cluster is
// replaced.
func (c *helmCluster) service(t *testing.T, logger common.Logger) *Service {
	t.Helper()
	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "`+c.server.URL+`"}}]
users: [{name: u, user: {}}]
contexts: [{name: ctx, context: {cluster: c, user: u}}]
current-context: ctx
`), 0o600))
	return NewService(Dependencies{Common: common.Dependencies{
		EnsureClient:       func(string) error { return nil },
		SelectedKubeconfig: kubeconfig,
		SelectedContext:    "ctx",
		Logger:             logger,
	}})
}

func configMapManifest(value string) string {
	return "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\ndata:\n  value: " + value + "\n"
}

func configMapObject(labels, annotations map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default", ResourceVersion: "1", Labels: labels, Annotations: annotations},
		Data:       map[string]string{"value": "two"},
	}
}

// Releases installed with Helm v3 must still open in the object panel.
func TestReleaseDetailsReadAHelm3ReleaseFromTheCluster(t *testing.T) {
	cluster := newHelmCluster(t)
	stored := helm3ReleaseSecret()
	cluster.put("secrets/"+stored.Name, stored)
	service := cluster.service(t, nil)

	details, err := service.ReleaseDetails(context.Background(), "default", "demo")
	require.NoError(t, err)
	require.Equal(t, 3, details.Revision)
	require.Equal(t, "demo-1.2.3", details.Chart)
	require.Equal(t, "deployed", details.Status)
	require.Equal(t, "All good", details.Notes)
	require.Len(t, details.History, 1)
	require.Len(t, details.Resources, 1)

	values, _, err := service.ReleaseValues("default", "demo")
	require.NoError(t, err)
	require.EqualValues(t, 3, values.Merged["replicaCount"])
	require.EqualValues(t, 1, values.Defaults["replicaCount"])
}

// The helm CLI applies a release's objects on the server as field manager
// "helm". A rollback under any other name would conflict with every field the
// CLI set, and the cluster would refuse it.
func TestRollbackAppliesAsTheHelmFieldManager(t *testing.T) {
	cluster := newHelmCluster(t)
	for version, value := range map[int]string{1: "one", 2: "two"} {
		rel := buildTestRelease("demo", "default", version, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
		rel.Manifest = configMapManifest(value)
		rel.ApplyMethod = string(release.ApplyMethodServerSideApply)
		if version == 1 {
			rel.Info.Status = releasecommon.StatusSuperseded
		}
		cluster.store(t, rel)
	}
	cluster.put("configmaps/demo", configMapObject(nil, nil))

	require.NoError(t, cluster.service(t, nil).RollbackRelease("default", "demo", 1))

	require.NotEmpty(t, cluster.configMapWrites)
	for _, write := range cluster.configMapWrites {
		require.Equal(t, http.MethodPatch, write.Method)
		require.Equal(t, "application/apply-patch+yaml", write.Header.Get("Content-Type"))
		require.Equal(t, "helm", write.URL.Query().Get("fieldManager"))
	}
	require.True(t, cluster.has("secrets/sh.helm.release.v1.demo.v3"), "the rollback is stored as a new revision")
}

type warningLogger struct {
	recordingHelmLogger
	warnings []string
}

func (l *warningLogger) Warn(message string, _ ...string) { l.warnings = append(l.warnings, message) }

// Helm deletes only objects that still carry the release's ownership marks.
// The delete succeeds without the others, so the app log must name what stayed
// in the cluster.
func TestReleaseDeleteLogsObjectsItLeavesBehind(t *testing.T) {
	owned := map[string]string{"meta.helm.sh/release-name": "demo", "meta.helm.sh/release-namespace": "default"}
	managed := map[string]string{"app.kubernetes.io/managed-by": "Helm"}
	for name, tt := range map[string]struct {
		object *corev1.ConfigMap
		kept   bool
	}{
		"owned by the release": {configMapObject(managed, owned), false},
		"taken over by a user": {configMapObject(nil, nil), true},
	} {
		t.Run(name, func(t *testing.T) {
			cluster := newHelmCluster(t)
			rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
			rel.Manifest = configMapManifest("two")
			cluster.store(t, rel)
			cluster.put("configmaps/demo", tt.object)
			logger := &warningLogger{}

			require.NoError(t, cluster.service(t, logger).DeleteRelease("default", "demo"))

			require.False(t, cluster.has("secrets/sh.helm.release.v1.demo.v1"), "the release record is gone")
			require.Equal(t, tt.kept, cluster.has("configmaps/demo"))
			if !tt.kept {
				require.Empty(t, logger.warnings)
				return
			}
			require.Len(t, logger.warnings, 1)
			require.Contains(t, logger.warnings[0], "ConfigMap")
			require.Contains(t, logger.warnings[0], "demo")
		})
	}
}
