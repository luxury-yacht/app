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
	clientfeatures "k8s.io/client-go/features"
	clientfeaturestesting "k8s.io/client-go/features/testing"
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
	// lingering objects stay, terminating, after their next delete until a read
	// has seen them; terminating objects can't be written meanwhile.
	lingering   map[string]bool
	terminating map[string]bool
	// forbidden objects can't be read.
	forbidden map[string]bool
	// credentials are the Authorization and Impersonate-User headers sent.
	credentials []string
}

func newHelmCluster(t *testing.T) *helmCluster {
	t.Helper()
	c := &helmCluster{
		objects:     map[string]runtime.Object{},
		lingering:   map[string]bool{},
		terminating: map[string]bool{},
		forbidden:   map[string]bool{},
	}
	c.server = httptest.NewServer(c)
	t.Cleanup(func() {
		c.server.CloseClientConnections()
		c.server.Close()
	})
	// Helm caches discovery under the user's home unless told otherwise.
	t.Setenv("KUBECACHEDIR", t.TempDir())
	// Helm's hook readiness check lists, then watches. This cluster answers a
	// plain list and an idle watch, not a streamed first load.
	clientfeaturestesting.SetFeatureDuringTest(t, clientfeatures.WatchListClient, false)
	return c
}

const helmClusterNamespace = "/api/v1/namespaces/default/"

func (c *helmCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if watch := r.URL.Query().Get("watch"); watch == "true" || watch == "1" {
		// Nothing changes while a test waits, so a watch stays open and idle.
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, header := range []string{"Authorization", "Impersonate-User"} {
		if value := r.Header.Get(header); value != "" {
			c.credentials = append(c.credentials, header+": "+value)
		}
	}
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
	case "/openapi/v3":
		// Helm validates hook manifests; a cluster that takes fieldValidation
		// validates them itself, so its schema isn't needed.
		reply(map[string]any{"paths": map[string]any{"api/v1": map[string]string{"serverRelativeURL": "/openapi/v3/api/v1?hash=1"}}})
		return
	case "/openapi/v3/api/v1":
		reply(helmClusterOpenAPI)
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

// helmClusterOpenAPI says the cluster validates ConfigMap patches itself.
var helmClusterOpenAPI = map[string]any{
	"openapi": "3.0.0",
	"info":    map[string]string{"title": "Kubernetes", "version": "v1.38.0"},
	"paths": map[string]any{
		"/api/v1/namespaces/{namespace}/configmaps/{name}": map[string]any{
			"patch": map[string]any{
				"x-kubernetes-group-version-kind": map[string]string{"group": "", "version": "v1", "kind": "ConfigMap"},
				"parameters":                      []map[string]string{{"name": "fieldValidation", "in": "query"}},
			},
		},
	},
}

func replyJSON(w http.ResponseWriter, value any) { _ = json.NewEncoder(w).Encode(value) }

func replyStatus(w http.ResponseWriter, code int32, reason metav1.StatusReason) {
	w.WriteHeader(int(code))
	replyJSON(w, metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Reason: reason, Code: code})
}

func (c *helmCluster) serveObject(w http.ResponseWriter, r *http.Request, key string) {
	if r.Method == http.MethodPost || r.Method == http.MethodPut || isApply(r) {
		c.write(w, r, key)
		return
	}
	if !strings.Contains(key, "/") {
		c.serveList(w, key)
		return
	}
	if c.forbidden[key] {
		replyStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden)
		return
	}
	object, ok := c.objects[key]
	if !ok {
		replyStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
		return
	}
	switch {
	case r.Method == http.MethodDelete && c.lingering[key]:
		delete(c.lingering, key)
		c.terminating[key] = true
	case r.Method == http.MethodDelete:
		delete(c.objects, key)
	case c.terminating[key]:
		// The read sees the object terminating; it is gone after that.
		delete(c.objects, key)
		delete(c.terminating, key)
	}
	replyJSON(w, object)
}

// isApply reports a server-side apply, which creates the object if it is missing.
func isApply(r *http.Request) bool {
	return r.Method == http.MethodPatch && r.Header.Get("Content-Type") == "application/apply-patch+yaml"
}

func (c *helmCluster) write(w http.ResponseWriter, r *http.Request, key string) {
	object, name, err := sentObject(r)
	if err != nil {
		replyStatus(w, http.StatusBadRequest, metav1.StatusReasonBadRequest)
		return
	}
	if r.Method == http.MethodPost {
		key += "/" + name
	}
	if c.terminating[key] {
		// A new object can't take the name while the old one is still being deleted.
		replyStatus(w, http.StatusConflict, metav1.StatusReasonAlreadyExists)
		return
	}
	c.objects[key] = object
	replyJSON(w, object)
}

var helmClusterListKinds = map[string]string{"secrets": "SecretList", "configmaps": "ConfigMapList"}

func (c *helmCluster) serveList(w http.ResponseWriter, collection string) {
	kind, ok := helmClusterListKinds[collection]
	if !ok {
		replyStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
		return
	}
	items := []runtime.Object{}
	for key, object := range c.objects {
		if strings.HasPrefix(key, collection+"/") {
			items = append(items, object)
		}
	}
	replyJSON(w, map[string]any{"kind": kind, "apiVersion": "v1", "metadata": map[string]string{"resourceVersion": "1"}, "items": items})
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

// lingerAfterDelete keeps key visible, terminating, after its next delete until
// a read has seen it, as an object with finalizers or dependents stays.
func (c *helmCluster) lingerAfterDelete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lingering[key] = true
}

