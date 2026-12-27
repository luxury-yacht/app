package backend

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/logsources"
)

// watchedPath describes a watched directory and an optional filename filter.
type watchedPath struct {
	dir         string
	filterFiles map[string]struct{}
}

type kubeconfigWatchDebounce struct {
	timer        *time.Timer
	timerChannel <-chan time.Time
	changedPaths map[string]struct{}
}

// newFSWatcher is replaced in tests.
var newFSWatcher = fsnotify.NewWatcher

type kubeconfigWatcher struct {
	logger    *Logger
	watcher   *fsnotify.Watcher
	onChange  func([]string)
	stopCh    chan struct{}
	stoppedCh chan struct{}

	mu sync.Mutex
	// directoryLost is set when a watched directory was removed or renamed.
	directoryLost bool
	watched       []watchedPath
	fileFilters   map[string]map[string]struct{}
}

func newKubeconfigWatcher(logger *Logger, onChange func([]string)) (*kubeconfigWatcher, error) {
	fsWatcher, err := newFSWatcher()
	if err != nil {
		return nil, err
	}

	w := &kubeconfigWatcher{
		logger:      logger,
		watcher:     fsWatcher,
		onChange:    onChange,
		stopCh:      make(chan struct{}),
		stoppedCh:   make(chan struct{}),
		fileFilters: make(map[string]map[string]struct{}),
	}

	go w.eventLoop()
	return w, nil
}

func (w *kubeconfigWatcher) eventLoop() {
	defer close(w.stoppedCh)
	debounce := newKubeconfigWatchDebounce()

	for {
		// A replaced watcher closes its channels, which brings the loop back here.
		watcher := w.currentWatcher()
		select {
		case <-w.stopCh:
			debounce.stop()
			return

		case event, ok := <-watcher.Events:
			if ok && isRelevantFSEvent(event) && w.acceptsEvent(event) {
				debounce.record(event.Name)
			}

		case _, ok := <-watcher.Errors:
			if ok {
				w.logWatcherError()
			}

		case <-debounce.timerChannel:
			debounce.flush(w.onChange)
		}
	}
}

func (w *kubeconfigWatcher) logWatcherError() {
	if w.logger != nil {
		w.logger.Warn("kubeconfig watcher error", logsources.KubeconfigWatcher)
	}
}

func newKubeconfigWatchDebounce() *kubeconfigWatchDebounce {
	return &kubeconfigWatchDebounce{changedPaths: make(map[string]struct{})}
}

func (d *kubeconfigWatchDebounce) record(path string) {
	d.changedPaths[filepath.Clean(path)] = struct{}{}
	if d.timer != nil {
		d.timer.Stop()
	}
	d.timer = time.NewTimer(config.KubeconfigWatcherDebounceInterval)
	d.timerChannel = d.timer.C
}

func (d *kubeconfigWatchDebounce) flush(onChange func([]string)) {
	d.timerChannel = nil
	if len(d.changedPaths) == 0 || onChange == nil {
		return
	}

	paths := make([]string, 0, len(d.changedPaths))
	for path := range d.changedPaths {
		paths = append(paths, path)
	}
	d.changedPaths = make(map[string]struct{})
	onChange(paths)
}

func (d *kubeconfigWatchDebounce) stop() {
	if d.timer != nil {
		d.timer.Stop()
	}
}

func (w *kubeconfigWatcher) currentWatcher() *fsnotify.Watcher {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.watcher
}

func (w *kubeconfigWatcher) acceptsEvent(event fsnotify.Event) bool {
	if event.Op == fsnotify.Write && isDirectory(event.Name) {
		// Windows reports this when a file in the folder changes. The file has its own event.
		return false
	}
	if event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
		w.mu.Lock()
		lost := slices.ContainsFunc(w.watched, func(watched watchedPath) bool { return watched.dir == event.Name })
		w.directoryLost = w.directoryLost || lost
		w.mu.Unlock()
		if lost {
			return true
		}
	}
	return w.acceptsEventPath(event.Name)
}

