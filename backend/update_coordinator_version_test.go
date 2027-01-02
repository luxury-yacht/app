//go:build !headless

package backend

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestLoadDevAppInfoReadsWailsV3BuildConfig(t *testing.T) {
	originalVersion := Version
	t.Cleanup(func() { Version = originalVersion })
	Version = "dev"

	workingDirectory := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workingDirectory, "build"), 0o700); err != nil {
		t.Fatalf("create build directory: %v", err)
	}
	config := "version: '3'\ninfo:\n  version: v9.8.7\n"
	if err := os.WriteFile(filepath.Join(workingDirectory, "build", "config.yml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write build config: %v", err)
	}
	t.Chdir(workingDirectory)

	info := loadDevAppInfo()
	if info == nil {
		t.Fatal("loadDevAppInfo returned nil")
	}
	if info.Version != "v9.8.7 (dev)" {
		t.Fatalf("Version = %q, want v9.8.7 (dev)", info.Version)
	}
}

// semverRegex matches common SemVer strings and permits a leading "v" prefix.
var semverRegex = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

func isValidSemver(version string) bool {
	return semverRegex.MatchString(version)
}

func TestGetAppInfoDevReadsWails(t *testing.T) {
	origVersion, origBuild, origCommit := Version, BuildTime, GitCommit
	t.Cleanup(func() {
		Version, BuildTime, GitCommit = origVersion, origBuild, origCommit
	})
	Version, BuildTime, GitCommit = "dev", "dev", "dev"

	var updates *UpdateCoordinator
	info, err := updates.GetAppInfo()
	if err != nil {
		t.Fatalf("GetAppInfo error: %v", err)
	}
	if embedded := loadEmbeddedBuildInfo(); embedded != nil && embedded.Version != "dev" {
		if info.Version != embedded.Version || info.BuildTime != embedded.BuildTime || info.GitCommit != embedded.GitCommit || info.IsBeta != embedded.IsBeta || info.ExpiryDate != embedded.BetaExpiry {
			t.Fatalf("expected embedded build info %+v, got %+v", embedded, info)
		}
		return
	}
	version := info.Version
	// Dev builds append a suffix that should be ignored for SemVer validation.
	if before, ok := strings.CutSuffix(version, " (dev)"); ok {
		version = before
	}
	if !isValidSemver(version) || info.BuildTime != "dev" || info.GitCommit != "dev" || info.IsBeta {
		t.Fatalf("unexpected app info: %+v", info)
	}
}

