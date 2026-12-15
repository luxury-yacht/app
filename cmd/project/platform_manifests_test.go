package main

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luxury-yacht/app/internal/updateidentity"
	"github.com/stretchr/testify/require"
)

func TestRenderProjectPlatformManifestsUsesConfigMetadata(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yml")
	require.NoError(t, os.WriteFile(configPath, testPlatformMetadataConfig("9.8.7-beta.6"), 0o600))

	firstSource := filepath.Join(root, "first.template")
	secondSource := filepath.Join(root, "second.template")
	require.NoError(t, os.WriteFile(firstSource, []byte(
		appBinaryNamePlaceholder+"|"+
			appCompanyPlaceholder+"|"+
			appMaintainerPlaceholder+"|"+
			appNamePlaceholder+"|"+
			appIdentifierPlaceholder+"|"+
			appDescriptionPlaceholder+"|"+
			appCopyrightPlaceholder+"|"+
			appCommentsPlaceholder+"|"+
			windowsVersionPlaceholder,
	), 0o600))
	require.NoError(t, os.WriteFile(secondSource, []byte(appVersionPlaceholder+"/"+appVersionPlaceholder), 0o600))

	firstOutput := filepath.Join(root, "output", "first")
	secondOutput := filepath.Join(root, "output", "second")
	require.NoError(t, renderProjectPlatformManifests(configPath, []platformManifestSpec{
		{sourcePath: firstSource, outputPath: firstOutput},
		{sourcePath: secondSource, outputPath: secondOutput},
	}))

	first, err := os.ReadFile(firstOutput)
	require.NoError(t, err)
	require.Equal(t, "test-app|Test Company|Test Maintainer <maintainer@example.com>|Test App|app.test.desktop|Test description|Copyright Test|Test comments|9.8.7.6", string(first))
	second, err := os.ReadFile(secondOutput)
	require.NoError(t, err)
	require.Equal(t, "9.8.7-beta.6/9.8.7-beta.6", string(second))
}

func TestRenderNFPMManifestUsesConfiguredMaintainer(t *testing.T) {
	configPath := repositoryPath("build", "config.yml")
	metadata, err := readProjectMetadata(configPath)
	require.NoError(t, err)
	outputPath := filepath.Join(t.TempDir(), "nfpm.yaml")
	require.NoError(t, renderProjectPlatformManifests(
		configPath,
		[]platformManifestSpec{{
			sourcePath: repositoryPath("build", "linux", "nfpm", "nfpm.yaml"),
			outputPath: outputPath,
		}},
	))

	manifest := readTestFile(t, outputPath)
	require.Contains(t, manifest, `version: "`+metadata.Info.Version+`"`)
	require.Contains(t, manifest, `maintainer: "Luxury Yacht <info@luxury-yacht.app>"`)
	require.NotContains(t, manifest, appMaintainerPlaceholder)
	require.NotContains(t, manifest, "GIT_COMMITTER")
}

// Software centers match the AppStream metadata to the installed desktop entry
// through the launchable, so it must name the packaged .desktop file.
func TestRenderedLinuxMetainfoMatchesDesktopEntry(t *testing.T) {
	configPath := repositoryPath("build", "config.yml")
	metadata, err := readProjectMetadata(configPath)
	require.NoError(t, err)
	binaryName, err := projectBinaryName(metadata)
	require.NoError(t, err)
	outputPath := filepath.Join(t.TempDir(), "app.metainfo.xml")
	require.NoError(t, renderProjectPlatformManifests(configPath, []platformManifestSpec{{
		sourcePath: repositoryPath("build", "linux", "metainfo.xml"),
		outputPath: outputPath,
	}}))

	contents := readTestFileBytes(t, outputPath)
	require.NotContains(t, string(contents), "__APP_")
	var component struct {
		ID         string `xml:"id"`
		Name       string `xml:"name"`
		Developer  string `xml:"developer>name"`
		Launchable string `xml:"launchable"`
		Binary     string `xml:"provides>binary"`
	}
	require.NoError(t, xml.Unmarshal(contents, &component))
	require.NotContains(t, component.ID, "-", "AppStream component ids must not contain hyphens")
	require.Equal(t, metadata.Info.ProductName, component.Name)
	require.Equal(t, metadata.Info.CompanyName, component.Developer)
	require.Equal(t, binaryName+".desktop", component.Launchable)
	require.Equal(t, binaryName, component.Binary)

	nfpmConfig := readTestFile(t, repositoryPath("build", "linux", "nfpm", "nfpm.yaml"))
	require.Contains(t, nfpmConfig, `src: "./bin/build-manifests/linux/app.metainfo.xml"`)
	// AppStream requires the installed file to be named after the component id.
	require.Contains(t, nfpmConfig, `dst: "/usr/share/metainfo/`+component.ID+`.metainfo.xml"`)
}