func (w *kubeconfigWatcher) acceptsEventPath(path string) bool {
	filename := filepath.Base(path)
	dir := filepath.Dir(path)

	w.mu.Lock()
	defer w.mu.Unlock()
	filters, hasFilters := w.fileFilters[dir]
	if !hasFilters {
		return !shouldSkipKubeconfigName(filename)
	}
	_, accepted := filters[filename]
	return accepted
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// isRelevantFSEvent includes a changed permission (Chmod): the app may no longer read a
// kubeconfig, or may again.
func isRelevantFSEvent(event fsnotify.Event) bool {
	return event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Rename|fsnotify.Remove|fsnotify.Chmod) != 0
}

func (w *kubeconfigWatcher) updateWatchedPaths(paths []watchedPath) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped() {
		return nil
	}

	currentDirs := watchedPathDirectories(w.watched)
	if w.directoryLost {
		if err := w.replaceWatcher(); err != nil {
			return err
		}
		currentDirs = nil
	}
	merged := mergeWatchedPaths(paths)
	desiredDirs := mergedWatchedPathDirectories(merged)
	w.reconcileWatchedDirectories(currentDirs, desiredDirs)
	w.replaceWatchedPaths(merged)
	return nil
}

// replaceWatcher starts over with a new fsnotify watcher. On macOS the old one
// still follows the files of a renamed directory under their old names, and
// reports nothing for new files of the same name. The caller holds w.mu.
func (w *kubeconfigWatcher) replaceWatcher() error {
	replacement, err := newFSWatcher()
	if err != nil {
		return err
	}
	old := w.watcher
	w.watcher, w.directoryLost = replacement, false
	_ = old.Close()
	return nil
}

func mergeWatchedPaths(paths []watchedPath) map[string]*kubeconfigWatchDirectory {
	merged := make(map[string]*kubeconfigWatchDirectory, len(paths))
	for _, wp := range paths {
		info, err := os.Stat(wp.dir)
		if err != nil || !info.IsDir() {
			continue
		}

		addKubeconfigWatchDirectory(merged, wp.dir, wp.dir, wp.filterFiles)
	}
	return merged
}

func watchedPathDirectories(paths []watchedPath) map[string]struct{} {
	directories := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		directories[path.dir] = struct{}{}
	}
	return directories
}

func mergedWatchedPathDirectories(paths map[string]*kubeconfigWatchDirectory) map[string]struct{} {
	directories := make(map[string]struct{}, len(paths))
	for dir := range paths {
		directories[dir] = struct{}{}
	}
	return directories
}

func (w *kubeconfigWatcher) reconcileWatchedDirectories(currentDirs, desiredDirs map[string]struct{}) {
	for dir := range currentDirs {
		if _, ok := desiredDirs[dir]; ok {
			continue
		}
		_ = w.watcher.Remove(dir)
	}
	for dir := range desiredDirs {
		if _, ok := currentDirs[dir]; ok {
			continue
		}
		if err := w.watcher.Add(dir); err != nil && w.logger != nil {
			w.logger.Warn("Failed to watch directory: "+dir, logsources.KubeconfigWatcher)
		}
	}
}

func (w *kubeconfigWatcher) replaceWatchedPaths(merged map[string]*kubeconfigWatchDirectory) {
	w.watched = kubeconfigWatchedPaths(merged)
	w.fileFilters = make(map[string]map[string]struct{})
	for _, path := range w.watched {
		if path.filterFiles != nil {
			w.fileFilters[path.dir] = path.filterFiles
		}
	}
}

func (w *kubeconfigWatcher) stopped() bool {
	select {
	case <-w.stopCh:
		return true
	default:
		return false
	}
}

// stop holds the lock while it closes the watcher, so that none replaces it.
func (w *kubeconfigWatcher) stop() {
	w.mu.Lock()
	if w.stopped() {
		w.mu.Unlock()
		return
	}
	close(w.stopCh)
	_ = w.watcher.Close()
	w.mu.Unlock()
	<-w.stoppedCh
}
