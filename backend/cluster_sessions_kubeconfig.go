package backend

// Remember exactly what client construction read. Report a newly blocked
// action after releasing the directory, because the watcher may have missed it.
func (s *clusterSessions) recordKubeconfig(id string, reading *kubeconfigReading) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	reading.actionsWaited = session.actionsWait() != nil
	entries := reading.entries
	changed := false
	if reading.err != nil {
		session.latest = nil
		changed = session.clients != nil && session.actionEntries() != entries
		if changed {
			session.required = &entries
		}
	} else {
		session.latest, session.required = &entries, &entries
	}
	s.putLocked(id, session)
	return changed
}

func (s *clusterSessions) forgetKubeconfig(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	session.latest = nil
	s.putLocked(id, session)
}

func (s *clusterSessions) requireKubeconfig(id string, entries kubeconfigEntries) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	session.required = &entries
	s.putLocked(id, session)
}

func (s *clusterSessions) clientsForAction(id string) (*clusterClients, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	session := s.byID[id]
	return session.clients, session.actionsWait()
}

func (s clusterSession) actionEntries() kubeconfigEntries {
	if s.required == nil {
		return kubeconfigEntries{}
	}
	return *s.required
}

func (s clusterSession) actionsWait() error {
	entries := s.actionEntries()
	switch {
	case s.clients == nil || s.required == nil || entries == s.clients.kubeconfigEntries:
		return nil
	case entries == kubeconfigEntries{}:
		return errKubeconfigUnusable
	default:
		return errClusterReplaced
	}
}

func (s *clusterSessions) clientsAreOutdated(id string, clients *clusterClients) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	latest := s.byID[id].latest
	return latest == nil || *latest != clients.kubeconfigEntries
}

func (s *clusterSessions) compareKubeconfig(clusterID string, reading kubeconfigReading) kubeconfigChange {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[clusterID]
	waited := session.actionsWait() != nil
	var latest kubeconfigEntries
	if session.latest != nil {
		latest = *session.latest
	}
	edited := reading.err != nil || session.latest == nil || latest != reading.entries
	current := session.actionEntries()
	if !edited || reading.entries.target != current.target || reading.entries.opaque != current.opaque {
		session.required = &reading.entries
		s.putLocked(clusterID, session)
	}
	// Actions can wait for renewed credentials of the same account too.
	waiting := session.actionsWait() != nil
	waitsForOther := waiting && session.clients.kubeconfigEntries.target != reading.entries.target
	return kubeconfigChange{
		edited:         edited,
		replaced:       waitsForOther || latest.target != reading.entries.target,
		actionsResumed: waited && !waiting,
	}
}
