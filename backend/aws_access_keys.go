package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/zalando/go-keyring"
)

type AWSAccessKey struct {
	Name            string `json:"name"`
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken,omitempty"`
}

const awsKeyringService = "com.luxury-yacht.cost-data.aws"

var errAWSAccessKeyMissing = errors.New("AWS access key is missing from the credential store")

type awsAccessKeyStore interface {
	set(string, AWSAccessKey) error
	get(string) (AWSAccessKey, error)
	delete(string) error
}

type keyringAWSAccessKeys struct{}

func (keyringAWSAccessKeys) set(id string, accessKey AWSAccessKey) error {
	data, err := json.Marshal(accessKey)
	if err != nil {
		return fmt.Errorf("could not encode AWS access key")
	}
	if err := keyring.Set(awsKeyringService, id, string(data)); err != nil {
		return fmt.Errorf("could not save AWS access key in the credential store")
	}
	return nil
}

func (keyringAWSAccessKeys) get(id string) (AWSAccessKey, error) {
	var accessKey AWSAccessKey
	data, err := keyring.Get(awsKeyringService, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return accessKey, errAWSAccessKeyMissing
	}
	if err != nil || json.Unmarshal([]byte(data), &accessKey) != nil {
		return AWSAccessKey{}, fmt.Errorf("could not read AWS access key from the credential store")
	}
	return accessKey, nil
}

func (keyringAWSAccessKeys) delete(id string) error {
	if err := keyring.Delete(awsKeyringService, id); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("could not remove AWS access key from the credential store")
	}
	return nil
}

func (p *PreferencesService) AddAWSAccessKeyProfile(key AWSAccessKey) error {
	key.Name = strings.TrimSpace(key.Name)
	key.AccessKeyID = strings.TrimSpace(key.AccessKeyID)
	key.SecretAccessKey = strings.TrimSpace(key.SecretAccessKey)
	key.SessionToken = strings.TrimSpace(key.SessionToken)
	if key.Name == "" || key.AccessKeyID == "" || key.SecretAccessKey == "" {
		return fmt.Errorf("a name, access key ID, and secret access key are required")
	}
	p.settingsMu.Lock()
	defer p.settingsMu.Unlock()
	settings, err := p.loadSettingsFile()
	if err != nil {
		return err
	}
	if slices.Contains(settings.AWSProfiles, key.Name) {
		return fmt.Errorf("AWS provider %q is already saved", key.Name)
	}
	id := uuid.NewString()
	if err := p.awsAccessKeys.set(id, key); err != nil {
		return err
	}
	settings.AWSProfiles = append(settings.AWSProfiles, key.Name)
	if settings.AWSKeyIDs == nil {
		settings.AWSKeyIDs = make(map[string]string)
	}
	settings.AWSKeyIDs[key.Name] = id
	if err := p.saveSettingsFile(settings); err != nil {
		return errors.Join(err, p.awsAccessKeys.delete(id))
	}
	return nil
}

func (p *PreferencesService) removeAWSAccessKeyLocked(settings *settingsFile, name string, index int) error {
	id := settings.AWSKeyIDs[name]
	key, err := p.awsAccessKeys.get(id)
	if err != nil && !errors.Is(err, errAWSAccessKeyMissing) {
		return err
	}
	hadKey := err == nil
	if err := p.awsAccessKeys.delete(id); err != nil {
		return err
	}
	delete(settings.AWSKeyIDs, name)
	settings.AWSProfiles = slices.Delete(settings.AWSProfiles, index, index+1)
	if err := p.saveSettingsFile(settings); err != nil {
		if hadKey {
			return errors.Join(err, p.awsAccessKeys.set(id, key))
		}
		return err
	}
	return nil
}

func (p *PreferencesService) resetAWSAccessKeysLocked() error {
	settings, err := p.loadSettingsFile()
	// Reset must still recover an unreadable settings file.
	if err != nil {
		return nil
	}
	var failures []error
	for id := range maps.Values(settings.AWSKeyIDs) {
		failures = append(failures, p.awsAccessKeys.delete(id))
	}
	return errors.Join(failures...)
}

func (p *PreferencesService) authForAWSProfile(settings *settingsFile, name string) (costdata.AWSAuthentication, error) {
	id := settings.AWSKeyIDs[name]
	if id == "" {
		return costdata.AWSAuthentication{Name: name, Profile: name}, nil
	}
	key, err := p.awsAccessKeys.get(id)
	if err != nil {
		// The provider exists but its credentials cannot be read; callers
		// explain this as a credential problem rather than a request failure.
		return costdata.AWSAuthentication{Name: name}, fmt.Errorf("%w: %w", costdata.ErrCredentials, err)
	}
	return costdata.AWSAuthentication{Name: name, AccessKey: &costdata.AWSAccessKey{
		AccessKeyID: key.AccessKeyID, SecretAccessKey: key.SecretAccessKey, SessionToken: key.SessionToken,
	}}, nil
}
