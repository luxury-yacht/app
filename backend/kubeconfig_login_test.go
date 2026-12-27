package backend

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func openIDToken(t *testing.T, subject string, expires time.Time) string {
	t.Helper()
	claims, err := json.Marshal(map[string]any{"iss": "https://issuer", "sub": subject, "exp": expires.Unix()})
	require.NoError(t, err)
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"none"}`)) + "." + encode(claims) + "." + encode([]byte("signature"))
}

// openIDKubeconfig is a kubeconfig whose user logs in with OpenID Connect. Its issuer
// accepts each refresh token once, and its API server remembers who asked.
type openIDKubeconfig struct {
	t         *testing.T
	selection kubeconfigSelection
	issuer    *httptest.Server
	mu        sync.Mutex
	renewals  int
	caller    string
}

func newOpenIDKubeconfig(t *testing.T) *openIDKubeconfig {
	t.Helper()
	k := &openIDKubeconfig{t: t, selection: kubeconfigSelection{Path: filepath.Join(t.TempDir(), "config"), Context: "ctx"}}
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.caller = tokenAccount(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(api.Close)
	used := map[string]bool{}
	mux := http.NewServeMux()
	k.issuer = httptest.NewServer(mux)
	t.Cleanup(k.issuer.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"token_endpoint":"%s/token"}`, k.issuer.URL)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		defer k.mu.Unlock()
		refresh := r.FormValue("refresh_token")
		if used[refresh] {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		used[refresh] = true
		k.renewals++
		subject, _, _ := strings.Cut(refresh, "-")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"a","token_type":"Bearer","id_token":%q,"refresh_token":"%s-%d"}`,
			openIDToken(t, subject, time.Now().Add(time.Hour)), subject, k.renewals)
	})
	content := clientcmdapi.NewConfig()
	content.Clusters["c"] = &clientcmdapi.Cluster{Server: api.URL, InsecureSkipTLSVerify: true}
	content.AuthInfos["u"] = &clientcmdapi.AuthInfo{}
	content.Contexts["ctx"] = &clientcmdapi.Context{Cluster: "c", AuthInfo: "u"}
	require.NoError(t, clientcmd.WriteToFile(*content, k.selection.Path))
	return k
}

func (k *openIDKubeconfig) logIn(refreshToken, idToken string) {
	k.t.Helper()
	content, err := clientcmd.LoadFromFile(k.selection.Path)
	require.NoError(k.t, err)
	settings := map[string]string{"client-id": "app", "idp-issuer-url": k.issuer.URL, "refresh-token": refreshToken}
	if idToken != "" {
		settings["id-token"] = idToken
	}
	content.AuthInfos["u"].AuthProvider = &clientcmdapi.AuthProviderConfig{Name: "oidc", Config: settings}
	require.NoError(k.t, clientcmd.WriteToFile(*content, k.selection.Path))
}

func (k *openIDKubeconfig) refreshToken() string {
	k.t.Helper()
	content, err := clientcmd.LoadFromFile(k.selection.Path)
	require.NoError(k.t, err)
	return content.AuthInfos["u"].AuthProvider.Config["refresh-token"]
}

// connect returns what asks the server with the login that the kubeconfig holds now, and
// says who asked.
func (k *openIDKubeconfig) connect() (ask func() string) {
	k.t.Helper()
	config, err := readKubeconfig(k.selection).restConfig()
	require.NoError(k.t, err)
	client, err := rest.HTTPClientFor(config)
	require.NoError(k.t, err)
	return func() string {
		k.t.Helper()
		response, err := client.Get(config.Host)
		require.NoError(k.t, err)
		require.NoError(k.t, response.Body.Close())
		k.mu.Lock()
		defer k.mu.Unlock()
		return k.caller
	}
}

// client-go remembers one login for each server, issuer and client until the app ends.
func TestANewConnectionUsesTheLoginThatTheKubeconfigHolds(t *testing.T) {
	k := newOpenIDKubeconfig(t)
	k.logIn("alice-first", openIDToken(t, "alice", time.Now().Add(time.Hour)))
	require.Equal(t, "https://issuer alice", k.connect()())
	k.logIn("bob-first", openIDToken(t, "bob", time.Now().Add(time.Hour)))
	require.Equal(t, "https://issuer bob", k.connect()())
}

// Shells and port forwards go on with the login from before an edit, and renew it.
func TestAnOldLoginIsNotWrittenOverTheOneThatReplacedIt(t *testing.T) {
	k := newOpenIDKubeconfig(t)
	k.logIn("alice-first", openIDToken(t, "alice", time.Now().Add(-time.Hour)))
	alice := k.connect()
	k.logIn("bob-first", openIDToken(t, "bob", time.Now().Add(time.Hour)))
	require.Equal(t, "https://issuer alice", alice())
	require.Equal(t, "bob-first", k.refreshToken())
}

// Many issuers accept a refresh token only once, so two connections must not both use it.
func TestARenewedLoginIsSharedByLaterConnections(t *testing.T) {
	k := newOpenIDKubeconfig(t)
	k.logIn("alice-first", "")
	before := readKubeconfig(k.selection)
	first := k.connect()
	require.Equal(t, "https://issuer alice", first())
	require.Equal(t, "alice-1", k.refreshToken(), "the renewed login is kept for later")

	after := readKubeconfig(k.selection)
	require.Equal(t, before.entries.target, after.entries.target, "the login that the app renewed counts as another account")
	require.Equal(t, "https://issuer alice", k.connect()())
	require.Equal(t, "https://issuer alice", first())
	require.Equal(t, 1, k.renewals)
}

// With only a refresh token, the app can recognize its own renewal but
// cannot tell who a replacement login belongs to.
func TestActionsWaitForAnUnidentifiedLogin(t *testing.T) {
	k := newOpenIDKubeconfig(t)
	k.logIn("alice-first", "")
	runtime := newClusterRuntimeTestFixture(t).ClusterRuntime
	meta := clusterMetaForSelection(k.selection)
	reading := runtime.readKubeconfigForClients(k.selection)
	require.NoError(t, reading.err)
	require.True(t, runtime.installClusterClient(t.Context(), clusterClientCreateTask{meta: meta}, &clusterClients{
		meta: meta, kubeconfigEntries: reading.entries,
	}))

	require.Equal(t, "https://issuer alice", k.connect()())
	runtime.compareKubeconfig(k.selection)
	_, _, err := runtime.ResolveClusterDependencies(meta.ID)
	require.NoError(t, err, "the app renewed the same login")

	k.logIn("bob-first", "")
	runtime.compareKubeconfig(k.selection)
	_, _, err = runtime.ResolveClusterDependencies(meta.ID)
	require.ErrorIs(t, err, errClusterReplaced)
}

// Nobody has to log in again only because the app cannot write the kubeconfig, as when it
// is read-only or another program was stopped while it held the lock.
func TestARenewedLoginIsUsedWhenItCannotBeWritten(t *testing.T) {
	k := newOpenIDKubeconfig(t)
	k.logIn("alice-first", "")
	require.NoError(t, os.WriteFile(k.selection.Path+".lock", nil, 0o600))
	require.Equal(t, "https://issuer alice", k.connect()())
	require.Equal(t, "https://issuer alice", k.connect()())
	require.Equal(t, 1, k.renewals)
	require.Equal(t, "alice-first", k.refreshToken())
}

// A shared kubeconfig often holds a login for each cluster, and all of them connect at
// startup.
func TestEveryLoginRenewedAtTheSameTimeIsWritten(t *testing.T) {
	k := newOpenIDKubeconfig(t)
	k.logIn("user0-first", "")
	content, err := clientcmd.LoadFromFile(k.selection.Path)
	require.NoError(t, err)
	var ready sync.WaitGroup
	writers := make([]openIDLoginWriter, 8)
	for i := range writers {
		user := fmt.Sprintf("user%d", i)
		content.AuthInfos[user] = content.AuthInfos["u"].DeepCopy()
		content.AuthInfos[user].AuthProvider.Config["refresh-token"] = user + "-first"
		writers[i] = openIDLoginWriter{user: user, login: openIDLogins.of(content.AuthInfos[user].AuthProvider.Config), source: readKubeconfig(k.selection).source}
	}
	require.NoError(t, clientcmd.WriteToFile(*content, k.selection.Path))
	for _, writer := range writers {
		ready.Go(func() {
			renewed := maps.Clone(content.AuthInfos[writer.user].AuthProvider.Config)
			renewed["refresh-token"] = writer.user + "-second"
			assert.NoError(t, writer.Persist(renewed))
		})
	}
	ready.Wait()
	stored, err := clientcmd.LoadFromFile(k.selection.Path)
	require.NoError(t, err)
	for _, writer := range writers {
		require.Equal(t, writer.user+"-second", stored.AuthInfos[writer.user].AuthProvider.Config["refresh-token"])
	}
}
