/*
 * backend/resources/helm/helm_releases.go
 *
 * Helm release operations.
 * - Fetches release details, manifests, and values.
 */

package helm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/types"
	"helm.sh/helm/v4/pkg/action"
	chartutil "helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
	releaseapi "helm.sh/helm/v4/pkg/release"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/rest"
)

// ReleaseDetails returns detailed information about a Helm release.
func (s *Service) ReleaseDetails(ctx context.Context, namespace, name string) (*HelmReleaseDetails, error) {
	actionConfig, release, err := s.getRelease(namespace, name)
	if err != nil {
		return nil, err
	}

	historyClient := action.NewHistory(actionConfig)
	history, err := releaseHistory(historyClient, name)
	if err != nil {
		s.logWarn(fmt.Sprintf("Failed to get Helm history for %s/%s: %v", namespace, name, err))
	}

	resources := s.extractResourcesFromManifest(ctx, release.Manifest, namespace)
	opts := resourcemodel.ResourceModelBuildOptions{
		Materialization: resourcemodel.MaterializeSummaryFacts | resourcemodel.MaterializeDetailFacts,
	}
	model := BuildResourceModel(s.deps.Common.ClusterID, release, namespace)
	facts := BuildFacts(release, history, opts)

	details := &HelmReleaseDetails{
		Kind:             "helmrelease",
		Name:             model.Ref.Name,
		Namespace:        model.Ref.Namespace,
		Chart:            facts.Chart,
		Version:          facts.Version,
		AppVersion:       facts.AppVersion,
		StatusProjection: types.NewStatusProjection(model.Status),
		Revision:         facts.Revision,
		Updated:          helmUpdatedAge(facts.Updated),
		Description:      facts.Description,
		Notes:            facts.Notes,
		Values:           release.Config,
		Labels:           model.Metadata.Labels,
		Annotations:      model.Metadata.Annotations,
	}

	for _, h := range facts.History {
		status := statusPresentation(h.Status, h.Description)
		details.History = append(details.History, HelmRevision{
			Revision:         h.Revision,
			Updated:          helmUpdatedAge(h.Updated),
			StatusProjection: types.NewStatusProjection(status),
			Chart:            h.Chart,
			AppVersion:       h.AppVersion,
			Description:      h.Description,
		})
	}

	s.logDebug(fmt.Sprintf("Release %s/%s manifest size: %d", namespace, name, len(release.Manifest)))
	details.Resources = resources
	s.logDebug(fmt.Sprintf("Extracted %d resources for release %s/%s", len(details.Resources), namespace, name))

	return details, nil
}

// ReleaseManifest returns the rendered manifest and revision of a Helm release.
func (s *Service) ReleaseManifest(namespace, name string) (string, int, error) {
	_, release, err := s.getRelease(namespace, name)
	if err != nil {
		return "", 0, err
	}

	return release.Manifest, release.Version, nil
}

// HelmReleaseValues holds the Values tab's three views of one release revision.
type HelmReleaseValues struct {
	// Defaults are the chart's own values, including subchart defaults.
	Defaults map[string]interface{}
	// Merged are the values Helm rendered with (`helm get values --all`).
	Merged map[string]interface{}
	// Overrides are the user-supplied values (`helm get values`).
	Overrides map[string]interface{}
	// SubchartPaths locate each subchart's values, nested subcharts included.
	// Helm copies the parent's `global` values into every one of them.
	SubchartPaths [][]string
}

// ReleaseValues returns a release's chart defaults, merged values, and user
// overrides, all computed from the single stored revision it reads.
func (s *Service) ReleaseValues(namespace, name string) (HelmReleaseValues, int, error) {
	_, release, err := s.getRelease(namespace, name)
	if err != nil {
		return HelmReleaseValues{}, 0, err
	}

	defaults, err := chartutil.CoalesceValues(release.Chart, map[string]interface{}{})
	if err != nil {
		return HelmReleaseValues{}, 0, fmt.Errorf("failed to compute chart defaults for release %s: %w", name, err)
	}
	merged, err := chartutil.CoalesceValues(release.Chart, release.Config)
	if err != nil {
		return HelmReleaseValues{}, 0, fmt.Errorf("failed to get values for release %s: %w", name, err)
	}

	return HelmReleaseValues{
		Defaults:      defaults,
		Merged:        merged,
		Overrides:     release.Config,
		SubchartPaths: subchartPaths(release.Chart, nil),
	}, release.Version, nil
}