// Windows shows a 0.0.0.0 file version unless the fixed version is numeric.
func TestRenderedWindowsVersionInfoIsComplete(t *testing.T) {
	configPath := repositoryPath("build", "config.yml")
	metadata, err := readProjectMetadata(configPath)
	require.NoError(t, err)
	outputPath := filepath.Join(t.TempDir(), "info.json")
	require.NoError(t, renderProjectPlatformManifests(configPath, []platformManifestSpec{{
		sourcePath: repositoryPath("build", "windows", "info.json"),
		outputPath: outputPath,
	}}))

	var info struct {
		Fixed map[string]string            `json:"fixed"`
		Info  map[string]map[string]string `json:"info"`
	}
	require.NoError(t, json.Unmarshal([]byte(readTestFile(t, outputPath)), &info))
	windowsVersion, err := windowsNumericVersion(metadata.Info.Version)
	require.NoError(t, err)
	require.Equal(t, windowsVersion, info.Fixed["file_version"])
	require.Equal(t, windowsVersion, info.Fixed["product_version"])
	// Explorer shows version details from the en-US table (wailsapp/wails#6210).
	require.Len(t, info.Info, 1)
	require.Contains(t, info.Info, "0409")
	for language, table := range info.Info {
		require.Equal(t, metadata.Info.ProductName, table["ProductName"], language)
		require.Equal(t, metadata.Info.Version, table["ProductVersion"], language)
		require.Equal(t, metadata.Info.Version, table["FileVersion"], language)
	}
}

func TestRenderedLinuxMarkersMatchRuntimeInstallationIdentity(t *testing.T) {
	configPath := repositoryPath("build", "config.yml")
	root := t.TempDir()
	specs := []platformManifestSpec{
		{
			sourcePath: repositoryPath("build", "linux", "nfpm", "install-deb.json"),
			outputPath: filepath.Join(root, "install-deb.json"),
		},
		{
			sourcePath: repositoryPath("build", "linux", "nfpm", "install-rpm.json"),
			outputPath: filepath.Join(root, "install-rpm.json"),
		},
		{
			sourcePath: repositoryPath("build", "linux", "portable", "install.json"),
			outputPath: filepath.Join(root, updateidentity.InstallationMarkerName),
		},
	}
	require.NoError(t, renderProjectPlatformManifests(configPath, specs))

	for _, test := range []struct {
		name         string
		markerPath   string
		candidate    func([]byte) updateidentity.InstallationProbe
		distribution updateidentity.Distribution
		canInstall   bool
	}{
		{
			name: "deb", markerPath: specs[0].outputPath,
			candidate: func(data []byte) updateidentity.InstallationProbe {
				return updateidentity.InstallationProbe{
					Platform: updateidentity.PlatformLinux, Architecture: "amd64", TargetPath: "/usr/local/bin/luxury-yacht",
					PackageMarker: &updateidentity.MarkerCandidate{Path: "/usr/share/luxury-yacht/install.json", Data: data},
				}
			},
			distribution: updateidentity.DistributionLinuxDEB,
		},
		{
			name: "rpm", markerPath: specs[1].outputPath,
			candidate: func(data []byte) updateidentity.InstallationProbe {
				return updateidentity.InstallationProbe{
					Platform: updateidentity.PlatformLinux, Architecture: "arm64", TargetPath: "/usr/local/bin/luxury-yacht",
					PackageMarker: &updateidentity.MarkerCandidate{Path: "/usr/share/luxury-yacht/install.json", Data: data},
				}
			},
			distribution: updateidentity.DistributionLinuxRPM,
		},
		{
			name: "portable", markerPath: specs[2].outputPath,
			candidate: func(data []byte) updateidentity.InstallationProbe {
				executable := "/home/alice/.local/share/luxury-yacht/luxury-yacht"
				return updateidentity.InstallationProbe{
					Platform: updateidentity.PlatformLinux, Architecture: "amd64", TargetPath: executable,
					ParentWritable: true,
					Marker:         &updateidentity.MarkerCandidate{Path: filepath.Join(filepath.Dir(executable), updateidentity.InstallationMarkerName), Data: data},
				}
			},
			distribution: updateidentity.DistributionLinuxPortable,
			canInstall:   true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			eligibility := updateidentity.ResolveInstallation(test.candidate(readTestFileBytes(t, test.markerPath)))
			require.True(t, eligibility.CanCheck)
			require.Equal(t, test.canInstall, eligibility.CanInstall)
			require.Equal(t, test.distribution, eligibility.Distribution)
		})
	}
}

