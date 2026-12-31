package backend

import (
	"sync"
	"sync/atomic"

	"github.com/luxury-yacht/app/backend/refresh/system"
	"k8s.io/utils/clock"
)

// clusterSession holds the current runtime of a single cluster. A tab can be
// disconnected (config only), connecting, live or cooling. Retiring a tab
// releases its connection state immediately. A routed generation can remain
// until its consumers have drained.
type clusterSession struct {
	clients *clusterClients
	// latest records what the last client build read. required records what
	// an action must use, even if the latest read or build failed.
	latest, required *kubeconfigEntries
	transport        transportFailureState
	rules            *clusterRules
	refresh          *system.Subsystem
	catalog          *objectCatalogEntry
	lifecycle        *clusterLifecycleEntry
	work             *clusterOperationSlot
	apiUsage         *clusterAPIUsage
	workspace        clusterWorkspaceRuntime
}

// clusterSessions owns the published references. Never wait for a cluster or
// stop a service under mu. A displaced generation is drained by the caller.
type clusterSessions struct {
	workspaceRevision atomic.Uint64
	clock             clock.WithTickerAndDelayedExecution
	mu                sync.RWMutex
	byID              map[string]clusterSession
	closed            bool
	qps, burst        int
}

func (s *clusterSessions) putLocked(id string, session clusterSession) {
	if s.closed || session == (clusterSession{}) {
		delete(s.byID, id)
		return
	}
	if s.byID == nil {
		s.byID = make(map[string]clusterSession)
	}
	s.byID[id] = session
}

func (s *clusterSessions) timeSource() clock.WithTickerAndDelayedExecution {
	if s != nil && s.clock != nil {
		return s.clock
	}
	return clock.RealClock{}
}

func (s *clusterSessions) currentCatalog(id string) *objectCatalogEntry {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byID[id].catalog
}

func (s *clusterSessions) currentRefresh(id string) *system.Subsystem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byID[id].refresh
}

func (s *clusterSessions) refreshSnapshot() map[string]*system.Subsystem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.refreshLocked()
}

func (s *clusterSessions) setClientLocked(id string, clients *clusterClients) {
	session := s.byID[id]
	if session.clients != clients {
		if prior := session.clients; prior != nil && prior.authTransport != nil {
			prior.authTransport.Retire()
		}
		session.rules = nil
		// Failures belong to the issuing client. The cooldown of a rebuild
		// that actually ran belongs to the open tab, including its replacement.
		transport := transportFailureState{}
		if clients != nil && session.clients != nil {
			transport.lastRebuild = session.transport.lastRebuild
		}
		session.transport = transport
	}
	session.clients = clients
	s.workspaceRevision.Add(1)
	s.putLocked(id, session)
}

// Diagnostics and action gates can exist before a client is installed.
// Retire all of them together, leaving a draining generation and any
// cancelled work in place until their respective owners release them.
func (s *clusterSessions) retireConnection(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	if session.workspace != (clusterWorkspaceRuntime{}) || session.lifecycle != nil {
		s.workspaceRevision.Add(1)
	}
	session.lifecycle.stopTimer()
	session.lifecycle = nil
	session.latest, session.required = nil, nil
	session.rules, session.transport, session.apiUsage = nil, transportFailureState{}, nil
	session.workspace = clusterWorkspaceRuntime{}
	s.putLocked(id, session)
}

func (s *clusterSessions) clients() map[string]*clusterClients {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clients := make(map[string]*clusterClients, len(s.byID))
	for id, session := range s.byID {
		if session.clients != nil {
			clients[id] = session.clients
		}
	}
	return clients
}

func (s *clusterSessions) replaceRefresh(id string, next *system.Subsystem) *system.Subsystem {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	previous := session.refresh
	session.refresh = next
	s.putLocked(id, session)
	return previous
}

func (s *clusterSessions) refreshLocked() map[string]*system.Subsystem {
	active := make(map[string]*system.Subsystem, len(s.byID))
	for id, session := range s.byID {
		if session.refresh != nil {
			active[id] = session.refresh
		}
	}
	return active
}

func (s *clusterSessions) replaceAllRefresh(next map[string]*system.Subsystem) map[string]*system.Subsystem {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.refreshLocked()
	for id := range previous {
		session := s.byID[id]
		session.refresh = nil
		s.putLocked(id, session)
	}
	for id, subsystem := range next {
		session := s.byID[id]
		session.refresh = subsystem
		s.putLocked(id, session)
	}
	return previous
}

// replaceCatalog only lets a retiring generation remove the catalog it owns.
func (s *clusterSessions) replaceCatalog(id string, owner *system.Subsystem, next *objectCatalogEntry) *objectCatalogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	previous := session.catalog
	if owner != nil && (previous == nil || previous.owner != owner) {
		return nil
	}
	session.catalog = next
	s.putLocked(id, session)
	return previous
}

func (s *clusterSessions) catalogs(detach bool) []*objectCatalogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := make([]*objectCatalogEntry, 0, len(s.byID))
	for id, session := range s.byID {
		if session.catalog == nil {
			continue
		}
		entries = append(entries, session.catalog)
		if detach {
			session.catalog = nil
			s.putLocked(id, session)
		}
	}
	return entries
}

// close seals the directory before cancelling timers and remaining work. A
// late completion from a login helper cannot recreate a retired session.
func (s *clusterSessions) close() {
	s.mu.Lock()
	s.closed = true
	s.workspaceRevision.Add(1)
	retired := s.byID
	s.byID = nil
	s.mu.Unlock()
	for _, session := range retired {
		if entry := session.lifecycle; entry != nil && entry.slowTimer != nil {
			entry.slowTimer.Stop()
		}
		if slot := session.work; slot != nil {
			for _, op := range slot.cancels {
				op.cancel()
			}
		}
	}
}
