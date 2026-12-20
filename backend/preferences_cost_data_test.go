package backend

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestUseExactCostPrecisionDefaultsOffAndPersists(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newSettingsEffectsTestFixture(t).Preferences
	path, err := preferences.getSettingsFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, path, []byte(`{"preferences":{}}`), 0o644)
	before, err := preferences.GetAppSettings()
	require.NoError(t, err)
	require.False(t, before.UseExactCostPrecision, "costs are rounded to two decimal places by default")
	require.NoError(t, updatePreference(preferences, "useExactCostPrecision", true))
	preferences.appSettings = nil
	ensurePreferencesLoaded(t, preferences)
	require.True(t, preferences.appSettings.UseExactCostPrecision)
	require.Error(t, updatePreference(preferences, "useExactCostPrecision", "exact"))
	require.True(t, preferences.appSettings.UseExactCostPrecision)
}

// Idle cost is shared among each node's pods unless the Settings toggle
// separates it; a change is recorded in the app log like other Settings.
func TestSeparateIdleCostDefaultsOffAndLogsChanges(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	settings, err := app.Preferences.GetAppSettings()
	require.NoError(t, err)
	require.False(t, settings.SeparateIdleCost, "idle cost is shared by default")

	require.NoError(t, updatePreference(app.Preferences, "separateIdleCost", true))
	app.Preferences.appSettings = nil
	ensurePreferencesLoaded(t, app.Preferences)
	require.True(t, app.Preferences.appSettings.SeparateIdleCost)

	entries := app.AppLogs.logger.GetEntries()
	require.NotEmpty(t, entries)
	last := entries[len(entries)-1]
	require.Equal(t, "INFO", last.Level)
	require.Contains(t, last.Message, "Separate idle cost changed to: true")
	require.Error(t, updatePreference(app.Preferences, "separateIdleCost", "separated"))
}

// awsProfileProvider saves an AWS-profile provider and returns its ID.
func awsProfileProvider(t *testing.T, p *PreferencesService, name, profile string, clusterIDs ...string) string {
	t.Helper()
	require.NoError(t, p.SaveCostProvider(SaveCostProviderRequest{
		Name: name, Cloud: CostCloudAWS, Method: CostProviderMethodAWSProfile, Profile: profile, ClusterIDs: clusterIDs,
	}))
	providers, err := p.GetCostProviders()
	require.NoError(t, err)
	index := slices.IndexFunc(providers.Providers, func(provider CostProvider) bool { return provider.Name == name })
	require.GreaterOrEqual(t, index, 0)
	return providers.Providers[index].ID
}

func resolvedAWSProfile(t *testing.T, p *PreferencesService, clusterID string) string {
	t.Helper()
	provider, err := p.resolveCostProvider(clusterID, CostCloudAWS)
	require.NoError(t, err)
	return provider.AWS.Profile
}

func TestCostProvidersPreferExplicitClustersThenTheFirstForTheCloud(t *testing.T) {
	setTestConfigEnv(t)
	p := newSettingsEffectsTestFixture(t).Preferences
	require.Empty(t, resolvedAWSProfile(t, p, "config:dev"), "no provider leaves the cluster unconfigured")

	billing := awsProfileProvider(t, p, "billing", "billing-sso")
	// A context removed from the kubeconfig keeps its assignment.
	prod := awsProfileProvider(t, p, "prod", "prod-sso", "config:prod", "config:removed")
	_, err := p.saveClusterAllowedNamespaces("config:prod", []string{"apps"})
	require.NoError(t, err)
	require.Equal(t, "billing-sso", resolvedAWSProfile(t, p, "config:dev"))
	require.Equal(t, "prod-sso", resolvedAWSProfile(t, p, "config:prod"), "an explicit cluster beats list order")

	require.NoError(t, p.ReorderCostProviders([]string{prod, billing}))
	require.Equal(t, "prod-sso", resolvedAWSProfile(t, p, "config:dev"))

	// Assigning a cluster to one provider takes it from the other.
	require.NoError(t, p.SaveCostProvider(SaveCostProviderRequest{
		ID: billing, Name: "billing", Cloud: CostCloudAWS, Method: CostProviderMethodAWSProfile,
		Profile: "billing-sso", ClusterIDs: []string{"config:prod"},
	}))
	providers, err := p.GetCostProviders()
	require.NoError(t, err)
	require.Equal(t, []CostProvider{
		{ID: prod, Name: "prod", Cloud: CostCloudAWS, Method: CostProviderMethodAWSProfile, Profile: "prod-sso", ClusterIDs: []string{"config:removed"}},
		{ID: billing, Name: "billing", Cloud: CostCloudAWS, Method: CostProviderMethodAWSProfile, Profile: "billing-sso", ClusterIDs: []string{"config:prod"}},
	}, providers.Providers)
	require.Equal(t, []CostCloudMethods{
		{Cloud: CostCloudAWS, Methods: []CostProviderMethod{CostProviderMethodAWSProfile, CostProviderMethodAWSAccessKey}},
		{Cloud: CostCloudAzure, Methods: []CostProviderMethod{CostProviderMethodAzurePublic}},
		{Cloud: CostCloudGCP, Methods: []CostProviderMethod{CostProviderMethodGCPAPIKey}},
	}, providers.Clouds)
	require.Equal(t, "billing-sso", resolvedAWSProfile(t, p, "config:prod"))

	// Deleting a provider returns its clusters to automatic matching.
	require.NoError(t, p.DeleteCostProvider(billing))
	require.Equal(t, "prod-sso", resolvedAWSProfile(t, p, "config:prod"))
	namespaces, err := p.clusterAllowedNamespaces("config:prod")
	require.NoError(t, err)
	require.Equal(t, []string{"apps"}, namespaces)
	require.NoError(t, p.DeleteCostProvider(prod))
	require.Empty(t, resolvedAWSProfile(t, p, "config:removed"))
	stored, err := p.loadSettingsFile()
	require.NoError(t, err)
	require.NotContains(t, stored.Clusters, "config:removed", "an emptied cluster section is dropped")
}