func TestRenderedWindowsMarkersMatchRuntimeInstallationIdentity(t *testing.T) {
	configPath := repositoryPath("build", "config.yml")
	root := t.TempDir()
	specs := []platformManifestSpec{
		{
			sourcePath: repositoryPath("build", "windows", "nsis", "install-user.json"),
			outputPath: filepath.Join(root, "install-user.json"),
		},
		{
			sourcePath: repositoryPath("build", "windows", "nsis", "install-machine.json"),
			outputPath: filepath.Join(root, "install-machine.json"),
		},
	}
	require.NoError(t, renderProjectPlatformManifests(configPath, specs))

	for _, test := range []struct {
		name       string
		markerPath string
		scope      updateidentity.InstallationScope
		canInstall bool
	}{
		{
			name: "user", markerPath: specs[0].outputPath,
			scope: updateidentity.InstallationScopeUser, canInstall: true,
		},
		{
			name: "machine", markerPath: specs[1].outputPath,
			scope: updateidentity.InstallationScopeMachine,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			executable := filepath.Join("C:", "Luxury Yacht", "luxury-yacht.exe")
			eligibility := updateidentity.ResolveInstallation(updateidentity.InstallationProbe{
				Platform: updateidentity.PlatformWindows, Architecture: "amd64", TargetPath: executable,
				WindowsMachineRegistered: test.scope == updateidentity.InstallationScopeMachine,
				Marker: &updateidentity.MarkerCandidate{
					Path: filepath.Join(filepath.Dir(executable), updateidentity.InstallationMarkerName),
					Data: readTestFileBytes(t, test.markerPath),
				},
			})
			require.True(t, eligibility.CanCheck)
			require.Equal(t, test.canInstall, eligibility.CanInstall)
			require.Equal(t, updateidentity.DistributionWindowsNSIS, eligibility.Distribution)
			require.Equal(t, test.scope, eligibility.Scope)
			if test.canInstall {
				require.Empty(t, eligibility.Reason)
				require.Empty(t, eligibility.Recovery)
			} else {
				require.Equal(t, updateidentity.ReasonManagedInstallation, eligibility.Reason)
				require.Equal(t, updateidentity.RecoveryWindowsDownload, eligibility.Recovery)
			}
		})
	}
}

func TestRenderProjectPlatformManifestsRejectsTemplateWithoutMetadataPlaceholder(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yml")
	require.NoError(t, os.WriteFile(configPath, testPlatformMetadataConfig("9.8.7"), 0o600))
	templatePath := filepath.Join(root, "manifest.template")
	require.NoError(t, os.WriteFile(templatePath, []byte("no version here"), 0o600))

	err := renderProjectPlatformManifests(configPath, []platformManifestSpec{{
		sourcePath: templatePath,
		outputPath: filepath.Join(root, "output"),
	}})

	require.ErrorContains(t, err, "has no project metadata placeholder")
}

