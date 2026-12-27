package backend

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	certutil "k8s.io/client-go/util/cert"
)

// A change to either of these digests can mean another account. It must
// hold up actions even when a login helper keeps triggering the backoff.
type opaqueTokens struct {
	bearer [sha256.Size]byte
	login  string // openIDLogin.key, stable across the app's own renewals
}

// kubeconfigAccounts separates the account from credentials that tools renew.
// The minified config has at most one user.
func kubeconfigAccounts(users map[string]*clientcmdapi.AuthInfo) (map[string]*clientcmdapi.AuthInfo, opaqueTokens) {
	accounts := make(map[string]*clientcmdapi.AuthInfo, len(users))
	var opaque opaqueTokens
	for name, user := range users {
		account := user.DeepCopy()
		account.Token = tokenAccount(user.Token)
		if account.Token == unnamedToken {
			opaque.bearer = sha256.Sum256([]byte(user.Token))
		}
		account.ClientCertificateData = certificateAccount(user.ClientCertificateData)
		account.ClientKeyData, account.Password, account.Extensions = nil, "", nil
		if provider := account.AuthProvider; provider != nil && provider.Config != nil {
			login := openIDLogins.of(provider.Config)
			if provider.Name == "oidc" && (login.account == "" || login.account == unnamedToken) {
				opaque.login = login.key
			}
			// Both change when an OpenID Connect login is renewed.
			provider.Config["id-token"] = login.account
			delete(provider.Config, "refresh-token")
		}
		accounts[name] = account
	}
	return accounts, opaque
}

const unnamedToken = "token"

// tokenAccount returns the issuer and subject if the token names an account.
func tokenAccount(token string) string {
	if token == "" {
		return ""
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return unnamedToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return unnamedToken
	}
	var claims struct {
		Issuer  string `json:"iss"`
		Subject string `json:"sub"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Subject == "" {
		return unnamedToken
	}
	return claims.Issuer + " " + claims.Subject
}

// certificateAccount returns the user and groups that a client certificate names.
func certificateAccount(certificate []byte) []byte {
	certificates, err := certutil.ParseCertsPEM(certificate)
	if err != nil {
		return certificate
	}
	return []byte(certificates[0].Subject.String())
}
