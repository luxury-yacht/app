package backend

import "sync"

type tableLayoutDirectory interface {
	TableRevision() uint64
	ResetTableLayouts() uint64
}

// UIStateStore owns persistence.json and its I/O lock.
type UIStateStore struct {
	mu          sync.Mutex
	layouts     tableLayoutDirectory
	notifyReset func(uint64)
}

func NewUIStateStore(layouts tableLayoutDirectory, notifyReset func(uint64)) *UIStateStore {
	return &UIStateStore{layouts: layouts, notifyReset: notifyReset}
}

func (s *UIStateStore) Reset() error {
	if s == nil {
		return nil
	}
	_, err := s.resetTableLayouts(func() (int, error) {
		return 0, removeResolvedFile(s.getPersistenceFilePath)
	})
	return err
}
