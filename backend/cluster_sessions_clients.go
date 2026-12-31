package backend

import (
	"context"

	"github.com/luxury-yacht/app/backend/capabilities"
	"github.com/luxury-yacht/app/backend/internal/config"
	"k8s.io/client-go/kubernetes"
)

// A client generation is the exact client set observed by the producer.
// Reconnects reuse auth managers, so equality of the manager only proves
// tab identity. It cannot authorize publication over a newer generation.
func (s *clusterSessions) replaceClient(id string, expected, next *clusterClients) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if expected == nil || next == nil || s.byID[id].clients != expected {
		return false
	}
	s.setClientLocked(id, next)
	return true
}

func (s *clusterSessions) installClient(ctx context.Context, id string, clients *clusterClients) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || id == "" || clients == nil || clusterOperationCancelled(ctx) || s.byID[id].clients != nil {
		return false
	}
	s.setClientLocked(id, clients)
	return true
}

func (s *clusterSessions) removeUnselected(desired map[string]kubeconfigSelection) []removedClusterClient {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed []removedClusterClient
	for id, session := range s.byID {
		if _, keep := desired[id]; keep || session.clients == nil {
			continue
		}
		removed = append(removed, removedClusterClient{clusterID: id, authManager: clusterClientAuthManager(session.clients)})
		s.setClientLocked(id, nil)
	}
	return removed
}

func (s *clusterSessions) client(id string) *clusterClients {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byID[id].clients
}

func (s *clusterSessions) clientIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.byID))
	for id, session := range s.byID {
		if session.clients != nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *clusterSessions) rulesFor(id string, client kubernetes.Interface) *capabilities.SSRRCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	if rules := session.rules; rules != nil && rules.client == client {
		return rules.cache
	}
	fetch := capabilities.NewSSRRFetchFunc(client, config.SSRRFetchTimeout)
	cache := capabilities.NewSSRRCache(id, config.PermissionCacheTTL, config.PermissionCacheStaleGracePeriod, fetch, nil)
	// A request in flight during reconnect can finish with its own rules.
	if session.clients != nil && session.clients.client == client {
		session.rules = &clusterRules{client: client, cache: cache}
		s.putLocked(id, session)
	}
	return cache
}

func (s *clusterSessions) clearRules() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, session := range s.byID {
		session.rules = nil
		s.putLocked(id, session)
	}
}
