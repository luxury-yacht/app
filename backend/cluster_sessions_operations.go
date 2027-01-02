package backend

import "context"

func (s *clusterSessions) acquireOperation(
	parent context.Context,
	clusterID string,
	admission clusterOperationAdmission,
) (*clusterOperationSlot, uint64, context.Context, context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Work that is cancelled already must not end the work that replaced it.
	if s.closed || parent.Err() != nil {
		return nil, 0, nil, nil
	}
	slot := s.byID[clusterID].work
	if slot == nil {
		slot = &clusterOperationSlot{running: make(chan struct{}, 1), cancels: make(map[uint64]clusterOperationCancellation)}
		session := s.byID[clusterID]
		session.work = slot
		s.putLocked(clusterID, session)
	}

	if len(slot.cancels) > 0 && admission == clusterOperationSkipBusy {
		return nil, 0, nil, nil
	}
	if admission == clusterOperationSupersede {
		slot.supersede()
	}

	slot.token++
	token := slot.token
	opCtx, cancel := context.WithCancel(parent)
	slot.cancels[token] = clusterOperationCancellation{cancel: cancel, admission: admission}
	return slot, token, opCtx, cancel
}

// cancelOperations cancels everything that runs or waits for the cluster, queued work too.
func (s *clusterSessions) cancelOperations(clusterID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slot := s.byID[clusterID].work; slot != nil {
		for _, operation := range slot.cancels {
			operation.cancel()
		}
	}
}

func (s *clusterSessions) releaseOperation(
	clusterID string,
	slot *clusterOperationSlot,
	token uint64,
	cancel context.CancelFunc,
) {
	cancel()

	s.mu.Lock()
	defer s.mu.Unlock()

	session := s.byID[clusterID]
	if session.work != slot {
		return
	}
	delete(slot.cancels, token)
	if len(slot.cancels) == 0 {
		session.work = nil
		s.putLocked(clusterID, session)
	}
}

func (slot *clusterOperationSlot) supersede() {
	for _, operation := range slot.cancels {
		if operation.admission != clusterOperationQueue {
			operation.cancel()
		}
	}
}