func TestCostProviderEditsAreValidated(t *testing.T) {
	setTestConfigEnv(t)
	p := newSettingsEffectsTestFixture(t).Preferences
	billing := awsProfileProvider(t, p, "billing", "billing-sso")
	other := awsProfileProvider(t, p, "other", "other-sso")
	valid := SaveCostProviderRequest{Name: "new", Cloud: CostCloudAWS, Method: CostProviderMethodAWSProfile, Profile: "p"}
	for name, change := range map[string]func(*SaveCostProviderRequest){
		"blank name":         func(r *SaveCostProviderRequest) { r.Name = " " },
		"duplicate name":     func(r *SaveCostProviderRequest) { r.Name = "billing" },
		"unknown cloud":      func(r *SaveCostProviderRequest) { r.Cloud = "moon" },
		"method of no cloud": func(r *SaveCostProviderRequest) { r.Method = "password" },
		"blank profile":      func(r *SaveCostProviderRequest) { r.Profile = " " },
		"unsaved provider":   func(r *SaveCostProviderRequest) { r.ID = "missing" },
		"blank cluster":      func(r *SaveCostProviderRequest) { r.ClusterIDs = []string{" "} },
		"access key, no key": func(r *SaveCostProviderRequest) { r.Method = CostProviderMethodAWSAccessKey },
		"access key, no secret": func(r *SaveCostProviderRequest) {
			r.Method = CostProviderMethodAWSAccessKey
			r.AccessKey = &CostProviderAccessKey{AccessKeyID: "AKIATESTONLY"}
		},
		"API key, no key": func(r *SaveCostProviderRequest) {
			r.Cloud, r.Method = CostCloudGCP, CostProviderMethodGCPAPIKey
		},
		"API key, blank": func(r *SaveCostProviderRequest) {
			blank := " "
			r.Cloud, r.Method, r.APIKey = CostCloudGCP, CostProviderMethodGCPAPIKey, &blank
		},
		"API key for a profile": func(r *SaveCostProviderRequest) {
			apiKey := "fixture-api-key"
			r.APIKey = &apiKey
		},
	} {
		request := valid
		change(&request)
		require.Error(t, p.SaveCostProvider(request), name)
	}
	require.Error(t, p.ReorderCostProviders([]string{billing}), "the order must list every provider")
	require.Error(t, p.ReorderCostProviders([]string{billing, billing}))
	require.Error(t, p.DeleteCostProvider("missing"))
	providers, err := p.GetCostProviders()
	require.NoError(t, err)
	require.Equal(t, []string{billing, other}, []string{providers.Providers[0].ID, providers.Providers[1].ID})
	require.Len(t, providers.Providers, 2)
}

