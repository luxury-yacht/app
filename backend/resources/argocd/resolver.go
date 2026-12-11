package argocd

import (
	"net/url"
	"sync"

	"k8s.io/client-go/dynamic"
)

// Resolver enriches Argo CD objects for one cluster and one hydration or detail
// request. It reads Argo CD's own namespace (cluster registrations, settings) at
// most once per namespace and shares each answer, failures included, with the
// request's concurrent callers. Only names, servers and the web address survive
// those reads; credentials are never projected.
type Resolver struct {
	clusterID              string
	client                 dynamic.Interface
	serverNamesByNamespace perNamespace[map[string]string]
	webAddresses           perNamespace[*url.URL]
}

func NewResolver(clusterID string, client dynamic.Interface) *Resolver {
	return &Resolver{clusterID: clusterID, client: client}
}

// perNamespace holds one value per Argo CD namespace, loaded by its first caller.
type perNamespace[T any] struct {
	mu    sync.Mutex
	loads map[string]func() T
}

func (p *perNamespace[T]) get(namespace string, load func() T) T {
	p.mu.Lock()
	once, ok := p.loads[namespace]
	if !ok {
		if p.loads == nil {
			p.loads = make(map[string]func() T)
		}
		once = sync.OnceValue(load)
		p.loads[namespace] = once
	}
	p.mu.Unlock()
	return once()
}