// subchartPaths lists dependency value paths in the order Helm coalesces them:
// a subchart's values live under its name inside its parent's values.
func subchartPaths(ch *chart.Chart, parent []string) [][]string {
	var paths [][]string
	for _, dependency := range ch.Dependencies() {
		path := append(append([]string{}, parent...), dependency.Name())
		paths = append(paths, path)
		paths = append(paths, subchartPaths(dependency, path)...)
	}
	return paths
}

// getRelease keeps the client, configuration, and release-read policy shared by
// the object panel's detail, manifest, and values reads.
func (s *Service) getRelease(namespace, name string) (*action.Configuration, *release.Release, error) {
	if err := s.ensureClient(); err != nil {
		return nil, nil, err
	}
	actionConfig, err := s.initActionConfig(s.helmSettings(namespace), namespace)
	if err != nil {
		return nil, nil, err
	}
	value, err := latestRelease(actionConfig, name)
	if err != nil {
		err = fmt.Errorf("failed to get release %s: %w", name, err)
		if IsReleaseNotFound(err) {
			err = errorstatus.NotFound(err)
		}
		return nil, nil, err
	}
	return actionConfig, value, nil
}

// latestRelease reads a release's latest stored revision.
func latestRelease(actionConfig *action.Configuration, name string) (*release.Release, error) {
	record, err := action.NewGet(actionConfig).Run(name)
	if err != nil {
		return nil, err
	}
	return storedRelease(record)
}

// releaseHistory reads every stored revision of a release.
func releaseHistory(client *action.History, name string) ([]*release.Release, error) {
	records, err := client.Run(name)
	if err != nil {
		return nil, err
	}
	history := make([]*release.Release, 0, len(records))
	for _, record := range records {
		revision, err := storedRelease(record)
		if err != nil {
			return nil, err
		}
		history = append(history, revision)
	}
	return history, nil
}

// storedRelease unwraps the record Helm returns as an untyped interface. Helm's
// storage keeps v1 releases, so any other type is a format this app can't read.
func storedRelease(record releaseapi.Releaser) (*release.Release, error) {
	rel, ok := record.(*release.Release)
	if !ok || rel == nil {
		return nil, fmt.Errorf("unsupported Helm release record %T", record)
	}
	return rel, nil
}

// IsReleaseNotFound reports that Helm storage has no record of the release:
// it was uninstalled. Failures reaching the cluster, even API 404s, are not.
func IsReleaseNotFound(err error) bool {
	return errors.Is(err, driver.ErrReleaseNotFound)
}

// Deletes and rollbacks wait as `helm uninstall` and `helm rollback` do by
// default: for chart hooks, each for up to five minutes, and not for the
// release's other objects. Helm refuses an unset strategy and reads a zero
// timeout as 30 seconds. They also wait for a deleted hook to be gone before
// creating it again, as Helm v3 did, and report a hook that outlasts a wait
// as the chart's outcome (hookWait).
const (
	waitForHooksOnly = kube.HookOnlyStrategy
	hookTimeout      = 5 * time.Minute
)

// DeleteRelease removes a Helm release. It returns a message for the user
// naming the objects Helm left in the cluster, or "" when it left none.
func (s *Service) DeleteRelease(namespace, name string) (string, error) {
	failure := fmt.Sprintf("Failed to delete Helm release %s/%s", namespace, name)
	if err := s.ensureClient(); err != nil {
		return "", s.logDeleteError(err, failure, name)
	}

	settings := s.helmSettings(namespace)
	actionConfig, err := s.initActionConfig(settings, namespace)
	if err != nil {
		return "", s.logDeleteError(err, failure, name)
	}

	client := action.NewUninstall(actionConfig)
	client.WaitStrategy = waitForHooksOnly
	client.Timeout = hookTimeout
	waitForHooks(actionConfig)
	failures := recordUninstallFailures(actionConfig)
	res, err := client.Run(name)
	left := objectsLeft(res)
	if err != nil {
		err = s.logDeleteError(chartHookOutcome(err, failures), failure, name)
		err = fmt.Errorf("failed to delete Helm release: %w", err)
		if left == "" {
			return "", err
		}
		return "", errorstatus.WithMessage(
			fmt.Sprintf("%s\n\nSome of the release's objects are still in the cluster.\n\n%s", err.Error(), left), err)
	}

	s.logInfo(fmt.Sprintf("Deleted Helm release %s/%s", namespace, name))
	if left == "" {
		return "", nil
	}
	return fmt.Sprintf("Deleted Helm release %s/%s, but some of its objects are still in the cluster.\n\n%s",
		namespace, name, left), nil
}

