package backend

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/util/homedir"
)

type KubeconfigDiscoveryState string

const (
	KubeconfigDiscoveryStateAvailable          KubeconfigDiscoveryState = "available"
	KubeconfigDiscoveryStateSearchPathsMissing KubeconfigDiscoveryState = "search_paths_missing"
	KubeconfigDiscoveryStateNoKubeconfigs      KubeconfigDiscoveryState = "no_kubeconfigs"
)

type KubeconfigDiscoveryResult struct {
	Kubeconfigs []KubeconfigInfo         `json:"kubeconfigs"`
	State       KubeconfigDiscoveryState `json:"state"`
	SearchPaths []string                 `json:"searchPaths"`
}

type kubeconfigWatchDirectory struct {
	dir         string
	unfiltered  bool
	filterFiles map[string]struct{}
}

type searchPathPrune struct {
	removedClusterIDs   []string
	remainingSelections []string
	remainingParsed     []kubeconfigSelection
}

// shouldSkipKubeconfigName leaves hidden files and the copies that editors and tools make
// out of directory scans. Any other file is judged by its contents.
func shouldSkipKubeconfigName(name string) bool {
	if strings.HasPrefix(name, ".") && name != ".kubeconfig" {
		return true
	}

	skipPatterns := []string{
		".bak", ".backup", ".old", ".tmp", ".swp", ".swo",
		"~", ".orig", ".rej", ".lock", ".log", ".yaml.bak",
	}

	lower := strings.ToLower(name)
	for _, pattern := range skipPatterns {
		if strings.HasSuffix(lower, pattern) {
			return true
		}
	}

	return false
}

func firstExistingKubeconfigDirectory(searchPaths []string) string {
	for _, entry := range searchPaths {
		resolved := resolveKubeconfigSearchPath(entry)
		if resolved == "" {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil {
			continue
		}
		if info.IsDir() {
			return resolved
		}
		parent := filepath.Dir(resolved)
		if parent == "" {
			continue
		}
		parentInfo, err := os.Stat(parent)
		if err == nil && parentInfo.IsDir() {
			return parent
		}
	}
	return ""
}

// normalizeKubeconfigSearchPaths drops blank and repeated entries. A folder name can start
// or end in a space.
func normalizeKubeconfigSearchPaths(paths []string) []string {
	normalized := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))

	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		resolved := resolveKubeconfigSearchPath(path)
		key := kubeconfigPathKey(resolved)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, path)
	}

	return normalized
}

// resolveKubeconfigSearchPath expands home directory references for discovery.
func resolveKubeconfigSearchPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}

	if strings.HasPrefix(path, "~") {
		home := homedir.HomeDir()
		if home != "" {
			if path == "~" {
				path = home
			} else if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\") {
				path = filepath.Join(home, path[2:])
			}
		}
	}

	return filepath.Clean(path)
}

// loadKubeconfigFile reads a kubeconfig. Its errors reach the log and the window, so they
// do not repeat what the file holds, as a parse error can. That can be a secret.
func loadKubeconfigFile(path string) (*clientcmdapi.Config, error) {
	config, err := clientcmd.LoadFromFile(path)
	if err == nil {
		// The certificate files can have paths relative to the kubeconfig.
		err = clientcmd.ResolveLocalPaths(config)
	}
	var unreadable *fs.PathError
	if err != nil && !errors.As(err, &unreadable) {
		return nil, fmt.Errorf("the contents of %s are not a valid kubeconfig", path)
	}
	return config, err
}

// kubeconfigPathKey normalizes path keys for comparisons.
func kubeconfigPathKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

