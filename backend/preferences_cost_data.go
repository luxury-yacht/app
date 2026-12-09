package backend

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/luxury-yacht/app/backend/costdata"
)

type AWSProfileEntry struct {
	Name      string `json:"name"`
	Assigned  bool   `json:"assigned"`
	AccessKey bool   `json:"accessKey"`
}

type AWSProfileSettings struct {
	Profiles        []AWSProfileEntry `json:"profiles"`
	AssignedProfile string            `json:"assignedProfile"`
}

func (p *PreferencesService) GetAWSProfileSettings(clusterID string) (AWSProfileSettings, error) {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return AWSProfileSettings{}, err
	}
	assigned := make(map[string]bool)
	for _, cluster := range settings.Clusters {
		assigned[cluster.AWSProfile] = true
	}
	profiles := make([]AWSProfileEntry, 0, len(settings.AWSProfiles))
	for _, name := range settings.AWSProfiles {
		profiles = append(profiles, AWSProfileEntry{Name: name, Assigned: assigned[name], AccessKey: settings.AWSKeyIDs[name] != ""})
	}
	return AWSProfileSettings{Profiles: profiles, AssignedProfile: settings.Clusters[clusterID].AWSProfile}, nil
}

func (p *PreferencesService) AddAWSProfile(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("AWS profile name is required")
	}
	return p.updateAWSProfileSettings(func(settings *settingsFile) error {
		if slices.Contains(settings.AWSProfiles, name) {
			return fmt.Errorf("AWS profile %q is already saved", name)
		}
		settings.AWSProfiles = append(settings.AWSProfiles, name)
		return nil
	})
}

func (p *PreferencesService) RemoveAWSProfile(name string) error {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return err
	}
	index := slices.Index(settings.AWSProfiles, name)
	if index < 0 {
		return fmt.Errorf("AWS provider %q is not saved", name)
	}
	for _, cluster := range settings.Clusters {
		if cluster.AWSProfile == name {
			return fmt.Errorf("AWS provider %q is assigned to a cluster", name)
		}
	}
	if settings.AWSKeyIDs[name] != "" {
		return p.removeAWSAccessKeyLocked(settings, name, index)
	}
	settings.AWSProfiles = slices.Delete(settings.AWSProfiles, index, index+1)
	return p.saveSettingsFile(settings)
}

func (p *PreferencesService) SetClusterAWSProfile(clusterID, name string) error {
	if strings.TrimSpace(clusterID) == "" {
		return fmt.Errorf("cluster ID is required")
	}
	return p.updateAWSProfileSettings(func(settings *settingsFile) error {
		if name != "" && !slices.Contains(settings.AWSProfiles, name) {
			return fmt.Errorf("AWS profile %q is not saved", name)
		}
		section := settings.Clusters[clusterID]
		section.AWSProfile = name
		settings.setClusterSection(clusterID, section)
		return nil
	})
}

func (p *PreferencesService) updateAWSProfileSettings(update func(*settingsFile) error) error {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return err
	}
	if err := update(settings); err != nil {
		return err
	}
	return p.saveSettingsFile(settings)
}

func (p *PreferencesService) resolveAWSAuth(clusterID string) (costdata.AWSAuthentication, error) {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return costdata.AWSAuthentication{}, err
	}
	if name := settings.Clusters[clusterID].AWSProfile; name != "" {
		return p.authForAWSProfile(settings, name)
	}
	if len(settings.AWSProfiles) == 0 {
		return costdata.AWSAuthentication{}, nil
	}
	return p.authForAWSProfile(settings, settings.AWSProfiles[0])
}

func normalizeAWSProfileSettings(settings *settingsFile) {
	names := slices.Clone(settings.AWSProfiles)
	// Older settings stored profile names only on clusters. Retain those
	// assignments and add their names in cluster ID order for a stable default.
	for _, id := range slices.Sorted(maps.Keys(settings.Clusters)) {
		cluster := settings.Clusters[id]
		name := strings.TrimSpace(cluster.AWSProfile)
		if name != cluster.AWSProfile {
			cluster.AWSProfile = name
			settings.Clusters[id] = cluster
		}
		if name != "" {
			names = append(names, name)
		}
	}
	settings.AWSProfiles = uniqueAWSProfileNames(names)
}

func uniqueAWSProfileNames(names []string) []string {
	var profiles []string
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name != "" && !seen[name] {
			seen[name] = true
			profiles = append(profiles, name)
		}
	}
	return profiles
}