// objectsLeft is Helm's list of the release's objects an uninstall left in the
// cluster: objects the chart keeps by policy, objects no longer owned by the
// release, and objects it couldn't read to check. Helm can return it with an
// error, such as a post-delete hook's failure after the objects were deleted,
// and removes the release's history either way.
func objectsLeft(res *releaseapi.UninstallReleaseResponse) string {
	if res == nil {
		return ""
	}
	return strings.TrimSpace(res.Info)
}

// ReleaseRevision is one stored revision of a release: what rolling back to it
// reinstates.
type ReleaseRevision struct {
	Revision    int
	Deployed    time.Time
	Description string
	// Current marks the release's latest revision, the one a rollback replaces,
	// whatever its status.
	Current  bool
	Manifest string
}

// ReleaseHistory returns every stored revision of a release, newest first.
func (s *Service) ReleaseHistory(namespace, name string) ([]ReleaseRevision, error) {
	actionConfig, latest, err := s.getRelease(namespace, name)
	if err != nil {
		return nil, err
	}
	history, err := releaseHistory(action.NewHistory(actionConfig), name)
	if err != nil {
		return nil, fmt.Errorf("failed to get history for release %s: %w", name, err)
	}
	revisions := make([]ReleaseRevision, 0, len(history))
	for _, rel := range history {
		revision := ReleaseRevision{Revision: rel.Version, Current: rel.Version == latest.Version, Manifest: rel.Manifest}
		if rel.Info != nil {
			revision.Deployed = rel.Info.LastDeployed
			revision.Description = rel.Info.Description
		}
		revisions = append(revisions, revision)
	}
	slices.SortFunc(revisions, func(a, b ReleaseRevision) int { return b.Revision - a.Revision })
	return revisions, nil
}

// RollbackRelease rolls a release back to a stored revision with `helm
// rollback`'s defaults. Helm reads revision 0 as "the previous revision", so a
// revision below 1 is rejected.
func (s *Service) RollbackRelease(namespace, name string, revision int) error {
	if revision < 1 {
		return errorstatus.BadRequest(fmt.Errorf("rollback of release %s requires a revision, got %d", name, revision))
	}
	if err := s.ensureClient(); err != nil {
		return err
	}
	settings := s.helmSettings(namespace)
	actionConfig, err := s.initActionConfig(settings, namespace)
	if err != nil {
		return err
	}
	waitForHooks(actionConfig)
	client := action.NewRollback(actionConfig)
	client.Version = revision
	client.WaitStrategy = waitForHooksOnly
	client.Timeout = hookTimeout
	client.MaxHistory = settings.MaxHistory
	if err := client.Run(name); err != nil {
		err = fmt.Errorf("failed to roll back release %s to revision %d: %w", name, revision, err)
		if IsReleaseNotFound(err) {
			err = errorstatus.NotFound(err)
		}
		return err
	}

	s.logInfo(fmt.Sprintf("Rolled back Helm release %s/%s to revision %d", namespace, name, revision))
	return nil
}

func (s *Service) ensureClient() error {
	if s.deps.Common.EnsureClient != nil {
		if err := s.deps.Common.EnsureClient("HelmRelease"); err != nil {
			return err
		}
	}
	return nil
}

