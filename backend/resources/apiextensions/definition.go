package apiextensions

import (
	"slices"

	"github.com/luxury-yacht/app/backend/kind/observation"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

var DefinitionObservation = observation.Declare[Definition]()

// Definition is the part of a CustomResourceDefinition that API discovery and
// the dynamic custom-resource sources read. It is the retained fact of the
// CRD's ingest bundle; schemas and other spec detail are dropped at intake.
type Definition struct {
	Name          string
	UID           types.UID
	Group         string
	Scope         apiextensionsv1.ResourceScope
	Names         apiextensionsv1.CustomResourceDefinitionNames
	AcceptedNames apiextensionsv1.CustomResourceDefinitionNames
	Versions      []DefinitionVersion
	Metadata      *resourcemodel.ResourceTableMetadata
	// Established reports the Established condition: the API is being served.
	Established bool
	Terminating bool
}

// VersionSearchTerms keeps the legacy CRD table's version summary (including a
// storage version that is no longer served) searchable in API Resources.
func (d Definition) VersionSearchTerms() []string {
	versions := make([]VersionFacts, 0, len(d.Versions))
	terms := make([]string, 0, len(d.Versions)+1)
	for _, version := range d.Versions {
		terms = append(terms, version.Name)
		versions = append(versions, VersionFacts{Name: version.Name, Served: version.Served, Storage: version.Storage})
	}
	return append(terms, CustomResourceDefinitionVersionDetails(Facts{Versions: versions}))
}

// DefinitionVersion is one version a definition declares.
type DefinitionVersion struct {
	Name    string `json:"name"`
	Served  bool   `json:"served"`
	Storage bool   `json:"storage"`
}

// BuildDefinition reduces a CRD to its Definition.
func BuildDefinition(crd *apiextensionsv1.CustomResourceDefinition) Definition {
	definition := Definition{
		Name:          crd.Name,
		UID:           crd.UID,
		Group:         crd.Spec.Group,
		Scope:         crd.Spec.Scope,
		Names:         crd.Spec.Names,
		AcceptedNames: crd.Status.AcceptedNames,
		Versions:      make([]DefinitionVersion, 0, len(crd.Spec.Versions)),
		Established:   definitionConditionTrue(crd.Status.Conditions, apiextensionsv1.Established),
		Terminating:   definitionConditionTrue(crd.Status.Conditions, apiextensionsv1.Terminating),
	}
	for _, version := range crd.Spec.Versions {
		definition.Versions = append(definition.Versions, DefinitionVersion{Name: version.Name, Served: version.Served, Storage: version.Storage})
	}
	return definition
}

// DefinitionFromUnstructured projects a LIST result without converting each
// version's OpenAPI schema or other fields that do not affect discovery.
func DefinitionFromUnstructured(crd *unstructured.Unstructured) (Definition, error) {
	var fields struct {
		Spec struct {
			Group    string                                        `json:"group"`
			Scope    apiextensionsv1.ResourceScope                 `json:"scope"`
			Names    apiextensionsv1.CustomResourceDefinitionNames `json:"names"`
			Versions []DefinitionVersion                           `json:"versions"`
		} `json:"spec"`
		Status struct {
			AcceptedNames apiextensionsv1.CustomResourceDefinitionNames       `json:"acceptedNames"`
			Conditions    []apiextensionsv1.CustomResourceDefinitionCondition `json:"conditions"`
		} `json:"status"`
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(crd.Object, &fields); err != nil {
		return Definition{}, err
	}
	return Definition{
		Name:          crd.GetName(),
		UID:           crd.GetUID(),
		Group:         fields.Spec.Group,
		Scope:         fields.Spec.Scope,
		Names:         fields.Spec.Names,
		AcceptedNames: fields.Status.AcceptedNames,
		Versions:      fields.Spec.Versions,
		Established:   definitionConditionTrue(fields.Status.Conditions, apiextensionsv1.Established),
		Terminating:   definitionConditionTrue(fields.Status.Conditions, apiextensionsv1.Terminating),
	}, nil
}

func definitionConditionTrue(conditions []apiextensionsv1.CustomResourceDefinitionCondition, kind apiextensionsv1.CustomResourceDefinitionConditionType) bool {
	for _, condition := range conditions {
		if condition.Type == kind {
			return condition.Status == apiextensionsv1.ConditionTrue
		}
	}
	return false
}

// ChangesDiscovery reports whether two definitions differ in anything API
// discovery serves: identity, group, scope, names, served versions, or
// establishment or termination. Status reasons, schemas, and unserved versions do not.
func (d Definition) ChangesDiscovery(other Definition) bool {
	return d.UID != other.UID || d.Group != other.Group || d.Scope != other.Scope ||
		!namesEqual(d.Names, other.Names) || !namesEqual(d.AcceptedNames, other.AcceptedNames) ||
		!slices.Equal(d.ServedVersions(), other.ServedVersions()) ||
		d.Established != other.Established || d.Terminating != other.Terminating
}

// DiscoveryNames returns the names accepted by the API server, or the spec
// names until acceptance is reported.
func (d Definition) DiscoveryNames() apiextensionsv1.CustomResourceDefinitionNames {
	if d.AcceptedNames.Kind != "" {
		return d.AcceptedNames
	}
	return d.Names
}

// ServedVersions lists the served version names in sorted order.
func (d Definition) ServedVersions() []string {
	versions := make([]string, 0, len(d.Versions))
	for _, version := range d.Versions {
		if version.Served {
			versions = append(versions, version.Name)
		}
	}
	slices.Sort(versions)
	return versions
}

func namesEqual(a, b apiextensionsv1.CustomResourceDefinitionNames) bool {
	return a.Plural == b.Plural && a.Singular == b.Singular && a.Kind == b.Kind && a.ListKind == b.ListKind &&
		slices.Equal(a.ShortNames, b.ShortNames) && slices.Equal(a.Categories, b.Categories)
}
