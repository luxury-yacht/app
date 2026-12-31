package resourcestream

import (
	"fmt"
	"strings"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/livequery"
)

// StreamSelector identifies a live observation. Snapshot-only parameters
// qualify a lease. Page queries instead follow their base selector.
type StreamSelector struct {
	ClusterID  string
	Domain     string
	Selector   refresh.ScopeSelector
	parameters string
}

// CanonicalScope is the subscription key: the selector's canonical tail, the
// same encoding every broadcaster rings.
func (s StreamSelector) CanonicalScope() string {
	if s.parameters != "" {
		return s.parameters
	}
	return s.Selector.String()
}

// ParseStreamSelector decodes the scope tail of a stream subscription against the domain's authored scope
// grammar. Only canonical encodings decode.
func ParseStreamSelector(clusterID, domainName, scope string) (StreamSelector, error) {
	clusterID = strings.TrimSpace(clusterID)
	if clusterID == "" {
		return StreamSelector{}, fmt.Errorf("cluster id is required")
	}
	policy, ok := domain.LookupPolicy(domainName)
	if !ok || policy.CachePolicy == domain.CachePolicyStreamOnly {
		return StreamSelector{}, fmt.Errorf("unsupported resource stream domain %q", domainName)
	}
	scope = strings.TrimSpace(scope)
	selector, query, err := domain.ParseDomainScopeTail(domainName, scope)
	if query != "" && !livequery.ObservesParameters(domainName) {
		return StreamSelector{}, fmt.Errorf("page queries follow their base selector")
	}
	if err != nil {
		return StreamSelector{}, err
	}
	if query == "" {
		scope = ""
	}
	return StreamSelector{ClusterID: clusterID, Domain: domainName, Selector: selector, parameters: scope}, nil
}
