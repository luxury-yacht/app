package backend

import (
	"errors"
	"os"
	"testing"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestCostDisplayPrecisionDefaultsToExactAndPersistsRounded(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newSettingsEffectsTestFixture(t).Preferences
	path, err := preferences.getSettingsFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, path, []byte(`{"preferences":{}}`), 0o644)
	before, err := preferences.GetAppSettings()
	require.NoError(t, err)
	require.Equal(t, "exact", before.CostDisplayPrecision)
	require.NoError(t, updatePreference(preferences, "costDisplayPrecision", "rounded"))
	preferences.appSettings = nil
	ensurePreferencesLoaded(t, preferences)
	require.Equal(t, "rounded", preferences.appSettings.CostDisplayPrecision)
	require.Error(t, updatePreference(preferences, "costDisplayPrecision", "unsupported"))
	require.Equal(t, "rounded", preferences.appSettings.CostDisplayPrecision)
}

func TestAWSAccessKeyProfilesAreResolvedFromTheCredentialStore(t *testing.T) {
	setTestConfigEnv(t)
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	p := newSettingsEffectsTestFixture(t).Preferences
	input := AWSAccessKey{Name: "billing", AccessKeyID: "AKIATESTONLY", SecretAccessKey: "fixture-secret", SessionToken: "fixture-token"}
	require.NoError(t, p.AddAWSAccessKeyProfile(input))
	stored, err := p.loadSettingsFile()
	require.NoError(t, err)
	firstID := stored.AWSKeyIDs[input.Name]
	require.NotEmpty(t, firstID)
	require.NoError(t, p.SetClusterAWSProfile("config:sandbox", "billing"))
	settingsFile, err := p.getSettingsFilePath()
	require.NoError(t, err)
	data, err := os.ReadFile(settingsFile)
	require.NoError(t, err)
	require.NotContains(t, string(data), input.AccessKeyID)
	require.NotContains(t, string(data), input.SecretAccessKey)
	require.NotContains(t, string(data), input.SessionToken)
	settings, err := p.GetAWSProfileSettings("config:sandbox")
	require.NoError(t, err)
	require.Equal(t, []AWSProfileEntry{{Name: "billing", AssignedClusterIDs: []string{"config:sandbox"}, AccessKey: true}}, settings.Profiles)
	auth, err := p.resolveAWSAuth("config:sandbox")
	require.NoError(t, err)
	require.NotNil(t, auth.AccessKey)
	require.Equal(t, input.SessionToken, auth.AccessKey.SessionToken)
	require.Error(t, p.RemoveAWSProfile("billing"))
	require.NoError(t, p.SetClusterAWSProfile("config:sandbox", ""))
	require.NoError(t, p.RemoveAWSProfile("billing"))
	_, err = p.awsAccessKeys.get(firstID)
	require.ErrorIs(t, err, errAWSAccessKeyMissing)
	require.NoError(t, p.AddAWSAccessKeyProfile(input))
	stored, err = p.loadSettingsFile()
	require.NoError(t, err)
	secondID := stored.AWSKeyIDs[input.Name]
	require.NotEmpty(t, secondID)
	require.NoError(t, p.Reset())
	_, err = p.awsAccessKeys.get(secondID)
	require.ErrorIs(t, err, errAWSAccessKeyMissing)
	require.NoFileExists(t, settingsFile)
}

func TestAWSProviderSettingsStayConsistentWhenCredentialStoreIsUnavailable(t *testing.T) {
	setTestConfigEnv(t)
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	p := newSettingsEffectsTestFixture(t).Preferences
	input := AWSAccessKey{Name: "billing", AccessKeyID: "AKIATESTONLY", SecretAccessKey: "fixture-secret"}
	require.NoError(t, p.AddAWSAccessKeyProfile(input))
	keyring.MockInitWithError(errors.New("store unavailable"))
	require.Error(t, p.RemoveAWSProfile(input.Name))
	input.Name = "backup"
	require.Error(t, p.AddAWSAccessKeyProfile(input))
	settings, err := p.GetAWSProfileSettings("config:sandbox")
	require.NoError(t, err)
	require.Equal(t, []AWSProfileEntry{{Name: "billing", AccessKey: true}}, settings.Profiles)
	auth, err := p.resolveAWSAuth("config:sandbox")
	require.ErrorIs(t, err, costdata.ErrCredentials)
	require.Equal(t, "billing", auth.Name)
}

func TestAWSProviderAssignmentsAreListedAndCanBeClearedEverywhere(t *testing.T) {
	setTestConfigEnv(t)
	p := newSettingsEffectsTestFixture(t).Preferences
	require.NoError(t, p.AddAWSProfile("billing"))
	require.NoError(t, p.AddAWSProfile("backup"))
	// A context removed from the kubeconfig keeps its cluster settings section.
	require.NoError(t, p.SetClusterAWSProfile("config:removed", "billing"))
	require.NoError(t, p.SetClusterAWSProfile("config:prod", "billing"))
	require.NoError(t, p.SetClusterAWSProfile("config:dev", "backup"))
	_, err := p.saveClusterAllowedNamespaces("config:prod", []string{"apps"})
	require.NoError(t, err)
	settings, err := p.GetAWSProfileSettings("config:dev")
	require.NoError(t, err)
	require.Equal(t, []AWSProfileEntry{
		{Name: "billing", AssignedClusterIDs: []string{"config:prod", "config:removed"}},
		{Name: "backup", AssignedClusterIDs: []string{"config:dev"}},
	}, settings.Profiles)
	require.ErrorContains(t, p.RemoveAWSProfile("billing"), "config:removed")

	require.Error(t, p.UnassignAWSProfile("unsaved"))
	require.NoError(t, p.UnassignAWSProfile("billing"))
	require.NoError(t, p.RemoveAWSProfile("billing"))
	settings, err = p.GetAWSProfileSettings("config:prod")
	require.NoError(t, err)
	require.Empty(t, settings.AssignedProfile)
	require.Equal(t, []AWSProfileEntry{{Name: "backup", AssignedClusterIDs: []string{"config:dev"}}}, settings.Profiles)
	namespaces, err := p.clusterAllowedNamespaces("config:prod")
	require.NoError(t, err)
	require.Equal(t, []string{"apps"}, namespaces)
}
