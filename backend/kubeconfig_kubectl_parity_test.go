package backend

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes"
)

// The tests in this file keep one promise: a kubeconfig that works with kubectl works in
// the app.

func kubeconfigText(server, contextName, contextEntries, users string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- {name: main, cluster: {server: %q}}
contexts:
- {name: %q, context: {cluster: main%s}}
users: %s
`, server, contextName, contextEntries, users)
}

func writeKubeconfigText(t *testing.T, path, text string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func listedKubeconfigs(t *testing.T, app *workspaceCoordinatorTestFixture, folders ...string) []KubeconfigInfo {
	t.Helper()
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths(folders))
	require.NoError(t, app.ClusterRuntime.discoverKubeconfigs())
	found, err := app.ClusterRuntime.GetKubeconfigs()
	require.NoError(t, err)
	return found.Kubeconfigs
}

func TestFolderScanJudgesKubeconfigsByTheirContents(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	dir := t.TempDir()
	names := []string{"memcached-prod.yaml", "dev-token", "credentials.yaml"}
	for _, name := range names {
		createTempKubeconfig(t, dir, name, "ctx")
	}
	// Copies that editors and tools leave behind would each show up as another cluster.
	for _, name := range []string{"config.old", ".prod", "config~"} {
		createTempKubeconfig(t, dir, name, "ctx")
	}
	writeKubeconfigText(t, filepath.Join(dir, "token"), "apiVersion: s3cr3t-value\n")
	writeKubeconfigText(t, filepath.Join(dir, "gke_gcloud_auth_plugin_cache"), `{"access_token":"s3cr3t-value"}`)

	var listed []string
	for _, config := range listedKubeconfigs(t, app, dir) {
		listed = append(listed, config.Name)
	}

	require.ElementsMatch(t, names, listed)
	for _, entry := range app.ClusterRuntime.logger.GetEntries() {
		require.NotContains(t, entry.Message, "s3cr3t-value", "secrets must not reach the application log")
	}
}

// Over http, kubectl never sends a login. Over https it asks for a missing one, which the
// app cannot do.
func TestContextWithoutALoginWorksOverHTTPOnly(t *testing.T) {
	var logins []string
	answer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logins = append(logins, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"major":"1","minor":"37"}`))
	})
	proxy, cluster := httptest.NewServer(answer), httptest.NewTLSServer(answer)
	t.Cleanup(proxy.Close)
	t.Cleanup(cluster.Close)

	for name, test := range map[string]struct {
		server, entries, users string
		reason                 string
	}{
		"http, no user":           {server: proxy.URL, users: "[]"},
		"http, unknown user":      {server: proxy.URL, entries: ", user: gone", users: "[]"},
		"http, unusual namespace": {server: proxy.URL, entries: ", namespace: Not_OK, user: me", users: "[{name: me, user: {}}]"},
		"https, no user":          {server: cluster.URL, users: "[]", reason: "login"},
		"https, unknown user":     {server: cluster.URL, entries: ", user: gone", users: "[]", reason: `"gone"`},
	} {
		t.Run(name, func(t *testing.T) {
			setTestConfigEnv(t)
			app := newWorkspaceCoordinatorTestFixture(t)
			path := writeKubeconfigText(t, filepath.Join(t.TempDir(), "config"),
				kubeconfigText(test.server, "ctx", test.entries, test.users))
			logins = nil

			listed := findKubeconfig(listedKubeconfigs(t, app, filepath.Dir(path)), path, "ctx")
			settings, err := readKubeconfig(kubeconfigSelection{Path: path, Context: "ctx"}).restConfig()

			require.NotNil(t, listed)
			if test.reason != "" {
				require.True(t, listed.Invalid)
				require.Contains(t, listed.InvalidReason, test.reason)
				require.EqualError(t, err, listed.InvalidReason, "the list and the connection must agree")
				return
			}
			require.False(t, listed.Invalid, listed.InvalidReason)
			require.NoError(t, err)
			client, err := kubernetes.NewForConfig(settings)
			require.NoError(t, err)
			_, err = client.Discovery().ServerVersion()
			require.NoError(t, err)
			require.Equal(t, []string{""}, logins)
		})
	}
}

func TestOpensClustersWhoseNamesHaveColonsOrSpaces(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	root := t.TempDir()
	for name, place := range map[string]struct{ folder, context string }{
		"folder with a colon":          {folder: "team:a", context: "arn:aws:eks:eu-west-1:1:cluster/dev"},
		"folder ending in a space":     {folder: "shared ", context: "dev"},
		"context ending in a space":    {folder: "plain", context: "dev "},
		"context that reads as a path": {folder: "team", context: "a/config:dev"},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeKubeconfigText(t, filepath.Join(root, place.folder, "config"),
				kubeconfigText("http://127.0.0.1:1", place.context, "", "[]"))
			listed := findKubeconfig(listedKubeconfigs(t, app, filepath.Dir(path)), path, place.context)
			require.NotNil(t, listed)
			selection := kubeconfigSelection{Path: path, Context: place.context}.String()

			_ = app.Workspace.SetSelectedKubeconfigs([]string{selection}) // No server answers.
			t.Cleanup(func() { require.NoError(t, app.Workspace.SetSelectedKubeconfigs(nil)) })

			require.Equal(t, []string{selection}, app.Workspace.GetSelectedKubeconfigs())
			require.Equal(t, listed.ClusterID, app.Workspace.clusterIDForSelection(selection))
			settings, err := app.Preferences.loadSettingsFile()
			require.NoError(t, err)
			require.Equal(t, []string{selection}, settings.Kubeconfig.Selected, "the next launch opens it again")
		})
	}
}

