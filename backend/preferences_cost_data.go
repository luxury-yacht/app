package backend

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/luxury-yacht/app/backend/costdata"
)

// CostCloud is a cloud whose prices a cost provider reads.
type CostCloud string

const (
	CostCloudAWS   CostCloud = "aws"
	CostCloudAzure CostCloud = "azure"
)

// CostProviderMethod is how a cost provider signs in to its cloud.
type CostProviderMethod string

const (
	// CostProviderMethodAWSProfile uses a named profile from the AWS configuration.
	CostProviderMethodAWSProfile CostProviderMethod = "aws-profile"
	// CostProviderMethodAWSAccessKey uses an access key kept in the system
	// credential store.
	CostProviderMethodAWSAccessKey CostProviderMethod = "aws-access-key"
	// CostProviderMethodAzurePublic reads Azure's public retail prices, which
	// need no credentials.
	CostProviderMethodAzurePublic CostProviderMethod = "azure-public"
)

// CostCloudMethods is a supported cloud and its sign-in methods.
type CostCloudMethods struct {
	Cloud   CostCloud            `json:"cloud"`
	Methods []CostProviderMethod `json:"methods"`
}

// costProviderClouds lists, in display order, the clouds providers can price.
var costProviderClouds = []CostCloudMethods{
	{Cloud: CostCloudAWS, Methods: []CostProviderMethod{CostProviderMethodAWSProfile, CostProviderMethodAWSAccessKey}},
	{Cloud: CostCloudAzure, Methods: []CostProviderMethod{CostProviderMethodAzurePublic}},
}

// settingsCostProvider is a saved provider. An access-key provider's key lives
// in the credential store under the provider's ID, never in settings.json.
type settingsCostProvider struct {
	ID     string             `json:"id"`
	Name   string             `json:"name"`
	Cloud  CostCloud          `json:"cloud"`
	Method CostProviderMethod `json:"method"`
	// Profile is the AWS profile name of an AWS-profile provider.
	Profile string `json:"profile,omitempty"`
}

func (provider settingsCostProvider) usesAccessKey() bool {
	return provider.Method == CostProviderMethodAWSAccessKey
}

// CostProvider is a saved provider as Settings lists it.
type CostProvider struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Cloud   CostCloud          `json:"cloud"`
	Method  CostProviderMethod `json:"method"`
	Profile string             `json:"profile,omitempty"`
	// ClusterIDs lists, in ID order, the clusters that always use this
	// provider, including clusters whose kubeconfig context no longer exists.
	ClusterIDs []string `json:"clusterIds"`
}

// CostProviderSettings is the saved provider list, in matching order, and
// the clouds a provider can be added for.
type CostProviderSettings struct {
	Providers []CostProvider     `json:"providers"`
	Clouds    []CostCloudMethods `json:"clouds"`
}

type CostProviderAccessKey struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken,omitempty"`
}

type SaveCostProviderRequest struct {
	// ID names the provider to edit; empty adds a provider at the end.
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Cloud   CostCloud          `json:"cloud"`
	Method  CostProviderMethod `json:"method"`
	Profile string             `json:"profile,omitempty"`
	// AccessKey replaces the stored access key. An edit that keeps the
	// access-key method may omit it to keep the stored key.
	AccessKey *CostProviderAccessKey `json:"accessKey,omitempty"`
	// ClusterIDs are the clusters that always use this provider. A listed
	// cluster leaves any other provider it was assigned to.
	ClusterIDs []string `json:"clusterIds"`
}

func (p *PreferencesService) GetCostProviders() (CostProviderSettings, error) {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return CostProviderSettings{}, err
	}
	providers := make([]CostProvider, 0, len(settings.CostProviders))
	for _, provider := range settings.CostProviders {
		providers = append(providers, CostProvider{
			ID: provider.ID, Name: provider.Name, Cloud: provider.Cloud, Method: provider.Method,
			Profile: provider.Profile, ClusterIDs: settings.clustersAssignedTo(provider.ID),
		})
	}
	return CostProviderSettings{Providers: providers, Clouds: costProviderClouds}, nil
}

// SaveCostProvider adds a provider or edits one, and makes exactly the
// requested clusters use it.
func (p *PreferencesService) SaveCostProvider(request SaveCostProviderRequest) error {
	next, err := validCostProvider(request)
	if err != nil {
		return err
	}
	clusterIDs, err := costProviderClusterIDs(request.ClusterIDs)
	if err != nil {
		return err
	}
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return err
	}
	index, previous, err := settings.costProviderToSave(request.ID, next.Name)
	if err != nil {
		return err
	}
	next.ID = previous.ID
	if next.ID == "" {
		next.ID = uuid.NewString()
	}
	undo, err := p.stageCostProviderKey(previous, next, request.AccessKey)
	if err != nil {
		return err
	}
	if index < 0 {
		settings.CostProviders = append(settings.CostProviders, next)
	} else {
		settings.CostProviders[index] = next
	}
	settings.assignCostProviderClusters(next.ID, clusterIDs)
	return p.saveOrUndo(settings, undo)
}

