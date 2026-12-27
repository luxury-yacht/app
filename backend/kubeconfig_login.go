package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// openIDLogin is one OpenID Connect login of a user. It stays the same when the app
// renews its tokens.
type openIDLogin struct{ key, account string }

// openIDLogins tells the logins in kubeconfigs apart. client-go itself keeps one for each
// server, issuer and client ID until the app ends, so after a user has logged in again, or
// as somebody else, it would go on with the old login.
var openIDLogins = openIDLoginRegistry{renewed: make(map[[sha256.Size]byte]openIDLogin)}

type openIDLoginRegistry struct {
	mu      sync.Mutex
	renewed map[[sha256.Size]byte]openIDLogin
}

// of returns the login that the settings of a kubeconfig user hold.
func (l *openIDLoginRegistry) of(settings map[string]string) openIDLogin {
	digest := openIDLoginDigest(settings)
	l.mu.Lock()
	defer l.mu.Unlock()
	if login, known := l.renewed[digest]; known {
		return login
	}
	return openIDLogin{key: hex.EncodeToString(digest[:]), account: tokenAccount(settings["id-token"])}
}

func (l *openIDLoginRegistry) renew(login openIDLogin, settings map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.renewed[openIDLoginDigest(settings)] = login
}

func openIDLoginDigest(settings map[string]string) [sha256.Size]byte {
	content, _ := json.Marshal(settings) // sorts the keys, and cannot fail for strings
	return sha256.Sum256(content)
}

// useOwnLogin makes connection settings use the OpenID Connect login of this reading. All
// connections with that login share it, because an issuer can accept a refresh token once.
func (r kubeconfigReading) useOwnLogin(config *rest.Config) error {
	if config.AuthProvider == nil || config.AuthProvider.Name != "oidc" {
		return nil
	}
	login := openIDLogins.of(config.AuthProvider.Config)
	// client-go uses the server's address only to find the login again.
	provider, err := rest.GetAuthProvider(login.key, config.AuthProvider, openIDLoginWriter{
		login: login, source: r.source, user: r.config.Contexts[r.config.CurrentContext].AuthInfo,
	})
	if err != nil {
		return err
	}
	config.AuthProvider, config.AuthConfigPersister = nil, nil
	config.Wrap(provider.WrapTransport)
	return nil
}

// openIDLoginWriter writes a renewed login to its kubeconfig, unless the user has replaced
// it there. Connections from before that go on with the old one.
type openIDLoginWriter struct {
	login  openIDLogin
	source clientcmd.ConfigAccess
	user   string
}

// openIDLoginWrites lets one login be written at a time. client-go does not wait for its
// lock on the file, so of two that are renewed together only one would be written.
var openIDLoginWrites sync.Mutex

// Persist never fails: client-go would throw the renewed login away, and the issuer may
// not accept the one before it again. What cannot be written is good for this app only.
func (w openIDLoginWriter) Persist(renewed map[string]string) error {
	openIDLoginWrites.Lock()
	defer openIDLoginWrites.Unlock()
	file, err := w.source.GetStartingConfig()
	if err != nil {
		return nil
	}
	user := file.AuthInfos[w.user]
	if user == nil || user.AuthProvider == nil || openIDLogins.of(user.AuthProvider.Config) != w.login {
		return nil
	}
	openIDLogins.renew(w.login, renewed) // before the file changes, which others notice
	_ = clientcmd.PersisterForUser(w.source, w.user).Persist(renewed)
	return nil
}
