package backend

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/stretchr/testify/require"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func tokenFor(t *testing.T, subject string) string {
	t.Helper()
	claims, err := json.Marshal(map[string]any{"iss": "https://issuer", "sub": subject, "exp": time.Now().UnixNano()})
	require.NoError(t, err)
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"none"}`)) + "." + encode(claims) + "." + encode([]byte("signature"))
}

func certificateFor(t *testing.T, user string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: user, Organization: []string{"team"}}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// Tools renew the credentials of an account all the time, so applying those can wait. A
// user who switches to another account must not go on acting as the previous one.
func TestActionsWaitForAnotherAccountButNotForRenewedCredentials(t *testing.T) {
	type user = clientcmdapi.AuthInfo
	helper := func(profile string) *clientcmdapi.ExecConfig {
		return &clientcmdapi.ExecConfig{
			APIVersion: "client.authentication.k8s.io/v1", Command: "helper", InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
			Env: []clientcmdapi.ExecEnvVar{{Name: "PROFILE", Value: profile}},
		}
	}
	login := func(refresh, subject string) *clientcmdapi.AuthProviderConfig {
		return &clientcmdapi.AuthProviderConfig{Name: "oidc", Config: map[string]string{
			"client-id": "app", "idp-issuer-url": "https://issuer", "refresh-token": refresh, "id-token": tokenFor(t, subject),
		}}
	}
	for name, test := range map[string]struct {
		before, after func(*user)
		renamed       bool
		wait          bool
	}{
		"a renewed token":             {before: func(u *user) { u.Token = tokenFor(t, "admin") }, after: func(u *user) { u.Token = tokenFor(t, "admin") }},
		"a renewed login":             {before: func(u *user) { u.AuthProvider = login("first", "admin") }, after: func(u *user) { u.AuthProvider = login("second", "admin") }},
		"a renewed certificate":       {before: func(u *user) { u.ClientCertificateData = certificateFor(t, "admin") }, after: func(u *user) { u.ClientCertificateData = certificateFor(t, "admin") }},
		"a token for another account": {before: func(u *user) { u.Token = tokenFor(t, "admin") }, after: func(u *user) { u.Token = tokenFor(t, "viewer") }, wait: true},
		"a login as another account":  {before: func(u *user) { u.AuthProvider = login("first", "admin") }, after: func(u *user) { u.AuthProvider = login("first", "viewer") }, wait: true},
		"a certificate for another":   {before: func(u *user) { u.ClientCertificateData = certificateFor(t, "admin") }, after: func(u *user) { u.ClientCertificateData = certificateFor(t, "viewer") }, wait: true},
		"a login command for another": {before: func(u *user) { u.Exec = helper("admin") }, after: func(u *user) { u.Exec = helper("viewer") }, wait: true},
		"another user of the file":    {before: func(*user) {}, after: func(*user) {}, renamed: true, wait: true},
		"an account that it acts as":  {before: func(*user) {}, after: func(u *user) { u.Impersonate = "viewer" }, wait: true},
		"the credentials taken out":   {before: func(u *user) { u.Token = "first" }, after: func(u *user) { u.Token = "" }, wait: true},
		"a certificate for the token": {before: func(u *user) { u.Token = "first" }, after: func(u *user) { u.Token, u.ClientCertificateData = "", certificateFor(t, "admin") }, wait: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "edited")
			setUser := func(change func(*user)) {
				f.rewrite("edited", func(content *clientcmdapi.Config) {
					current := content.AuthInfos["test-user"]
					current.ClientKeyData = []byte("key")
					change(current)
					if current.ClientCertificateData == nil {
						current.ClientKeyData = nil
					}
				})
			}
			setUser(func(u *user) { u.Token = ""; test.before(u) })
			services, _ := f.openOnServer("edited")
			// The account's own credentials were renewed just before, so another renewal
			// is applied later.
			setUser(test.before)
			f.rewrite("edited", func(content *clientcmdapi.Config) { content.Contexts["edited"].Namespace = "renewed" })
			f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
			f.settle()
			f.requireServed("edited")
			require.Equal(t, "edited", <-services.started)

			hold := make(chan struct{})
			load := sync.OnceFunc(func() { close(hold) })
			t.Cleanup(load)
			services.setHold("edited", hold)
			setUser(test.after)
			if test.renamed {
				f.rewrite("edited", func(content *clientcmdapi.Config) {
					content.AuthInfos["viewer"] = content.AuthInfos["test-user"]
					content.Contexts["edited"].AuthInfo = "viewer"
				})
			}
			f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
			if !test.wait {
				_, err := f.actionServer("edited")
				require.NoError(t, err)
				return
			}
			f.requireActionsWait("edited")
			// It does not have to wait for the renewals either.
			select {
			case <-services.started:
			case <-time.After(5 * time.Second):
				t.Fatal("the other account is not used yet")
			}
			load()
			f.settle()
			f.requireServed("edited")
			_, err := f.actionServer("edited")
			require.NoError(t, err)
		})
	}
}

// The user can have changed anything in a file that the app cannot read. The tab stays
// open, since an editor or a copy may only be halfway.
func TestActionsWaitWhileTheKubeconfigCannotBeRead(t *testing.T) {
	for name, movesServer := range map[string]bool{"then as it was": false, "then with another server": true} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "edited")
			_, old := f.openOnServer("edited")
			content, err := os.ReadFile(f.path("edited"))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(f.path("edited"), append([]byte("{"), content...), 0o600))
			f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
			f.requireActionsWait("edited")
			f.settle()
			f.requireActionsWait("edited")
			require.Equal(t, []string{f.tab("edited")}, f.Workspace.GetSelectedKubeconfigs())

			want := old.URL
			if movesServer {
				next := newAnsweringServer(t, http.StatusServiceUnavailable)
				next.answers.Store(true)
				want = next.URL
			}
			restored := strings.ReplaceAll(string(content), old.URL, want)
			require.NoError(t, os.WriteFile(f.path("edited"), []byte(restored), 0o600))
			f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
			f.settle()
			f.requireServed("edited")
			server, err := f.actionServer("edited")
			require.NoError(t, err)
			require.Equal(t, want, server)
		})
	}
}

func (f *kubeconfigRecoveryFixture) recheck(name string) *time.Timer {
	f.Workspace.kubeconfigChangesMu.Lock()
	defer f.Workspace.kubeconfigChangesMu.Unlock()
	return f.Workspace.kubeconfigRechecks[f.path(name)]
}

// requireRecheck stands for the time until the app looks at the kubeconfig again.
func (f *kubeconfigRecoveryFixture) requireRecheck(name string) {
	f.t.Helper()
	require.Eventually(f.t, func() bool { return f.recheck(name) != nil }, 5*time.Second, time.Millisecond, "nothing looks at the kubeconfig again")
	f.recheck(name).Reset(0)
}

// On macOS the watcher cannot watch a file that it may not open, so it does not report
// that the user may read the file again.
func TestActionsWorkAgainWhenNothingReportsTheMendedKubeconfig(t *testing.T) {
	for name, meanwhile := range map[string]func(*kubeconfigRecoveryFixture){
		"nothing else happens": func(*kubeconfigRecoveryFixture) {},
		// This lists the mended file again, but says nothing about it.
		"another kubeconfig is written": func(f *kubeconfigRecoveryFixture) {
			f.Workspace.handleKubeconfigChange([]string{f.path("other")})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "edited", "other")
			f.openOnServer("edited")
			path := f.path("edited")
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, append([]byte("{"), content...), 0o600))
			f.Workspace.handleKubeconfigChange([]string{path})
			f.settle()
			first := f.recheck("edited")
			f.requireRecheck("edited")
			require.Eventually(t, func() bool { return f.recheck("edited") != nil && f.recheck("edited") != first }, 5*time.Second, time.Millisecond, "the app looks only once")
			f.requireActionsWait("edited")

			require.NoError(t, os.WriteFile(path, content, 0o600))
			meanwhile(f)
			f.requireRecheck("edited")
			require.Eventually(t, func() bool { _, err := f.actionServer("edited"); return err == nil }, 5*time.Second, time.Millisecond)
			f.settle()
			require.Nil(t, f.recheck("edited"), "the app goes on looking at a file that it can read")
		})
	}
}

// The watcher can miss this one too, for example when a volume goes away.
func TestActionsWaitOnceARebuildCannotReadTheKubeconfig(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited")
	f.openOnServer("edited")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go f.ClusterRuntime.consumeIntents(ctx, f.Workspace.consumeClusterRuntimeIntent)
	content, err := os.ReadFile(f.path("edited"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(f.path("edited"), append([]byte("{"), content...), 0o600))

	_ = f.Workspace.rebuildClusterTransport(f.ClusterRuntime.seedTransportIntent(clusterIDOf(f.tab("edited"))))

	f.requireActionsWait("edited")
	require.Eventually(t, func() bool { return f.recheck("edited") != nil }, 5*time.Second, time.Millisecond, "the workspace is not told")
	require.NoError(t, os.WriteFile(f.path("edited"), content, 0o600))
	f.recheck("edited").Reset(0)
	require.Eventually(t, func() bool { _, err := f.actionServer("edited"); return err == nil }, 5*time.Second, time.Millisecond)
	f.settle()
	f.requireServed("edited")
}

// A login helper can write the kubeconfig each time its cluster connects, also while an
// earlier renewal still loads.
func TestAServerEditDoesNotWaitForALoginHelper(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited")
	services, _ := f.openOnServer("edited")
	hold := make(chan struct{})
	load := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(load)
	services.setHold("edited", hold)
	f.edit("edited")
	require.Equal(t, "edited", <-services.started)
	f.requireActionsWait("edited")
	f.edit("edited")
	load()
	f.settle()
	f.requireServed("edited")
	// The earlier build finished with a different opaque token. Its clients
	// must not release actions waiting for the second edit.
	f.requireActionsWait("edited")

	next := newAnsweringServer(t, http.StatusServiceUnavailable)
	next.answers.Store(true)
	f.pointAtServer("edited", next.URL, "")
	f.settle()
	server, err := f.actionServer("edited")
	require.NoError(t, err)
	require.Equal(t, next.URL, server)
}

// The permission checks that ended while the kubeconfig could not be used are asked again
// only when the app says so. An expired login can come in between.
func TestPermissionChecksAreAskedAgainAfterALoginInBetween(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited")
	var asked atomic.Int32
	f.Refresh.emitEventFn = func(event string, _ ...any) {
		if event == clusterPermissionsChangedEventName {
			asked.Add(1)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go f.ClusterRuntime.consumeIntents(ctx, f.Workspace.consumeClusterRuntimeIntent)
	server := newAnsweringServer(t, http.StatusUnauthorized)
	server.answers.Store(true)
	f.pointAt("edited", server.Server)
	authority := filepath.Join(f.dir, "ca.crt")
	require.NoError(t, os.WriteFile(authority, testCertificate(t), 0o600))
	f.rewrite("edited", func(content *clientcmdapi.Config) {
		cluster := content.Clusters["test-cluster"]
		cluster.InsecureSkipTLSVerify, cluster.CertificateAuthority = false, authority
	})
	require.Nil(t, f.open("edited"))
	f.requireServed("edited")
	f.settle()
	t.Cleanup(f.clients("edited").authManager.Shutdown)
	require.NoError(t, os.Rename(authority, authority+".moved"))
	f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
	f.settle()
	f.requireActionsWait("edited")

	server.answers.Store(false)
	require.NoError(t, os.Rename(authority+".moved", authority))
	f.reconnectAttempts()()
	f.settle()
	require.False(t, f.clients("edited").authManager.IsValid())
	asked.Store(0)
	server.answers.Store(true)
	f.ClusterRuntime.RetryClusterAuth(clusterIDOf(f.tab("edited")))
	require.Eventually(t, func() bool { return asked.Load() > 0 }, 5*time.Second, time.Millisecond)
	f.requireServed("edited")
	f.settle()
}

// rewrittenDuringBuild writes another kubeconfig while clients are built, and puts the
// first one back afterwards.
type rewrittenDuringBuild struct {
	workspaceClusterRuntime
	rewrite, revert func()
}

func (r *rewrittenDuringBuild) buildClusterClientsWithContext(ctx context.Context, reading kubeconfigReading, meta ClusterMeta) (*clusterClients, error) {
	r.rewrite()
	defer r.revert()
	return r.workspaceClusterRuntime.buildClusterClientsWithContext(ctx, reading, meta)
}

type rewrittenDuringRebuild struct {
	refreshClusterRuntime
	rewrite, revert func()
}

func (r *rewrittenDuringRebuild) buildClusterClientsWithManager(ctx context.Context, reading kubeconfigReading, meta ClusterMeta, manager *authstate.Manager) (*clusterClients, error) {
	r.rewrite()
	defer r.revert()
	return r.refreshClusterRuntime.buildClusterClientsWithManager(ctx, reading, meta, manager)
}

// A change that comes while the clients are built must not leave them with a server that
// the app takes for another one: nothing would ever correct it.
func TestClientsUseTheKubeconfigTheyAreKnownToUse(t *testing.T) {
	for name, rebuilds := range map[string]bool{"when a tab connects": false, "when it reconnects": true} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "edited")
			named, passing := newAnsweringServer(t, http.StatusServiceUnavailable), newAnsweringServer(t, http.StatusServiceUnavailable)
			named.answers.Store(true)
			passing.answers.Store(true)
			f.pointAt("edited", named.Server)
			content, err := os.ReadFile(f.path("edited"))
			require.NoError(t, err)
			write := func(server string) func() {
				return func() {
					require.NoError(t, os.WriteFile(f.path("edited"), []byte(strings.ReplaceAll(string(content), named.URL, server)), 0o600))
				}
			}
			if !rebuilds {
				f.Workspace.clusterRuntime = &rewrittenDuringBuild{workspaceClusterRuntime: f.runtime, rewrite: write(passing.URL), revert: write(named.URL)}
			}
			require.Nil(t, f.open("edited"))
			f.requireServed("edited")
			f.settle()
			t.Cleanup(f.clients("edited").authManager.Shutdown)
			if rebuilds {
				original := f.Refresh.clusterRuntime
				f.Refresh.clusterRuntime = &rewrittenDuringRebuild{refreshClusterRuntime: original, rewrite: write(passing.URL), revert: write(named.URL)}
				require.NoError(t, f.Workspace.rebuildClusterTransport(f.ClusterRuntime.seedTransportIntent(clusterIDOf(f.tab("edited")))))
			}
			f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
			f.settle()
			f.requireServed("edited")

			server, err := f.actionServer("edited")
			require.NoError(t, err)
			require.Equal(t, named.URL, server)
		})
	}
}
