package backend

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	certutil "k8s.io/client-go/util/cert"
)

// kubeconfigAccounts returns the users without what tools renew for the same account.
// What is left differs when a user means another account.
func kubeconfigAccounts(users map[string]*clientcmdapi.AuthInfo) map[string]*clientcmdapi.AuthInfo {
	accounts := make(map[string]*clientcmdapi.AuthInfo, len(users))
	for name, user := range users {
		account := user.DeepCopy()
		account.Token = tokenAccount(user.Token)
		account.ClientCertificateData = certificateAccount(user.ClientCertificateData)
		account.ClientKeyData, account.Password, account.Extensions = nil, "", nil
		if provider := account.AuthProvider; provider != nil && provider.Config != nil {
			// client-go writes both back when it renews an OpenID Connect login.
			provider.Config["id-token"] = tokenAccount(provider.Config["id-token"])
			delete(provider.Config, "refresh-token")
		}
		accounts[name] = account
	}
	return accounts
}

// tokenAccount returns who a token is for. Only a JSON Web Token says that. All others
// look alike, because a renewed one cannot be told from one for another account.
func tokenAccount(token string) string {
	const unnamed = "token"
	if token == "" {
		return ""
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return unnamed
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return unnamed
	}
	var claims struct {
		Issuer  string `json:"iss"`
		Subject string `json:"sub"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Subject == "" {
		return unnamed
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
