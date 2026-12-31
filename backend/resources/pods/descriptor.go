package pods

import "github.com/luxury-yacht/app/backend/kind/kindspec"

// Descriptor(s) register pods's kind(s) in the single kind registry
// (kind/kindregistry.All): the canonical Identity plus the facets every
// subsystem reads. This is the one place pods hands itself to the app.

var Descriptor = kindspec.Descriptor{
	Identity:        Identity,
	ListDomain:      "pods",
	Display:         kindspec.Display{ShortName: "pod", SearchAliases: []string{"po"}},
	DetailCacheable: true,
	// The Pod reflector projects shared observations and registers
	// controller dependencies before the initial LIST.
	Collector:   &ObjectMapNode,
	Edges:       ObjectMapEdges,
	PortForward: &kindspec.PortForwardTarget{ResolvePod: ForwardPodName},
	Actions:     kindspec.ObjectActions{CopyFiles: true},
	Panel:       kindspec.ObjectPanel{Shell: kindspec.PanelShellExec, DebugContainer: true},
	Logs:        &LogsTarget,
	Metrics:     kindspec.MetricsPods,
}