// pathsEqual compares paths with OS-specific case rules.
func pathsEqual(left, right string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

// selectionChangeIntent captures the parsed/validated selection intent before runtime work begins.
type selectionChangeIntent struct {
	generation              uint64
	normalizedSelections    []kubeconfigSelection
	normalizedSelectionText []string
	clearSelection          bool
}

func selectionSetsEqual(left, right []string) bool {
	return slices.Equal(left, right)
}

func mergeKubeconfigWatchDirectory(dirMap map[string]*kubeconfigWatchDirectory, resolved string) {
	info, statErr := os.Stat(resolved)
	if statErr == nil && info.IsDir() {
		addKubeconfigWatchDirectory(dirMap, kubeconfigPathKey(resolved), resolved, nil)
		return
	}

	parentDir := filepath.Dir(resolved)
	parentInfo, parentErr := os.Stat(parentDir)
	if parentErr != nil || !parentInfo.IsDir() {
		return
	}
	addKubeconfigWatchDirectory(dirMap, kubeconfigPathKey(parentDir), parentDir,
		map[string]struct{}{filepath.Base(resolved): {}})
}

// Full-directory admission dominates filename filters in both discovery and
// watcher retargeting. Callers retain their existing path-key normalization.
func addKubeconfigWatchDirectory(entries map[string]*kubeconfigWatchDirectory, key, dir string, filters map[string]struct{}) {
	entry := entries[key]
	if entry == nil {
		entry = &kubeconfigWatchDirectory{dir: dir}
		entries[key] = entry
	}
	mergeWatchedPathFilters(entry, filters)
}

func mergeWatchedPathFilters(entry *kubeconfigWatchDirectory, filters map[string]struct{}) {
	if len(filters) == 0 {
		entry.unfiltered = true
		entry.filterFiles = nil
		return
	}
	if entry.unfiltered {
		return
	}
	if entry.filterFiles == nil {
		entry.filterFiles = make(map[string]struct{})
	}
	for name := range filters {
		entry.filterFiles[name] = struct{}{}
	}
}

func kubeconfigWatchedPaths(dirMap map[string]*kubeconfigWatchDirectory) []watchedPath {
	result := make([]watchedPath, 0, len(dirMap))
	for _, entry := range dirMap {
		wp := watchedPath{dir: entry.dir}
		if !entry.unfiltered && entry.filterFiles != nil {
			wp.filterFiles = entry.filterFiles
		}
		result = append(result, wp)
	}
	return result
}

type kubeconfigSelectionKey struct {
	path    string
	context string
}

type kubeconfigFileInspection struct {
	missing  bool
	loadErr  error
	contexts map[string]struct{}
}

type kubeconfigFileInspector struct {
	cache map[string]kubeconfigFileInspection
}

type changedKubeconfigAction uint8

const (
	changedKubeconfigKeep changedKubeconfigAction = iota
	changedKubeconfigReconnect
	changedKubeconfigDeselect
)

func changedKubeconfigPathSet(paths []string) map[string]struct{} {
	changed := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		changed[kubeconfigPathKey(filepath.Clean(path))] = struct{}{}
	}
	return changed
}

func newKubeconfigSelectionKey(path, contextName string) kubeconfigSelectionKey {
	return kubeconfigSelectionKey{path: kubeconfigPathKey(filepath.Clean(path)), context: contextName}
}

func kubeconfigContextExists(inspection kubeconfigFileInspection, contextName string) bool {
	_, exists := inspection.contexts[contextName]
	return exists
}

func (i *kubeconfigFileInspector) inspect(path string) kubeconfigFileInspection {
	cleanPath := filepath.Clean(path)
	cacheKey := kubeconfigPathKey(cleanPath)
	if cached, ok := i.cache[cacheKey]; ok {
		return cached
	}
	inspection := inspectKubeconfigFile(cleanPath)
	i.cache[cacheKey] = inspection
	return inspection
}

func inspectKubeconfigFile(path string) kubeconfigFileInspection {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return kubeconfigFileInspection{missing: true}
	}
	if err != nil {
		return kubeconfigFileInspection{loadErr: err}
	}
	if info.IsDir() {
		return kubeconfigFileInspection{loadErr: fmt.Errorf("path is a directory")}
	}
	config, err := loadKubeconfigFile(path)
	if err != nil {
		return kubeconfigFileInspection{loadErr: err}
	}
	contexts := make(map[string]struct{}, len(config.Contexts))
	for contextName := range config.Contexts {
		contexts[contextName] = struct{}{}
	}
	return kubeconfigFileInspection{contexts: contexts}
}

// kubeconfigEntries is empty for a kubeconfig that cannot be used.
type kubeconfigEntries struct {
	target [sha256.Size]byte // the server and account, for reconnect priority
	opaque opaqueTokens      // credentials whose account cannot be identified
	all    [sha256.Size]byte // all entries of the selected context
}

// kubeconfigReading is one reading of the kubeconfig of a cluster. Its clients are built
// from the reading that says what they use, so a file that changes meanwhile cannot make
// the two differ.
type kubeconfigReading struct {
	kubeconfigSelection
	source  clientcmd.ConfigAccess // where client-go writes a login that it has renewed
	config  *clientcmdapi.Config   // the context, server and user of the cluster
	entries kubeconfigEntries
	err     error // why the kubeconfig cannot be used
	// actionsWaited is true if actions on the cluster waited for this reading.
	actionsWaited bool
}