func TestRenderProjectPlatformManifestsRejectsInvalidInputs(t *testing.T) {
	t.Run("config", func(t *testing.T) {
		root := t.TempDir()
		configPath := filepath.Join(root, "config.yml")
		require.NoError(t, os.WriteFile(configPath, []byte("info: {}\n"), 0o600))

		err := renderProjectPlatformManifests(configPath, nil)

		require.ErrorContains(t, err, "has no info.version")
	})

	t.Run("missing metadata", func(t *testing.T) {
		root := t.TempDir()
		configPath := filepath.Join(root, "config.yml")
		config := strings.ReplaceAll(string(testPlatformMetadataConfig("9.8.7")), "  productName: Test App\n", "")
		require.NoError(t, os.WriteFile(configPath, []byte(config), 0o600))

		err := renderProjectPlatformManifests(configPath, nil)

		require.ErrorContains(t, err, "wails config has no info.productName")
	})

	t.Run("missing maintainer", func(t *testing.T) {
		root := t.TempDir()
		configPath := filepath.Join(root, "config.yml")
		config := strings.ReplaceAll(string(testPlatformMetadataConfig("9.8.7")), "  maintainer: Test Maintainer <maintainer@example.com>\n", "")
		require.NoError(t, os.WriteFile(configPath, []byte(config), 0o600))

		err := renderProjectPlatformManifests(configPath, nil)

		require.ErrorContains(t, err, "wails config has no luxuryYacht.maintainer")
	})

	t.Run("missing template", func(t *testing.T) {
		root := t.TempDir()
		configPath := filepath.Join(root, "config.yml")
		require.NoError(t, os.WriteFile(configPath, testPlatformMetadataConfig("9.8.7"), 0o600))

		err := renderProjectPlatformManifests(configPath, []platformManifestSpec{{
			sourcePath: filepath.Join(root, "missing.template"),
			outputPath: filepath.Join(root, "output"),
		}})

		require.ErrorContains(t, err, "read platform manifest template")
	})

	t.Run("output directory", func(t *testing.T) {
		root := t.TempDir()
		configPath := filepath.Join(root, "config.yml")
		require.NoError(t, os.WriteFile(configPath, testPlatformMetadataConfig("9.8.7"), 0o600))
		templatePath := filepath.Join(root, "manifest.template")
		require.NoError(t, os.WriteFile(templatePath, []byte(appVersionPlaceholder), 0o600))
		blockedDirectory := filepath.Join(root, "blocked")
		require.NoError(t, os.WriteFile(blockedDirectory, []byte("file"), 0o600))

		err := renderProjectPlatformManifests(configPath, []platformManifestSpec{{
			sourcePath: templatePath,
			outputPath: filepath.Join(blockedDirectory, "manifest"),
		}})

		require.ErrorContains(t, err, "create platform manifest directory")
	})

	t.Run("output file", func(t *testing.T) {
		root := t.TempDir()
		configPath := filepath.Join(root, "config.yml")
		require.NoError(t, os.WriteFile(configPath, testPlatformMetadataConfig("9.8.7"), 0o600))
		templatePath := filepath.Join(root, "manifest.template")
		require.NoError(t, os.WriteFile(templatePath, []byte(appVersionPlaceholder), 0o600))
		outputDirectory := filepath.Join(root, "output")
		require.NoError(t, os.Mkdir(outputDirectory, 0o755))

		err := renderProjectPlatformManifests(configPath, []platformManifestSpec{{
			sourcePath: templatePath,
			outputPath: outputDirectory,
		}})

		require.ErrorContains(t, err, "write platform manifest")
	})
}

func testPlatformMetadataConfig(version string) []byte {
	return []byte(`info:
  companyName: Test Company
  productName: Test App
  productIdentifier: app.test.desktop
  description: Test description
  copyright: Copyright Test
  comments: Test comments
  version: ` + version + `
luxuryYacht:
  maintainer: Test Maintainer <maintainer@example.com>
`)
}