func TestCostProviderAccessKeysLiveOnlyInTheCredentialStore(t *testing.T) {
	setTestConfigEnv(t)
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	p := newSettingsEffectsTestFixture(t).Preferences
	key := CostProviderAccessKey{AccessKeyID: "AKIATESTONLY", SecretAccessKey: "fixture-secret", SessionToken: "fixture-token"}
	request := SaveCostProviderRequest{
		Name: "billing", Cloud: CostCloudAWS, Method: CostProviderMethodAWSAccessKey, AccessKey: &key,
		ClusterIDs: []string{"config:sandbox"},
	}
	require.NoError(t, p.SaveCostProvider(request))
	providers, err := p.GetCostProviders()
	require.NoError(t, err)
	id := providers.Providers[0].ID
	settingsFile, err := p.getSettingsFilePath()
	require.NoError(t, err)
	data, err := os.ReadFile(settingsFile)
	require.NoError(t, err)
	for _, secret := range []string{key.AccessKeyID, key.SecretAccessKey, key.SessionToken} {
		require.NotContains(t, string(data), secret)
	}
	auth, err := p.resolveCostProvider("config:sandbox", CostCloudAWS)
	require.NoError(t, err)
	require.Equal(t, "billing", auth.Name)
	require.Equal(t, &costdata.AWSAccessKey{AccessKeyID: key.AccessKeyID, SecretAccessKey: key.SecretAccessKey, SessionToken: key.SessionToken}, auth.AWS.AccessKey)

	// An edit without a key keeps the stored one.
	request.ID, request.Name, request.AccessKey = id, "billing-renamed", nil
	require.NoError(t, p.SaveCostProvider(request))
	auth, err = p.resolveCostProvider("config:sandbox", CostCloudAWS)
	require.NoError(t, err)
	require.Equal(t, "billing-renamed", auth.Name)
	require.Equal(t, key.SecretAccessKey, auth.AWS.AccessKey.SecretAccessKey)

	// Switching to a profile removes the stored key.
	request.Method, request.Profile = CostProviderMethodAWSProfile, "billing-sso"
	require.NoError(t, p.SaveCostProvider(request))
	_, err = p.costProviderKeys.get(id)
	require.ErrorIs(t, err, errCostProviderKeyMissing)
	require.Equal(t, "billing-sso", resolvedAWSProfile(t, p, "config:sandbox"))

	// Switching back needs a key again.
	request.Method = CostProviderMethodAWSAccessKey
	require.Error(t, p.SaveCostProvider(request))
	request.AccessKey = &key
	require.NoError(t, p.SaveCostProvider(request))
	require.NoError(t, p.DeleteCostProvider(id))
	_, err = p.costProviderKeys.get(id)
	require.ErrorIs(t, err, errCostProviderKeyMissing)

	request.ID = ""
	require.NoError(t, p.SaveCostProvider(request))
	providers, err = p.GetCostProviders()
	require.NoError(t, err)
	require.NoError(t, p.Reset())
	_, err = p.costProviderKeys.get(providers.Providers[0].ID)
	require.ErrorIs(t, err, errCostProviderKeyMissing)
	require.NoFileExists(t, settingsFile)
}

// A GCP provider's API key lives only in the credential store, survives
// edits that type no new key, and replaces an AWS access key when a
// provider moves to GCP.
func TestGCPProviderAPIKeyLivesOnlyInTheCredentialStore(t *testing.T) {
	setTestConfigEnv(t)
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	p := newSettingsEffectsTestFixture(t).Preferences
	apiKey := "AIza-fixture-api-key"
	request := SaveCostProviderRequest{
		Name: "pricing", Cloud: CostCloudGCP, Method: CostProviderMethodGCPAPIKey, APIKey: &apiKey,
		ClusterIDs: []string{"config:gke"},
	}
	require.NoError(t, p.SaveCostProvider(request))
	providers, err := p.GetCostProviders()
	require.NoError(t, err)
	id := providers.Providers[0].ID
	settingsFile, err := p.getSettingsFilePath()
	require.NoError(t, err)
	data, err := os.ReadFile(settingsFile)
	require.NoError(t, err)
	require.NotContains(t, string(data), apiKey)
	provider, err := p.resolveCostProvider("config:gke", CostCloudGCP)
	require.NoError(t, err)
	require.Equal(t, "pricing", provider.Name)
	require.Equal(t, costdata.GCPAuthentication{APIKey: apiKey}, provider.GCP)

	// An edit without a key keeps the stored one.
	request.ID, request.Name, request.APIKey = id, "pricing-renamed", nil
	require.NoError(t, p.SaveCostProvider(request))
	provider, err = p.resolveCostProvider("config:gke", CostCloudGCP)
	require.NoError(t, err)
	require.Equal(t, "pricing-renamed", provider.Name)
	require.Equal(t, apiKey, provider.GCP.APIKey)

	// An AWS access-key provider moved to GCP needs an API key, which
	// replaces its access key.
	accessKey := CostProviderAccessKey{AccessKeyID: "AKIATESTONLY", SecretAccessKey: "fixture-secret"}
	moved := SaveCostProviderRequest{Name: "moved", Cloud: CostCloudAWS, Method: CostProviderMethodAWSAccessKey, AccessKey: &accessKey}
	require.NoError(t, p.SaveCostProvider(moved))
	providers, err = p.GetCostProviders()
	require.NoError(t, err)
	moved.ID, moved.Cloud, moved.Method, moved.AccessKey = providers.Providers[1].ID, CostCloudGCP, CostProviderMethodGCPAPIKey, nil
	require.Error(t, p.SaveCostProvider(moved), "a provider moved to GCP needs an API key")
	movedKey := "AIza-moved-key"
	moved.APIKey = &movedKey
	require.NoError(t, p.SaveCostProvider(moved))
	stored, err := p.costProviderKeys.get(moved.ID)
	require.NoError(t, err)
	require.Equal(t, costProviderKey{APIKey: movedKey}, stored)

	require.NoError(t, p.DeleteCostProvider(id))
	_, err = p.costProviderKeys.get(id)
	require.ErrorIs(t, err, errCostProviderKeyMissing)
}