// A parse error can repeat what the file holds.
func TestBrokenKubeconfigKeepsItsSecretsOutOfLogsAndErrors(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	path := writeKubeconfigText(t, filepath.Join(t.TempDir(), "config"),
		kubeconfigText("http://127.0.0.1:1", "ctx", ", user: me", "[{name: me, user: {}}]"))
	listedKubeconfigs(t, app, filepath.Dir(path))
	selection := kubeconfigSelection{Path: path, Context: "ctx"}
	_ = app.Workspace.SetSelectedKubeconfigs([]string{selection.String()}) // No server answers.
	t.Cleanup(func() { require.NoError(t, app.Workspace.SetSelectedKubeconfigs(nil)) })

	writeKubeconfigText(t, path, "password: *s3cr3t-value\n")
	app.Workspace.handleKubeconfigChange([]string{path})

	require.Eventually(t, func() bool {
		return slices.ContainsFunc(app.ClusterRuntime.logger.GetEntries(), func(entry LogEntry) bool {
			return strings.Contains(entry.Message, "temporarily unreadable")
		})
	}, 5*time.Second, 10*time.Millisecond, "the log says that the kubeconfig of an open cluster broke")
	for _, entry := range app.ClusterRuntime.logger.GetEntries() {
		require.NotContains(t, entry.Message, "s3cr3t-value")
	}
	require.ErrorContains(t, readKubeconfig(selection).err, path)
	require.NotContains(t, readKubeconfig(selection).err.Error(), "s3cr3t-value")
}

// The kubeconfig names a link, and the file behind it arrives later under another name.
func TestCertificateBehindALinkMakesItsKubeconfigUsable(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	dir := t.TempDir()
	path := writeKubeconfigText(t, filepath.Join(dir, "config"), kubeconfigText("https://127.0.0.1:1", "ctx",
		", user: me", "[{name: me, user: {client-certificate: me.crt, client-key: me.crt}}]"))
	require.NoError(t, os.Symlink("credentials-2026.crt", filepath.Join(dir, "me.crt")))
	require.True(t, findKubeconfig(listedKubeconfigs(t, app, dir), path, "ctx").Invalid)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go app.ClusterRuntime.consumeIntents(ctx, app.Workspace.consumeClusterRuntimeIntent)
	require.NoError(t, app.ClusterRuntime.startKubeconfigWatcher())
	t.Cleanup(app.ClusterRuntime.stopKubeconfigWatcher)

	writeKubeconfigText(t, filepath.Join(dir, "credentials-2026.crt"), "certificate")

	require.Eventually(t, func() bool {
		found, err := app.ClusterRuntime.GetKubeconfigs()
		require.NoError(t, err)
		config := findKubeconfig(found.Kubeconfigs, path, "ctx")
		return config != nil && !config.Invalid
	}, 5*time.Second, 20*time.Millisecond)
}

func TestUnnamedContextCannotOpenTheCurrentCluster(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	path := writeKubeconfigText(t, filepath.Join(t.TempDir(), "config"), `apiVersion: v1
kind: Config
clusters:
- {name: one, cluster: {server: "http://127.0.0.1:1"}}
- {name: two, cluster: {server: "http://127.0.0.1:2"}}
contexts:
- {name: "", context: {cluster: one}}
- {name: prod, context: {cluster: two}}
current-context: prod
`)
	listed := listedKubeconfigs(t, app, filepath.Dir(path))

	t.Run("discovery", func(t *testing.T) {
		unnamed := findKubeconfig(listed, path, "")
		require.NotNil(t, unnamed)
		require.True(t, unnamed.Invalid)
		require.NotEmpty(t, unnamed.InvalidReason)
	})
	t.Run("connection", func(t *testing.T) {
		_, err := readKubeconfig(kubeconfigSelection{Path: path}).restConfig()
		require.Error(t, err)
	})
	t.Run("named context still opens", func(t *testing.T) {
		prod := findKubeconfig(listed, path, "prod")
		require.NotNil(t, prod)
		require.False(t, prod.Invalid, prod.InvalidReason)
		settings, err := readKubeconfig(kubeconfigSelection{Path: path, Context: "prod"}).restConfig()
		require.NoError(t, err)
		require.Equal(t, "http://127.0.0.1:2", settings.Host)
	})
}

// kubectl also finds entries that have no name.
func TestUnnamedUserAndClusterAreUsed(t *testing.T) {
	path := writeKubeconfigText(t, filepath.Join(t.TempDir(), "config"), `apiVersion: v1
kind: Config
clusters: [{cluster: {server: "https://127.0.0.1:1"}}]
contexts: [{name: ctx, context: {}}]
users: [{user: {token: unnamed-login}}]
`)

	settings, err := readKubeconfig(kubeconfigSelection{Path: path, Context: "ctx"}).restConfig()

	require.NoError(t, err)
	require.Equal(t, "https://127.0.0.1:1", settings.Host)
	require.Equal(t, "unnamed-login", settings.BearerToken)
}
