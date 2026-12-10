package backend

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/zalando/go-keyring"
)

const awsKeyringService = "com.luxury-yacht.cost-data.aws"

var errAWSAccessKeyMissing = errors.New("AWS access key is missing from the credential store")

type awsAccessKeyStore interface {
	set(string, CostProviderAccessKey) error
	get(string) (CostProviderAccessKey, error)
	delete(string) error
}

type keyringAWSAccessKeys struct{}

func (keyringAWSAccessKeys) set(id string, accessKey CostProviderAccessKey) error {
	data, err := json.Marshal(accessKey)
	if err != nil {
		return fmt.Errorf("could not encode AWS access key")
	}
	if err := keyring.Set(awsKeyringService, id, string(data)); err != nil {
		return fmt.Errorf("could not save AWS access key in the credential store")
	}
	return nil
}

func (keyringAWSAccessKeys) get(id string) (CostProviderAccessKey, error) {
	var accessKey CostProviderAccessKey
	data, err := keyring.Get(awsKeyringService, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return accessKey, errAWSAccessKeyMissing
	}
	if err != nil || json.Unmarshal([]byte(data), &accessKey) != nil {
		return CostProviderAccessKey{}, fmt.Errorf("could not read AWS access key from the credential store")
	}
	return accessKey, nil
}

func (keyringAWSAccessKeys) delete(id string) error {
	if err := keyring.Delete(awsKeyringService, id); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("could not remove AWS access key from the credential store")
	}
	return nil
}

// resetStoredSettingsLocked removes every saved provider's access key, then
// the settings file. If either step fails, the keys it removed come back, so
// the settings that remain never name deleted credentials.
func (p *PreferencesService) resetStoredSettingsLocked(removeSettings func() error) error {
	restoreKeys, err := p.removeAllAWSAccessKeysLocked()
	if err != nil {
		return err
	}
	if err := removeSettings(); err != nil {
		return errors.Join(err, restoreKeys())
	}
	return nil
}

// removeAllAWSAccessKeysLocked removes each saved provider's access key, as a
// provider delete stages it, and returns how to put them all back. When one
// cannot be removed, it puts back those it already removed and fails.
func (p *PreferencesService) removeAllAWSAccessKeysLocked() (func() error, error) {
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
		if !provider.usesAccessKey() {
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
// profile name or access key; an Azure public provider needs nothing.
func (p *PreferencesService) pricingProvider(provider settingsCostProvider) (costPricingProvider, error) {
	resolved := costPricingProvider{Name: provider.Name, Cloud: provider.Cloud}
	switch {
	case provider.usesAccessKey():
		key, err := p.awsAccessKeys.get(provider.ID)
		if err != nil {
			// The provider exists but its credentials cannot be read; callers
			// explain this as a credential problem rather than a request failure.
			return resolved, fmt.Errorf("%w: %w", costdata.ErrCredentials, err)
		}
		resolved.AWS.AccessKey = &costdata.AWSAccessKey{
			AccessKeyID: key.AccessKeyID, SecretAccessKey: key.SecretAccessKey, SessionToken: key.SessionToken,
		}
	case provider.Method == CostProviderMethodAWSProfile:
		resolved.AWS.Profile = provider.Profile
	}
	return resolved, nil
}