func (p *PreferencesService) DeleteCostProvider(id string) error {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return err
	}
	index := settings.costProviderIndex(id)
	if index < 0 {
		return fmt.Errorf("cost provider %q is not saved", id)
	}
	undo, err := p.stageCostProviderKey(settings.CostProviders[index], settingsCostProvider{}, nil)
	if err != nil {
		return err
	}
	settings.assignCostProviderClusters(id, nil)
	settings.CostProviders = slices.Delete(settings.CostProviders, index, index+1)
	return p.saveOrUndo(settings, undo)
}

// ReorderCostProviders sets the order automatic matching searches.
func (p *PreferencesService) ReorderCostProviders(ids []string) error {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return err
	}
	current := make([]string, 0, len(settings.CostProviders))
	for _, provider := range settings.CostProviders {
		current = append(current, provider.ID)
	}
	if !equalStringSets(ids, current) {
		return fmt.Errorf("the provider order must list every saved provider once")
	}
	reordered := make([]settingsCostProvider, 0, len(ids))
	for _, id := range ids {
		reordered = append(reordered, settings.CostProviders[settings.costProviderIndex(id)])
	}
	settings.CostProviders = reordered
	return p.saveSettingsFile(settings)
}

func validCostProvider(request SaveCostProviderRequest) (settingsCostProvider, error) {
	provider := settingsCostProvider{Name: strings.TrimSpace(request.Name), Cloud: request.Cloud, Method: request.Method}
	if provider.Name == "" {
		return provider, fmt.Errorf("a provider name is required")
	}
	cloud := slices.IndexFunc(costProviderClouds, func(c CostCloudMethods) bool { return c.Cloud == request.Cloud })
	if cloud < 0 || !slices.Contains(costProviderClouds[cloud].Methods, request.Method) {
		return provider, fmt.Errorf("cloud %q has no sign-in method %q", request.Cloud, request.Method)
	}
	if request.Method == CostProviderMethodAWSProfile {
		provider.Profile = strings.TrimSpace(request.Profile)
		if provider.Profile == "" {
			return provider, fmt.Errorf("an AWS profile name is required")
		}
	}
	return provider, nil
}

func costProviderClusterIDs(clusterIDs []string) ([]string, error) {
	trimmed := make([]string, 0, len(clusterIDs))
	for _, id := range clusterIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, fmt.Errorf("cluster ID is required")
		}
		if !slices.Contains(trimmed, id) {
			trimmed = append(trimmed, id)
		}
	}
	return trimmed, nil
}

// costProviderToSave finds the provider an edit replaces (index -1 adds one)
// and rejects a name another provider already uses.
func (settings *settingsFile) costProviderToSave(id, name string) (int, settingsCostProvider, error) {
	index := -1
	if id != "" {
		if index = settings.costProviderIndex(id); index < 0 {
			return index, settingsCostProvider{}, fmt.Errorf("cost provider %q is not saved", id)
		}
	}
	for i, provider := range settings.CostProviders {
		if i != index && provider.Name == name {
			return index, settingsCostProvider{}, fmt.Errorf("cost provider %q is already saved", name)
		}
	}
	if index < 0 {
		return index, settingsCostProvider{}, nil
	}
	return index, settings.CostProviders[index], nil
}

func (settings *settingsFile) costProviderIndex(id string) int {
	return slices.IndexFunc(settings.CostProviders, func(provider settingsCostProvider) bool { return provider.ID == id })
}

// clustersAssignedTo returns, in ID order, the clusters assigned to a provider.
func (settings *settingsFile) clustersAssignedTo(providerID string) []string {
	clusterIDs := []string{}
	for _, id := range slices.Sorted(maps.Keys(settings.Clusters)) {
		if settings.Clusters[id].CostProvider == providerID {
			clusterIDs = append(clusterIDs, id)
		}
	}
	return clusterIDs
}

// assignCostProviderClusters makes exactly clusterIDs use the provider; each
// cluster section keeps its other settings.
func (settings *settingsFile) assignCostProviderClusters(providerID string, clusterIDs []string) {
	for _, id := range settings.clustersAssignedTo(providerID) {
		if !slices.Contains(clusterIDs, id) {
			section := settings.Clusters[id]
			section.CostProvider = ""
			settings.setClusterSection(id, section)
		}
	}
	for _, id := range clusterIDs {
		section := settings.Clusters[id]
		section.CostProvider = providerID
		settings.setClusterSection(id, section)
	}
}

