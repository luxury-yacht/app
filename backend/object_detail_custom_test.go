package backend

import (
	"testing"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
)

// catalogLookup answers every lookup with one result.
type catalogLookup objectcatalog.ObjectLookup

func (l catalogLookup) LookupObject(string, string, string, string) objectcatalog.ObjectLookup {
	return objectcatalog.ObjectLookup(l)
}

// A managed resource opens only an object the catalog's current publication
// holds: a row it keeps from before a partial discovery failure may name an
// object that has since been deleted.
func TestCatalogObjectFinderOpensOnlyConfirmedObjects(t *testing.T) {
	ref := resourcemodel.ResourceRef{ClusterID: "a", Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "store", Name: "web", UID: "web-uid"}
	for _, test := range []struct {
		name   string
		lookup objectcatalog.ObjectLookup
		found  bool
	}{
		{"listed by the current publication", objectcatalog.ObjectLookup{Summary: objectcatalog.Summary{Ref: ref}, Found: true, Confirmed: true}, true},
		{"kept from an earlier publication", objectcatalog.ObjectLookup{Summary: objectcatalog.Summary{Ref: ref}, Found: true}, false},
		{"not held", objectcatalog.ObjectLookup{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, found := catalogObjectFinder(catalogLookup(test.lookup))("apps", "Deployment", "store", "web")

			require.Equal(t, test.found, found)
			if found {
				require.Equal(t, ref, got)
			}
		})
	}
}
