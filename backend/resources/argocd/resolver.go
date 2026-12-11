package argocd

import (
	"net/url"
	"sync"

	"k8s.io/client-go/dynamic"
)

// Resolver enriches Argo CD objects for one cluster and one hydration or detail
// request. It reads Argo CD's own namespace (cluster registrations, settings) at
// most once per namespace and shares each answer, failures included, with the
// request's concurrent callers. Only names, servers, the web address and the
// installation ID survive those reads; credentials are never projected.
type Resolver struct {
	clusterID              string
	client                 dynamic.Interface
	serverNamesByNamespace perNamespace[map[string]string]
	settingsByNamespace    perNamespace[*installationSettings]
}

// installationSettings is what the app reads from an Argo CD installation's
// settings ConfigMap.
type installationSettings struct {
	// webAddress is where Argo CD serves its UI (`url`), nil when unset or invalid.
	webAddress *url.URL
	// installationID tells this installation's objects from another's when
	// several manage one cluster (`installationID`, Argo CD util/settings).
	installationID string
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