// costProviderFor picks the provider that prices a cluster's nodes on a
// cloud. The cluster's explicit provider always wins, even when it belongs to
// another cloud; otherwise the first saved provider for the cloud is used.
func (settings *settingsFile) costProviderFor(clusterID string, cloud CostCloud) (settingsCostProvider, bool) {
	if index := settings.costProviderIndex(settings.Clusters[clusterID].CostProvider); index >= 0 {
		provider := settings.CostProviders[index]
		return provider, provider.Cloud == cloud
	}
	index := slices.IndexFunc(settings.CostProviders, func(provider settingsCostProvider) bool { return provider.Cloud == cloud })
	if index < 0 {
		return settingsCostProvider{}, false
	}
	return settings.CostProviders[index], true
}

// stageCostProviderKey applies the credential-store change an edit or delete
// needs and returns how to undo it if settings cannot be saved.
func (p *PreferencesService) stageCostProviderKey(previous, next settingsCostProvider, key *CostProviderAccessKey) (func() error, error) {
	switch {
	case next.usesAccessKey() && key != nil:
		return p.replaceCostProviderKey(previous, next.ID, *key)
	case next.usesAccessKey():
		if !previous.usesAccessKey() {
			return nil, fmt.Errorf("an access key ID and secret access key are required")
		}
		return func() error { return nil }, nil
	case previous.usesAccessKey():
		return p.removeCostProviderKey(previous.ID)
	default:
		return func() error { return nil }, nil
	}
}

func (p *PreferencesService) replaceCostProviderKey(previous settingsCostProvider, id string, key CostProviderAccessKey) (func() error, error) {
	key = CostProviderAccessKey{
		AccessKeyID:     strings.TrimSpace(key.AccessKeyID),
		SecretAccessKey: strings.TrimSpace(key.SecretAccessKey),
		SessionToken:    strings.TrimSpace(key.SessionToken),
	}
	if key.AccessKeyID == "" || key.SecretAccessKey == "" {
		return nil, fmt.Errorf("an access key ID and secret access key are required")
	}
	restore := func() error { return p.awsAccessKeys.delete(id) }
	if previous.usesAccessKey() {
		old, err := p.awsAccessKeys.get(id)
		if err != nil && !errors.Is(err, errAWSAccessKeyMissing) {
			return nil, err
		}
		if err == nil {
			restore = func() error { return p.awsAccessKeys.set(id, old) }
		}
	}
	if err := p.awsAccessKeys.set(id, key); err != nil {
		return nil, err
	}
	return restore, nil
}

func (p *PreferencesService) removeCostProviderKey(id string) (func() error, error) {
	old, err := p.awsAccessKeys.get(id)
	if err != nil && !errors.Is(err, errAWSAccessKeyMissing) {
		return nil, err
	}
	hadKey := err == nil
	if err := p.awsAccessKeys.delete(id); err != nil {
		return nil, err
	}
	return func() error {
		if hadKey {
			return p.awsAccessKeys.set(id, old)
		}
		return nil
	}, nil
}

// saveOrUndo saves settings, undoing a staged credential-store change if the
// save fails.
func (p *PreferencesService) saveOrUndo(settings *settingsFile, undo func() error) error {
	if err := p.saveSettingsFile(settings); err != nil {
		return errors.Join(err, undo())
	}
	return nil
}

// costPricingProvider is the saved provider that prices a cluster's nodes on
// one cloud. The zero value means no provider covers the cluster.
type costPricingProvider struct {
	// Name is the provider's display name, for logs.
	Name  string
	Cloud CostCloud
	// AWS signs an AWS provider's price requests; an Azure provider reads
	// public prices and has none.
	AWS costdata.AWSAuthentication
}

func (provider costPricingProvider) configured() bool {
	return provider.Cloud != ""
}

// resolveCostProvider returns the provider that prices a cluster's nodes on a
// cloud; a cluster with no matching provider gets the zero provider. A
// provider whose credentials cannot be read is returned with an ErrCredentials
// error, so callers can name it.
func (p *PreferencesService) resolveCostProvider(clusterID string, cloud CostCloud) (costPricingProvider, error) {
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return costPricingProvider{}, err
	}
	provider, ok := settings.costProviderFor(clusterID, cloud)
	if !ok {
		return costPricingProvider{}, nil
	}
	return p.pricingProvider(provider)
}

// normalizeCostProviders repairs a hand-edited provider list: names are
// trimmed, and entries without an ID or name, or repeating one, are dropped.
func normalizeCostProviders(providers []settingsCostProvider) []settingsCostProvider {
	var kept []settingsCostProvider
	ids := make(map[string]bool, len(providers))
	names := make(map[string]bool, len(providers))
	for _, provider := range providers {
		provider.Name = strings.TrimSpace(provider.Name)
		if provider.ID == "" || provider.Name == "" || ids[provider.ID] || names[provider.Name] {
			continue
		}
		ids[provider.ID], names[provider.Name] = true, true
		kept = append(kept, provider)
	}
	return kept
}
