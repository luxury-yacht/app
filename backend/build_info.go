package backend

import (
	"embed"
	"encoding/json"
	"strconv"
)

// Version variables that can be set at build time
// These will be set via ldflags during build
var (
	Version        = "dev"
	BuildTime      = "dev"
	GitCommit      = "dev"
	BetaExpiry     = ""
	IsBetaBuild    = "false"
	SentryDSN      = ""
	UpdaterTargets []string
)

//go:embed buildinfo/*.json
var buildInfoFS embed.FS

type embeddedBuildInfo struct {
	Version        string   `json:"version"`
	BuildTime      string   `json:"buildTime"`
	GitCommit      string   `json:"gitCommit"`
	IsBeta         bool     `json:"isBeta"`
	BetaExpiry     string   `json:"betaExpiry"`
	SentryDSN      string   `json:"sentryDsn,omitempty"`
	UpdaterTargets []string `json:"updaterTargets,omitempty"`
}

func init() {
	if info := loadEmbeddedBuildInfo(); info != nil {
		applyEmbeddedBuildInfo(info)
	}
}

func applyEmbeddedBuildInfo(info *embeddedBuildInfo) {
	if info == nil {
		return
	}
	Version = info.Version
	BuildTime = info.BuildTime
	GitCommit = info.GitCommit
	BetaExpiry = info.BetaExpiry
	IsBetaBuild = strconv.FormatBool(info.IsBeta)
	SentryDSN = info.SentryDSN
	UpdaterTargets = append([]string(nil), info.UpdaterTargets...)
}

func loadEmbeddedBuildInfo() *embeddedBuildInfo {
	candidates := []string{
		"buildinfo/generated.json",
		"buildinfo/default.json",
	}

	for _, candidate := range candidates {
		data, err := buildInfoFS.ReadFile(candidate)
		if err != nil {
			continue
		}

		var info embeddedBuildInfo
		if err := json.Unmarshal(data, &info); err != nil {
			continue
		}

		if info.Version != "" {
			return &info
		}
	}

	return nil
}
