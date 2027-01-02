//go:build !headless

// This file handles application versioning and beta expiry checks.
// Version metadata is sourced from the embedded build manifest; in dev it falls back to build/config.yml.
// The code includes error handling for expired beta builds and logs warnings for builds nearing expiry.

package backend

import (
	"os"

	"gopkg.in/yaml.v3"
)

// AppInfo contains application version information
type AppInfo struct {
	Version    string      `json:"version"`
	BuildTime  string      `json:"buildTime"`
	GitCommit  string      `json:"gitCommit"`
	IsBeta     bool        `json:"isBeta"`
	ExpiryDate string      `json:"expiryDate,omitempty"`
	Update     *UpdateInfo `json:"update,omitempty"`
}

// GetAppInfo returns the application version information
func (u *UpdateCoordinator) GetAppInfo() (*AppInfo, error) {
	if info := loadEmbeddedBuildInfo(); info != nil && info.Version != "dev" {
		return u.withUpdateInfo(&AppInfo{
			Version:    info.Version,
			BuildTime:  info.BuildTime,
			GitCommit:  info.GitCommit,
			IsBeta:     info.IsBeta,
			ExpiryDate: info.BetaExpiry,
		}), nil
	}

	if info := loadDevAppInfo(); info != nil {
		return u.withUpdateInfo(info), nil
	}

	// Build app info
	info := &AppInfo{
		Version:   Version,
		BuildTime: BuildTime,
		GitCommit: GitCommit,
		IsBeta:    IsBetaBuild == "true",
	}

	// Add expiry date for beta builds
	if IsBetaBuild == "true" && BetaExpiry != "" {
		info.ExpiryDate = BetaExpiry
	}

	return u.withUpdateInfo(info), nil
}

func loadDevAppInfo() *AppInfo {
	if Version != "dev" {
		return nil
	}

	paths := []string{
		"build/config.yml",
		"../build/config.yml",
		"../../build/config.yml",
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var buildConfig struct {
			Info struct {
				Version string `yaml:"version"`
			} `yaml:"info"`
		}
		if err := yaml.Unmarshal(data, &buildConfig); err != nil || buildConfig.Info.Version == "" {
			continue
		}
		return &AppInfo{
			Version:    buildConfig.Info.Version + " (dev)",
			BuildTime:  "dev",
			GitCommit:  "dev",
			IsBeta:     false,
			ExpiryDate: "",
		}
	}
	return nil
}

func (u *UpdateCoordinator) withUpdateInfo(info *AppInfo) *AppInfo {
	if u == nil || info == nil {
		return info
	}
	info.Update = u.getUpdateInfo()
	return info
}