// confirmContextUsable says why a context cannot be used, or nil. It refuses what kubectl
// refuses, and a context for which kubectl asks for a login. kubectl looks at the login
// only for a server that uses TLS, so one behind "kubectl proxy" needs none. A missing
// token file is not refused here: it is only reported when the cluster connects.
func confirmContextUsable(config *clientcmdapi.Config, name string) error {
	// client-go treats an empty context name as a request for the current context.
	if name == "" {
		return errors.New("kubeconfig context must have a name")
	}
	selected, exists := config.Contexts[name]
	if !exists {
		return fmt.Errorf("context %q is not in this kubeconfig", name)
	}
	cluster, exists := config.Clusters[selected.Cluster]
	if !exists {
		return fmt.Errorf("cluster %q of context %q is not in this kubeconfig", selected.Cluster, name)
	}
	if _, exists := config.AuthInfos[selected.AuthInfo]; !exists && rest.IsConfigTransportTLS(rest.Config{Host: cluster.Server}) {
		if selected.AuthInfo == "" {
			return fmt.Errorf("context %q names no user, and the app cannot ask for a login", name)
		}
		return fmt.Errorf("user %q of context %q is not in this kubeconfig, and the app cannot ask for a login", selected.AuthInfo, name)
	}
	kubectl := clientcmd.NewNonInteractiveClientConfig(*config, name, &clientcmd.ConfigOverrides{}, nil)
	return kubectl.(*clientcmd.DirectClientConfig).ConfirmUsable()
}

func readKubeconfig(selection kubeconfigSelection) kubeconfigReading {
	source := clientcmd.NewDefaultClientConfigLoadingRules()
	source.ExplicitPath = selection.Path
	reading := kubeconfigReading{kubeconfigSelection: selection, source: source}
	if reading.config, reading.err = loadKubeconfigFile(selection.Path); reading.err != nil {
		return reading
	}
	if reading.err = confirmContextUsable(reading.config, selection.Context); reading.err != nil {
		return reading
	}
	reading.config.CurrentContext = selection.Context
	keepEntriesOfContext(reading.config, selection.Context)
	reading.entries, reading.err = kubeconfigEntriesOf(reading.config)
	return reading
}

// keepEntriesOfContext leaves out what a usable context does not name. client-go's
// MinifyConfig also drops an entry without a name, and refuses a user that is not there.
// kubectl uses the one and ignores the other.
func keepEntriesOfContext(config *clientcmdapi.Config, name string) {
	selected := config.Contexts[name]
	users := make(map[string]*clientcmdapi.AuthInfo, 1)
	if user, exists := config.AuthInfos[selected.AuthInfo]; exists {
		users[selected.AuthInfo] = user
	}
	config.Contexts = map[string]*clientcmdapi.Context{name: selected}
	config.Clusters = map[string]*clientcmdapi.Cluster{selected.Cluster: config.Clusters[selected.Cluster]}
	config.AuthInfos = users
}

// restConfig returns new connection settings. Callers retain their own transport,
// diagnostic, and timeout policies.
func (r kubeconfigReading) restConfig() (*rest.Config, error) {
	if r.err != nil {
		return nil, r.err
	}
	config, err := clientcmd.NewNonInteractiveClientConfig(*r.config, r.config.CurrentContext, &clientcmd.ConfigOverrides{}, r.source).ClientConfig()
	if err != nil {
		return nil, err
	}
	if err := r.useOwnLogin(config); err != nil {
		return nil, err
	}
	return config, nil
}

// kubeconfigEntriesOf counts client certificates by file name because client-go
// rereads them when tools renew them. Missing files still make the config unusable.
func kubeconfigEntriesOf(config *clientcmdapi.Config) (kubeconfigEntries, error) {
	content := config.DeepCopy()
	if err := clientcmdapi.FlattenConfig(content); err != nil {
		return kubeconfigEntries{}, err
	}
	// FlattenConfig removes the CA path. Keep both path and bytes on the
	// comparison copy because client-go reloads the named file on rotation.
	for name, cluster := range content.Clusters {
		cluster.CertificateAuthority = config.Clusters[name].CertificateAuthority
	}
	content.AuthInfos = config.AuthInfos
	accounts, opaque := kubeconfigAccounts(config.AuthInfos)
	target, err := clientcmd.Write(clientcmdapi.Config{Clusters: content.Clusters, AuthInfos: accounts})
	if err != nil {
		return kubeconfigEntries{}, err
	}
	all, err := clientcmd.Write(*content)
	if err != nil {
		return kubeconfigEntries{}, err
	}
	return kubeconfigEntries{target: sha256.Sum256(target), opaque: opaque, all: sha256.Sum256(all)}, nil
}
