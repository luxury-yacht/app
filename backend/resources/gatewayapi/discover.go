package gatewayapi

import (
	"context"
	"errors"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"

	"github.com/luxury-yacht/app/backend/resources/common"
)

const (
	Group = "gateway.networking.k8s.io"
	// clientVersion is the API version every Gateway kind is read at. An older
	// install can serve a kind only at an earlier version; the app then handles it
	// like any other custom resource.
	clientVersion = "v1"
)

var supportedKinds = map[string]struct{}{
	"GatewayClass":     {},
	"Gateway":          {},
	"ListenerSet":      {},
	"HTTPRoute":        {},
	"GRPCRoute":        {},
	"TLSRoute":         {},
	"BackendTLSPolicy": {},
	"ReferenceGrant":   {},
}

// Presence is the Gateway API kinds a cluster serves at clientVersion.
type Presence struct {
	kinds map[string]struct{}
	// complete is set when discovery listed the Gateway API group in full, so a
	// kind missing from kinds is confirmed not served.
	complete bool
}

func EmptyPresence() *Presence {
	return &Presence{kinds: map[string]struct{}{}}
}

// Record adds a kind discovery lists at groupVersion, when it is one the app reads there.
func (p *Presence) Record(groupVersion, kind string) {
	if _, supported := supportedKinds[kind]; supported && strings.TrimSpace(groupVersion) == Group+"/"+clientVersion {
		p.kinds[kind] = struct{}{}
	}
}

// SameKinds reports whether other has exactly the kinds p has.
func (p *Presence) SameKinds(other interface{ Has(kind string) bool }) bool {
	for kind := range supportedKinds {
		if p.Has(kind) != other.Has(kind) {
			return false
		}
	}
	return true
}

func (p *Presence) AnyPresent() bool {
	return p != nil && len(p.kinds) > 0
}

func (p *Presence) Has(kind string) bool {
	if p == nil {
		return false
	}
	_, ok := p.kinds[strings.TrimSpace(kind)]
	return ok
}

// Absent reports whether discovery confirmed the cluster does not serve kind:
// the Gateway API group was discovered in full and did not list it.
func (p *Presence) Absent(kind string) bool {
	return p != nil && p.complete && !p.Has(kind)
}

// LostTrack reports whether now misses a kind that before has, without discovery
// having confirmed that the cluster stopped serving it.
func LostTrack(before, now common.GatewayAPIPresence) bool {
	if before == nil || now == nil {
		return before != nil && before.AnyPresent()
	}
	for kind := range supportedKinds {
		if before.Has(kind) && !now.Has(kind) && !now.Absent(kind) {
			return true
		}
	}
	return false
}

func DiscoverViaDiscovery(ctx context.Context, discoveryClient discovery.DiscoveryInterface) (*Presence, error) {
	if err := ctx.Err(); err != nil {
		return EmptyPresence(), err
	}
	if discoveryClient == nil {
		return EmptyPresence(), nil
	}

	_, resources, err := discovery.ToDiscoveryInterfaceWithContext(discoveryClient).ServerGroupsAndResourcesWithContext(ctx)
	presence := EmptyPresence()
	for _, list := range resources {
		recordGatewayAPIResources(presence, list)
	}
	presence.complete = gatewayGroupDiscovered(err)
	return presence, err
}

// gatewayGroupDiscovered reports whether a discovery that returned err still
// listed the Gateway API group in full: no error, or a per-group failure that
// does not name the group. Any other error leaves the group unknown.
func gatewayGroupDiscovered(err error) bool {
	if err == nil {
		return true
	}
	var failed *discovery.ErrGroupDiscoveryFailed
	if !errors.As(err, &failed) {
		return false
	}
	for groupVersion := range failed.Groups {
		if groupVersion.Group == Group {
			return false
		}
	}
	return true
}

func recordGatewayAPIResources(presence *Presence, list *metav1.APIResourceList) {
	if list == nil {
		return
	}
	for _, resource := range list.APIResources {
		if !strings.Contains(resource.Name, "/") {
			presence.Record(list.GroupVersion, resource.Kind)
		}
	}
}
