package system

import (
	"strings"
	"sync"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/gatewayapi"
)

// gatewayKinds compares the Gateway API kinds a generation was built to watch with
// the ones the cluster serves now. Reflectors, clients, and views are chosen once
// per generation, so a difference is answered by replacing the generation.
type gatewayKinds struct {
	built common.GatewayAPIPresence
	// changes signals that the cluster's kinds changed after this generation first saw them.
	changes chan struct{}

	mu     sync.Mutex
	served *gatewayapi.Presence
}

func newGatewayKinds(built common.GatewayAPIPresence) *gatewayKinds {
	if built == nil {
		built = gatewayapi.EmptyPresence()
	}
	return &gatewayKinds{built: built, changes: make(chan struct{}, 1)}
}

// ObserveAPIResources records the Gateway API kinds the catalog last discovered.
func (s *Subsystem) ObserveAPIResources(inventory objectcatalog.APIResourceInventory) {
	if s == nil || s.gatewayKinds == nil {
		return
	}
	if served, known := gatewayKindsServed(inventory); known {
		s.gatewayKinds.observe(served)
	}
}

// gatewayKindsServed reports known only when discovery read the Gateway API group.
func gatewayKindsServed(inventory objectcatalog.APIResourceInventory) (served *gatewayapi.Presence, known bool) {
	if !inventory.Ready || inventory.DiscoveryFailure != nil {
		return nil, false
	}
	for _, failed := range inventory.FailedGroupVersions {
		if strings.HasPrefix(failed, gatewayapi.Group+"/") {
			return nil, false
		}
	}
	served = gatewayapi.EmptyPresence()
	for _, resource := range inventory.Resources {
		for _, version := range resource.Versions {
			served.Record(resource.Group+"/"+version, resource.Kind)
		}
	}
	return served, true
}

// observe signals only a change this generation sees happen. One that starts out
// of date is caught by outdated at the periodic check, so API servers that disagree
// about their kinds cannot make replacements follow each other back to back.
func (g *gatewayKinds) observe(served *gatewayapi.Presence) {
	g.mu.Lock()
	previous := g.served
	g.served = served
	g.mu.Unlock()
	if previous == nil || served.SameKinds(previous) {
		return
	}
	select {
	case g.changes <- struct{}{}:
	default:
	}
}

func (g *gatewayKinds) outdated() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.served != nil && !g.served.SameKinds(g.built)
}
