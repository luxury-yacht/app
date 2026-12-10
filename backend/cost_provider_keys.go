package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/zalando/go-keyring"
)

const costProviderKeyringService = "com.luxury-yacht.cost-data"

var errCostProviderKeyMissing = errors.New("cost provider key is missing from the credential store")

// costProviderKey is the credential a provider keeps in the OS credential
// store: an AWS access key or a GCP API key.
type costProviderKey struct {
	AccessKey *CostProviderAccessKey `json:"accessKey,omitempty"`
	APIKey    string                 `json:"apiKey,omitempty"`
}

type costProviderKeyStore interface {
	set(string, costProviderKey) error
	get(string) (costProviderKey, error)
	delete(string) error
}

type keyringCostProviderKeys struct{}

func (keyringCostProviderKeys) set(id string, key costProviderKey) error {
	data, err := json.Marshal(key)
	if err != nil {
		return fmt.Errorf("could not encode the cost provider key")
	}
	if err := keyring.Set(costProviderKeyringService, id, string(data)); err != nil {
		return fmt.Errorf("could not save the cost provider key in the credential store")
	}
	return nil
}

func (keyringCostProviderKeys) get(id string) (costProviderKey, error) {
	var key costProviderKey
	data, err := keyring.Get(costProviderKeyringService, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return key, errCostProviderKeyMissing
	}
	if err != nil || json.Unmarshal([]byte(data), &key) != nil {
		return costProviderKey{}, fmt.Errorf("could not read the cost provider key from the credential store")
	}
	return key, nil
}

func (keyringCostProviderKeys) delete(id string) error {
	if err := keyring.Delete(costProviderKeyringService, id); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("could not remove the cost provider key from the credential store")
	}
	return nil
}

// typedCostProviderKey is the key a save request types for the provider's
// method; nil when it types none, which keeps a saved key of the same method.
func typedCostProviderKey(request SaveCostProviderRequest) (*costProviderKey, error) {
	switch {
	case request.Method == CostProviderMethodAWSAccessKey && request.AccessKey != nil:
		return typedAccessKey(*request.AccessKey)
	case request.Method == CostProviderMethodGCPAPIKey && request.APIKey != nil:
		return typedAPIKey(*request.APIKey)
	case request.Method == CostProviderMethodAWSAccessKey || request.Method == CostProviderMethodGCPAPIKey:
		return nil, nil
	case request.AccessKey != nil || request.APIKey != nil:
		return nil, fmt.Errorf("sign-in method %q takes no key", request.Method)
	default:
		return nil, nil
	}
}

func typedAccessKey(typed CostProviderAccessKey) (*costProviderKey, error) {
	key := CostProviderAccessKey{
		AccessKeyID:     strings.TrimSpace(typed.AccessKeyID),
		SecretAccessKey: strings.TrimSpace(typed.SecretAccessKey),
		SessionToken:    strings.TrimSpace(typed.SessionToken),
	}
	if key.AccessKeyID == "" || key.SecretAccessKey == "" {
		return nil, fmt.Errorf("an access key ID and secret access key are required")
	}
	return &costProviderKey{AccessKey: &key}, nil
}

func typedAPIKey(typed string) (*costProviderKey, error) {
	apiKey := strings.TrimSpace(typed)
	if apiKey == "" {
		return nil, fmt.Errorf("an API key is required")
	}
	return &costProviderKey{APIKey: apiKey}, nil
}

// stageCostProviderKey applies the credential-store change an edit or delete
// needs and returns how to undo it if settings cannot be saved. A provider
// keeps its saved key only while its method stays the same.
func (p *PreferencesService) stageCostProviderKey(previous, next settingsCostProvider, key *costProviderKey) (func() error, error) {
	switch {
	case next.storesKey() && key != nil:
		return p.replaceCostProviderKey(previous, next.ID, *key)
	case next.storesKey():
		if previous.Method != next.Method {
			return nil, fmt.Errorf("sign-in method %q needs a key", next.Method)
		}
		return func() error { return nil }, nil
	case previous.storesKey():
		return p.removeCostProviderKey(previous.ID)
	default:
		return func() error { return nil }, nil
	}
}