func (c *helmCluster) forbid(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forbidden[key] = true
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

// Helm deletes only objects it can read and that still carry the release's
// ownership marks. The delete succeeds without the others, so the user has to
// be told what stayed in the cluster, and the app log has to name it too.
func TestReleaseDeleteReportsObjectsItLeavesBehind(t *testing.T) {
	owned := map[string]string{"meta.helm.sh/release-name": "demo", "meta.helm.sh/release-namespace": "default"}
	managed := map[string]string{"app.kubernetes.io/managed-by": "Helm"}
	for name, tt := range map[string]struct {
		object     *corev1.ConfigMap
		unreadable bool
		kept       bool
	}{
		"owned by the release":         {object: configMapObject(managed, owned)},
		"taken over by a user":         {object: configMapObject(nil, nil), kept: true},
		"owned but unreadable to user": {object: configMapObject(managed, owned), unreadable: true, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			cluster := newHelmCluster(t)
			rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
			rel.Manifest = configMapManifest("two")
			cluster.store(t, rel)
			cluster.put("configmaps/demo", tt.object)
			if tt.unreadable {
				cluster.forbid("configmaps/demo")
			}
			logger := &warningLogger{}

			leftBehind, err := cluster.service(t, logger).DeleteRelease("default", "demo")
			require.NoError(t, err)

			require.False(t, cluster.has("secrets/sh.helm.release.v1.demo.v1"), "the release record is gone")
			require.Equal(t, tt.kept, cluster.has("configmaps/demo"))
			if !tt.kept {
				require.Empty(t, leftBehind)
				require.Empty(t, logger.warnings)
				return
			}
			require.Contains(t, leftBehind, "[ConfigMap] demo")
			require.Len(t, logger.warnings, 1)
			require.Contains(t, logger.warnings[0], "ConfigMap")
			require.Contains(t, logger.warnings[0], "demo")
		})
	}
}

// Helm's command line takes a cluster address, token and identity from HELM_*
// environment variables. The app must act on the cluster the user selected, so
// a stray variable in its environment can't send a delete somewhere else or
// under another identity.
func TestReleaseActionsIgnoreHelmConnectionOverrides(t *testing.T) {
	cluster := newHelmCluster(t)
	var decoyRequests []string
	var decoyMu sync.Mutex
	decoy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decoyMu.Lock()
		defer decoyMu.Unlock()
		decoyRequests = append(decoyRequests, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(decoy.Close)
	for name, value := range map[string]string{
		"HELM_KUBEAPISERVER":                decoy.URL,
		"HELM_KUBETOKEN":                    "decoy-token",
		"HELM_KUBEASUSER":                   "decoy-user",
		"HELM_KUBEASGROUPS":                 "decoy-group",
		"HELM_KUBECONTEXT":                  "decoy-context",
		"HELM_KUBEINSECURE_SKIP_TLS_VERIFY": "true",
	} {
		t.Setenv(name, value)
	}
	rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	cluster.store(t, rel)

	_, err := cluster.service(t, nil).DeleteRelease("default", "demo")
	require.NoError(t, err)

	require.False(t, cluster.has("secrets/sh.helm.release.v1.demo.v1"), "the selected cluster's release is deleted")
	require.Empty(t, decoyRequests)
	require.Empty(t, cluster.credentials, "the selected kubeconfig's user sends no token or impersonation")
}

const hookManifest = "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo-hook\n  annotations:\n    helm.sh/hook: pre-delete,pre-rollback\ndata:\n  value: hook\n"

// Helm deletes a chart hook left by an earlier run before it creates the hook
// again. An object with finalizers or dependents stays, terminating, after the
// delete, and the cluster refuses a new object under its name until it is
// gone, so Helm has to wait for it as Helm v3 did.
func TestReleaseActionsWaitForAnEarlierHookToBeDeleted(t *testing.T) {
	for name, run := range map[string]func(*Service) error{
		"delete": func(s *Service) error {
			_, err := s.DeleteRelease("default", "demo")
			return err
		},
		"rollback": func(s *Service) error { return s.RollbackRelease("default", "demo", 1) },
	} {
		t.Run(name, func(t *testing.T) {
			cluster := newHelmCluster(t)
			for version := 1; version <= 2; version++ {
				rel := buildTestRelease("demo", "default", version, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
				rel.ApplyMethod = string(release.ApplyMethodServerSideApply)
				rel.Hooks = []*release.Hook{{
					Name: "demo-hook", Kind: "ConfigMap", Path: "demo/templates/hook.yaml", Manifest: hookManifest,
					Events: []release.HookEvent{release.HookPreDelete, release.HookPreRollback},
				}}
				if version == 1 {
					rel.Info.Status = releasecommon.StatusSuperseded
				}
				cluster.store(t, rel)
			}
			earlier := configMapObject(nil, map[string]string{"helm.sh/hook": "pre-delete,pre-rollback"})
			earlier.Name = "demo-hook"
			cluster.put("configmaps/demo-hook", earlier)
			cluster.lingerAfterDelete("configmaps/demo-hook")

			require.NoError(t, run(cluster.service(t, nil)))
			require.True(t, cluster.has("configmaps/demo-hook"), "the hook ran again")
		})
	}
}