// helmSettings targets the release namespace as `helm -n` does: Helm builds
// manifest objects that name no namespace into it, so without it a rollback
// or uninstall changes the kubeconfig context namespace's objects.
//
// cli.New also reads the helm command line's HELM_KUBE* overrides for the
// cluster address, credentials, identity and TLS checks. The app acts only on
// the selected kubeconfig context, so those are cleared.
func (s *Service) helmSettings(namespace string) *cli.EnvSettings {
	settings := cli.New()
	settings.KubeConfig = s.deps.Common.SelectedKubeconfig
	settings.KubeContext = s.deps.Common.SelectedContext
	settings.KubeAPIServer = ""
	settings.KubeToken = ""
	settings.KubeAsUser = ""
	settings.KubeAsGroups = nil
	settings.KubeCaFile = ""
	settings.KubeTLSServerName = ""
	settings.KubeInsecureSkipTLSVerify = false
	settings.SetNamespace(namespace)
	return settings
}

func (s *Service) initActionConfig(settings *cli.EnvSettings, namespace string) (*action.Configuration, error) {
	if s.deps.ActionConfigFactory != nil {
		return s.deps.ActionConfigFactory(settings, namespace)
	}
	actionConfig := action.NewConfiguration(action.ConfigurationSetLogger(logHandler{logger: s.deps.Common.Logger}))
	if err := actionConfig.Init(s.clientGetter(settings), namespace, "secret"); err != nil {
		return nil, fmt.Errorf("failed to initialize Helm configuration: %w", err)
	}
	return actionConfig, nil
}

// clientGetter makes Helm use the connection of the cluster's clients. By itself, Helm
// reads the kubeconfig again for each step, and it can name another cluster or account by
// then, or be half written. So Helm gets an empty one, and a server that it needs to accept
// that.
func (s *Service) clientGetter(settings *cli.EnvSettings) genericclioptions.RESTClientGetter {
	getter := settings.RESTClientGetter()
	flags, ok := getter.(*genericclioptions.ConfigFlags)
	if !ok || s.deps.Common.RestConfig == nil {
		return getter
	}
	noFile, noContext := os.DevNull, ""
	flags.KubeConfig, flags.Context, flags.APIServer = &noFile, &noContext, &s.deps.Common.RestConfig.Host
	configure := flags.WrapConfigFn
	flags.WrapConfigFn = func(*rest.Config) *rest.Config {
		return configure(rest.CopyConfig(s.deps.Common.RestConfig))
	}
	return flags
}

func (s *Service) extractResourcesFromManifest(ctx context.Context, manifest, defaultNamespace string) []HelmResource {
	var resources []HelmResource
	for _, resource := range ParseManifestResources(manifest, defaultNamespace) {
		identity := resourcemodel.ResolveHelmManifestResourceIdentityWithResolver(
			ctx,
			s.deps.Common.ResourceResolver,
			resource.APIVersion,
			resource.Kind,
			resource.Namespace,
			resource.Name,
			resource.NamespaceExplicit,
		)
		resources = append(resources, HelmResource{
			Kind:       resource.Kind,
			APIVersion: resource.APIVersion,
			Name:       resource.Name,
			Namespace:  identity.Namespace,
			Scope:      string(identity.Scope),
		})
	}
	return resources
}

func helmUpdatedAge(updated *metav1.Time) string {
	if updated == nil || updated.IsZero() {
		return ""
	}
	return common.FormatAge(updated.Time)
}

func (s *Service) logDebug(msg string) {
	applog.Debug(s.deps.Common.Logger, msg, logsources.Helm)
}

func (s *Service) logWarn(msg string) {
	applog.Warn(s.deps.Common.Logger, msg, logsources.Helm)
}

func (s *Service) logDeleteError(err error, msg string, privateResourceNames ...string) error {
	operation := common.DynamicResourceRequestOperation(common.DynamicResourceRequestSpec{
		Action: "delete", Group: resourcemodel.HelmReleaseGVK.Group, Version: resourcemodel.HelmReleaseGVK.Version, Resource: releaseResource, Namespaced: true,
	}).WithPrivateResourceNames(privateResourceNames...)
	return s.deps.Common.LogRequestFailure(
		err,
		msg,
		operation,
		logsources.Helm,
	)
}

func (s *Service) logInfo(msg string) {
	applog.Info(s.deps.Common.Logger, msg, logsources.Helm)
}