func TestGetAppInfoNonDevUsesLdflags(t *testing.T) {
	origVersion, origBuild, origCommit := Version, BuildTime, GitCommit
	t.Cleanup(func() {
		Version, BuildTime, GitCommit = origVersion, origBuild, origCommit
	})
	Version = "1.0.0"
	BuildTime = "2024-01-01T00:00:00Z"
	GitCommit = "abc123"
	IsBetaBuild = "false"

	var updates *UpdateCoordinator
	info, err := updates.GetAppInfo()
	if err != nil {
		t.Fatalf("GetAppInfo error: %v", err)
	}
	if embedded := loadEmbeddedBuildInfo(); embedded != nil && embedded.Version != "dev" {
		if info.Version != embedded.Version || info.BuildTime != embedded.BuildTime || info.GitCommit != embedded.GitCommit || info.IsBeta != embedded.IsBeta || info.ExpiryDate != embedded.BetaExpiry {
			t.Fatalf("expected embedded build info %+v, got %+v", embedded, info)
		}
		return
	}
	if info.Version != Version || info.BuildTime != BuildTime || info.GitCommit != GitCommit || info.IsBeta {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestGetAppInfoIncludesBetaMetadata(t *testing.T) {
	origVersion, origBuild, origCommit, origBeta, origIsBeta := Version, BuildTime, GitCommit, BetaExpiry, IsBetaBuild
	t.Cleanup(func() {
		Version, BuildTime, GitCommit, BetaExpiry, IsBetaBuild = origVersion, origBuild, origCommit, origBeta, origIsBeta
	})

	Version = "2.0.0-beta.1"
	BuildTime = "2024-11-01T00:00:00Z"
	GitCommit = "ffeed"
	IsBetaBuild = "true"
	BetaExpiry = "2025-01-01T00:00:00Z"

	var updates *UpdateCoordinator
	info, err := updates.GetAppInfo()
	if err != nil {
		t.Fatalf("GetAppInfo error: %v", err)
	}
	if embedded := loadEmbeddedBuildInfo(); embedded != nil && embedded.Version != "dev" {
		// Treat embedded versions as beta only when the version string includes "-beta.".
		expectedIsBeta := strings.Contains(embedded.Version, "-beta.")
		if expectedIsBeta {
			if !info.IsBeta || info.ExpiryDate != embedded.BetaExpiry {
				t.Fatalf("expected embedded beta metadata: IsBeta=true and ExpiryDate=%q, got IsBeta=%v ExpiryDate=%q (embedded IsBeta=%v BetaExpiry=%q)",
					embedded.BetaExpiry, info.IsBeta, info.ExpiryDate, embedded.IsBeta, embedded.BetaExpiry)
			}
		} else if info.IsBeta {
			t.Fatalf("expected non-beta embedded build: IsBeta=false, got IsBeta=%v (embedded Version=%q IsBeta=%v BetaExpiry=%q)",
				info.IsBeta, embedded.Version, embedded.IsBeta, embedded.BetaExpiry)
		}
		return
	}
	if !info.IsBeta || info.ExpiryDate != BetaExpiry {
		t.Fatalf("expected beta metadata to be preserved, got %+v", info)
	}
}

func TestCheckBetaExpiryValidations(t *testing.T) {
	origVersion, origBeta, origIsBeta := Version, BetaExpiry, IsBetaBuild
	t.Cleanup(func() {
		Version, BetaExpiry, IsBetaBuild = origVersion, origBeta, origIsBeta
	})
	lifecycle := &ApplicationLifecycle{logger: NewLogger(5)}

	// invalid format
	BetaExpiry = "not-a-time"
	Version = "1.2.3"
	IsBetaBuild = "true"
	err := lifecycle.checkBetaExpiry()
	if err == nil {
		t.Fatalf("expected error for invalid beta expiry")
	}

	// expired beta
	expired := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	BetaExpiry = expired
	Version = "1.0.0"
	err = lifecycle.checkBetaExpiry()
	if err == nil || err.Error() == "" {
		t.Fatalf("expected expiry error, got %v", err)
	}

	// valid, near expiry should warn but not error
	future := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	BetaExpiry = future
	err = lifecycle.checkBetaExpiry()
	if err != nil {
		t.Fatalf("expected no error for future beta, got %v", err)
	}
}

func TestCheckBetaExpirySkippedForNonBeta(t *testing.T) {
	origVersion, origBeta, origIsBeta := Version, BetaExpiry, IsBetaBuild
	t.Cleanup(func() {
		Version, BetaExpiry, IsBetaBuild = origVersion, origBeta, origIsBeta
	})

	Version = "1.0.0"
	BetaExpiry = time.Now().Add(-24 * time.Hour).Format(time.RFC3339)
	IsBetaBuild = "false"

	lifecycle := &ApplicationLifecycle{}
	if err := lifecycle.checkBetaExpiry(); err != nil {
		t.Fatalf("expected skip for non-beta builds, got %v", err)
	}
}

func TestApplyEmbeddedBuildInfoConfiguresRuntimeMetadata(t *testing.T) {
	originalDSN := SentryDSN
	originalTargets := UpdaterTargets
	t.Cleanup(func() {
		SentryDSN = originalDSN
		UpdaterTargets = originalTargets
	})

	applyEmbeddedBuildInfo(&embeddedBuildInfo{
		Version:        "v1.2.3",
		SentryDSN:      "https://public@example.com/1",
		UpdaterTargets: []string{"darwin/arm64", "linux/amd64"},
	})

	if SentryDSN != "https://public@example.com/1" {
		t.Fatalf("SentryDSN = %q, want embedded value", SentryDSN)
	}
	if strings.Join(UpdaterTargets, ",") != "darwin/arm64,linux/amd64" {
		t.Fatalf("UpdaterTargets = %q, want embedded values", UpdaterTargets)
	}
}
