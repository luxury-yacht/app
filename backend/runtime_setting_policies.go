package backend

import (
	"sync"
	"sync/atomic"

	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
)

// ContainerLogsSelectionPolicy holds the most containers that one Logs tab reads.
type ContainerLogsSelectionPolicy struct {
	mu      sync.Mutex
	limit   int
	changed chan struct{}
}

func NewContainerLogsSelectionPolicy(limit int) *ContainerLogsSelectionPolicy {
	p := &ContainerLogsSelectionPolicy{}
	p.SetContainerLogsPerScopeLimit(limit)
	return p
}

func (p *ContainerLogsSelectionPolicy) SetContainerLogsPerScopeLimit(limit int) {
	if p == nil {
		return
	}
	limit = repairIntPreference(preferenceschema.KeyObjPanelLogsTargetPerScopeLimit, limit)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.limit == limit {
		return
	}
	p.limit = limit
	if p.changed != nil {
		close(p.changed)
		p.changed = nil
	}
}

func (p *ContainerLogsSelectionPolicy) Limit() int {
	if p == nil {
		return preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.limit <= 0 {
		return preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit
	}
	return p.limit
}

// Changed is closed when the limit next changes, which tells the open Logs tabs.
func (p *ContainerLogsSelectionPolicy) Changed() <-chan struct{} {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.changed == nil {
		p.changed = make(chan struct{})
	}
	return p.changed
}

type PermissionFetchPolicy struct {
	concurrency atomic.Int64
}

func NewPermissionFetchPolicy(concurrency int) *PermissionFetchPolicy {
	p := &PermissionFetchPolicy{}
	p.SetPermissionFetchConcurrency(concurrency)
	return p
}

func (p *PermissionFetchPolicy) SetPermissionFetchConcurrency(concurrency int) {
	if p == nil {
		return
	}
	p.concurrency.Store(int64(repairIntPreference(preferenceschema.KeyPermissionSSRRFetchConcurrency, concurrency)))
}

func (p *PermissionFetchPolicy) Concurrency() int {
	if p == nil || p.concurrency.Load() <= 0 {
		return preferenceschema.DefaultPermissionSSRRFetchConcurrency
	}
	return int(p.concurrency.Load())
}