func TestCostProvidersStayConsistentWhenTheCredentialStoreIsUnavailable(t *testing.T) {
	setTestConfigEnv(t)
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	p := newSettingsEffectsTestFixture(t).Preferences
	key := CostProviderAccessKey{AccessKeyID: "AKIATESTONLY", SecretAccessKey: "fixture-secret"}
	require.NoError(t, p.SaveCostProvider(SaveCostProviderRequest{
		Name: "billing", Cloud: CostCloudAWS, Method: CostProviderMethodAWSAccessKey, AccessKey: &key,
	}))
	before, err := p.GetCostProviders()
	require.NoError(t, err)
	keyring.MockInitWithError(errors.New("store unavailable"))
	require.Error(t, p.DeleteCostProvider(before.Providers[0].ID))
	require.Error(t, p.SaveCostProvider(SaveCostProviderRequest{
		Name: "backup", Cloud: CostCloudAWS, Method: CostProviderMethodAWSAccessKey, AccessKey: &key,
	}))
	after, err := p.GetCostProviders()
	require.NoError(t, err)
	require.Equal(t, before, after)
	auth, err := p.resolveCostProvider("config:sandbox", CostCloudAWS)
	require.ErrorIs(t, err, costdata.ErrCredentials)
	require.Equal(t, "billing", auth.Name)
}

// failingKeyDeletes is the credential store, except that removing one
// provider's key fails.
type failingKeyDeletes struct {
	costProviderKeyStore
	failID string
}

func (s failingKeyDeletes) delete(id string) error {
	if id == s.failID {
		return errors.New("credential store busy")
	}
	return s.costProviderKeyStore.delete(id)
}

// Factory Reset keeps saved providers and their keys together: when it can't
// finish, the keys it already removed come back, so the retained settings
// never name deleted credentials.
func TestResetRestoresProviderKeysWhenItCannotFinish(t *testing.T) {
	setTestConfigEnv(t)
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	p := newSettingsEffectsTestFixture(t).Preferences
	key := CostProviderAccessKey{AccessKeyID: "AKIATESTONLY", SecretAccessKey: "fixture-secret"}
	apiKey := "AIza-fixture-api-key"
	require.NoError(t, p.SaveCostProvider(SaveCostProviderRequest{
		Name: "billing", Cloud: CostCloudAWS, Method: CostProviderMethodAWSAccessKey, AccessKey: &key,
	}))
	require.NoError(t, p.SaveCostProvider(SaveCostProviderRequest{
		Name: "backup", Cloud: CostCloudGCP, Method: CostProviderMethodGCPAPIKey, APIKey: &apiKey,
	}))
	providers, err := p.GetCostProviders()
	require.NoError(t, err)
	require.Len(t, providers.Providers, 2)
	settingsPath, err := p.getSettingsFilePath()
	require.NoError(t, err)
	savedKeys := map[string]costProviderKey{
		providers.Providers[0].ID: {AccessKey: &key},
		providers.Providers[1].ID: {APIKey: apiKey},
	}
	requireSavedKeys := func() {
		t.Helper()
		for _, provider := range providers.Providers {
			stored, err := p.costProviderKeys.get(provider.ID)
			require.NoError(t, err, provider.Name)
			require.Equal(t, savedKeys[provider.ID], stored)
		}
	}

	store := p.costProviderKeys
	p.costProviderKeys = failingKeyDeletes{costProviderKeyStore: store, failID: providers.Providers[1].ID}
	require.Error(t, p.Reset())
	p.costProviderKeys = store
	require.FileExists(t, settingsPath)
	requireSavedKeys()

	// Every key removed, but settings.json stays: the keys come back too.
	p.settingsMu.Lock()
	err = p.resetStoredSettingsLocked(func() error { return errors.New("settings file busy") })
	p.settingsMu.Unlock()
	require.Error(t, err)
	require.FileExists(t, settingsPath)
	requireSavedKeys()

	require.NoError(t, p.Reset())
	require.NoFileExists(t, settingsPath)
	for _, provider := range providers.Providers {
		_, err := p.costProviderKeys.get(provider.ID)
		require.ErrorIs(t, err, errCostProviderKeyMissing)
	}
}