func (p *PreferencesService) replaceCostProviderKey(previous settingsCostProvider, id string, key costProviderKey) (func() error, error) {
	restore := func() error { return p.costProviderKeys.delete(id) }
	if previous.storesKey() {
		old, err := p.costProviderKeys.get(id)
		if err != nil && !errors.Is(err, errCostProviderKeyMissing) {
			return nil, err
		}
		if err == nil {
			restore = func() error { return p.costProviderKeys.set(id, old) }
		}
	}
	if err := p.costProviderKeys.set(id, key); err != nil {
		return nil, err
	}
	return restore, nil
}

func (p *PreferencesService) removeCostProviderKey(id string) (func() error, error) {
	old, err := p.costProviderKeys.get(id)
	if err != nil && !errors.Is(err, errCostProviderKeyMissing) {
		return nil, err
	}
	hadKey := err == nil
	if err := p.costProviderKeys.delete(id); err != nil {
		return nil, err
	}
	return func() error {
		if hadKey {
			return p.costProviderKeys.set(id, old)
		}
		return nil
	}, nil
}

// resetStoredSettingsLocked removes every saved provider's key, then the
// settings file. If either step fails, the keys it removed come back, so the
// settings that remain never name deleted credentials.
func (p *PreferencesService) resetStoredSettingsLocked(removeSettings func() error) error {
	restoreKeys, err := p.removeAllCostProviderKeysLocked()
	if err != nil {
		return err
	}
	if err := removeSettings(); err != nil {
		return errors.Join(err, restoreKeys())
	}
	return nil
}

// removeAllCostProviderKeysLocked removes each saved provider's key, as a
// provider delete stages it, and returns how to put them all back. When one
// cannot be removed, it puts back those it already removed and fails.
func (p *PreferencesService) removeAllCostProviderKeysLocked() (func() error, error) {
	var undos []func() error
	restore := func() error {
		var errs []error
		for i := len(undos) - 1; i >= 0; i-- {
			errs = append(errs, undos[i]())
		}
		return errors.Join(errs...)
	}
	settings, err := p.loadSettingsFile()
	// Reset must still recover an unreadable settings file.
	if err != nil {
		return restore, nil
	}
	for _, provider := range settings.CostProviders {
		if !provider.storesKey() {
			continue
		}
		undo, err := p.removeCostProviderKey(provider.ID)
		if err != nil {
			return nil, errors.Join(err, restore())
		}
		undos = append(undos, undo)
	}
	return restore, nil
}

// pricingProvider loads what a saved provider needs to read prices: an AWS
// profile name or access key, or a GCP API key; an Azure public provider
// needs nothing.
func (p *PreferencesService) pricingProvider(provider settingsCostProvider) (costPricingProvider, error) {
	resolved := costPricingProvider{Name: provider.Name, Cloud: provider.Cloud}
	if provider.Method == CostProviderMethodAWSProfile {
		resolved.AWS.Profile = provider.Profile
	}
	if !provider.storesKey() {
		return resolved, nil
	}
	key, err := p.costProviderKeys.get(provider.ID)
	switch {
	case err != nil:
	case provider.Method == CostProviderMethodAWSAccessKey && key.AccessKey != nil:
		resolved.AWS.AccessKey = &costdata.AWSAccessKey{
			AccessKeyID: key.AccessKey.AccessKeyID, SecretAccessKey: key.AccessKey.SecretAccessKey, SessionToken: key.AccessKey.SessionToken,
		}
		return resolved, nil
	case provider.Method == CostProviderMethodGCPAPIKey && key.APIKey != "":
		resolved.GCP.APIKey = key.APIKey
		return resolved, nil
	default:
		err = errCostProviderKeyMissing
	}
	// The provider exists but its credentials cannot be read; callers explain
	// this as a credential problem rather than a request failure.
	return resolved, fmt.Errorf("%w: %w", costdata.ErrCredentials, err)
}
