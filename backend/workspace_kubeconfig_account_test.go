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
	"strings"
	"sync"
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
		"a token that names nobody":   {before: func(u *user) { u.Token = "first" }, after: func(u *user) { u.Token = "second" }},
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
				require.NoError(t, f.Workspace.rebuildClusterTransport(clusterIDOf(f.tab("edited")), "timeout", nil))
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
