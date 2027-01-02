package panelwindow

import (
	"fmt"
	"strings"
)

const GroupSchemaVersion = 1

type TabKind string

const (
	TabKindObject      TabKind = "object"
	TabKindIdentity    TabKind = "identity"
	TabKindAPIResource TabKind = "api-resource"
)

// APIResourceReference identifies a kind the cluster serves, not an API object.
// Cluster, group (empty for the core group) and plural resource are its
// identity, the same fields its panel ID encodes. Kind is the label shown
// until the panel has read the kind's details. It carries no version: the
// panel reads the kind at whichever version the cluster currently prefers.
type APIResourceReference struct {
	ClusterID string `json:"clusterId"`
	Group     string `json:"group"`
	Kind      string `json:"kind"`
	Resource  string `json:"resource"`
}

// IdentityReference identifies an observed RBAC subject, not an API object.
type IdentityReference struct {
	ClusterID string `json:"clusterId"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}

// ObjectReference is the complete object identity allowed across a native
// panel-window boundary. Group and namespace are present but may be empty for
// core API groups and cluster-scoped objects.
type ObjectReference struct {
	ClusterID string `json:"clusterId"`
	Group     string `json:"group"`
	Version   string `json:"version"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

func ValidateObjectReference(ref ObjectReference) error {
	if strings.TrimSpace(ref.ClusterID) == "" ||
		strings.TrimSpace(ref.Version) == "" ||
		strings.TrimSpace(ref.Kind) == "" ||
		strings.TrimSpace(ref.Name) == "" {
		return fmt.Errorf("incomplete object identity")
	}
	return nil
}

type TabSnapshot struct {
	Kind           TabKind              `json:"kind"`
	PanelID        string               `json:"panelId"`
	ObjectRef      ObjectReference      `json:"objectRef,omitempty,omitzero"`
	IdentityRef    IdentityReference    `json:"identityRef,omitempty,omitzero"`
	APIResourceRef APIResourceReference `json:"apiResourceRef,omitempty,omitzero"`
	ActiveView     string               `json:"activeView"`
}

func (tab TabSnapshot) ClusterID() string {
	switch tab.Kind {
	case TabKindIdentity:
		return tab.IdentityRef.ClusterID
	case TabKindAPIResource:
		return tab.APIResourceRef.ClusterID
	default:
		return tab.ObjectRef.ClusterID
	}
}

type panelIdentity struct {
	kind        TabKind
	object      ObjectReference
	subject     IdentityReference
	apiResource APIResourceReference
}

func (tab TabSnapshot) identity() panelIdentity {
	// A kind panel's Kind is a label, not identity.
	apiResource := tab.APIResourceRef
	apiResource.Kind = ""
	return panelIdentity{tab.Kind, tab.ObjectRef, tab.IdentityRef, apiResource}
}

// SameIdentity reports whether two tabs show the same panel and target,
// regardless of the view either one currently shows.
func (tab TabSnapshot) SameIdentity(other TabSnapshot) bool {
	return tab.PanelID == other.PanelID && tab.identity() == other.identity()
}

func validateTabReference(tab TabSnapshot) error {
	switch tab.Kind {
	case TabKindObject:
		if tab.IdentityRef != (IdentityReference{}) || tab.APIResourceRef != (APIResourceReference{}) {
			return fmt.Errorf("object panel contains a subject or kind reference")
		}
		return ValidateObjectReference(tab.ObjectRef)
	case TabKindIdentity:
		ref := tab.IdentityRef
		if tab.ObjectRef != (ObjectReference{}) || tab.APIResourceRef != (APIResourceReference{}) || strings.TrimSpace(ref.ClusterID) == "" || ref.Name == "" || (ref.Kind != "User" && ref.Kind != "Group") || tab.ActiveView != "details" {
			return fmt.Errorf("invalid identity panel reference or view")
		}
		return nil
	case TabKindAPIResource:
		return validateAPIResourceTab(tab)
	default:
		return fmt.Errorf("unsupported panel kind %q", tab.Kind)
	}
}

// validateAPIResourceTab accepts a kind panel: a complete kind identity (the
// core group is empty), no object or subject, showing one of its two views.
func validateAPIResourceTab(tab TabSnapshot) error {
	if tab.ObjectRef != (ObjectReference{}) || tab.IdentityRef != (IdentityReference{}) {
		return fmt.Errorf("kind panel contains an object or subject reference")
	}
	ref := tab.APIResourceRef
	if strings.TrimSpace(ref.ClusterID) == "" ||
		strings.TrimSpace(ref.Kind) == "" ||
		strings.TrimSpace(ref.Resource) == "" {
		return fmt.Errorf("incomplete kind identity")
	}
	if tab.ActiveView != "details" && tab.ActiveView != "explain" {
		return fmt.Errorf("unsupported kind panel view %q", tab.ActiveView)
	}
	return nil
}

type WindowBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type WindowPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type GroupSnapshot struct {
	SchemaVersion         int           `json:"schemaVersion"`
	TransferID            string        `json:"transferId"`
	SourceWindowName      string        `json:"sourceWindowName"`
	ClusterID             string        `json:"clusterId"`
	GroupID               string        `json:"groupId"`
	Tabs                  []TabSnapshot `json:"tabs"`
	ActivePanelID         string        `json:"activePanelId"`
	InitialBounds         *WindowBounds `json:"initialBounds,omitempty"`
	InitialPositionAnchor *WindowPoint  `json:"initialPositionAnchor,omitempty"`
	UseInitialPosition    bool          `json:"useInitialPosition,omitempty"`
}

func validateGroupSnapshotHeader(snapshot GroupSnapshot) error {
	if snapshot.SchemaVersion != GroupSchemaVersion {
		return fmt.Errorf("unsupported panel group schema version %d", snapshot.SchemaVersion)
	}
	if strings.TrimSpace(snapshot.TransferID) == "" ||
		strings.TrimSpace(snapshot.SourceWindowName) == "" ||
		strings.TrimSpace(snapshot.ClusterID) == "" ||
		strings.TrimSpace(snapshot.GroupID) == "" {
		return fmt.Errorf("panel group requires transfer, source, cluster, and group identity")
	}
	if len(snapshot.Tabs) == 0 {
		return fmt.Errorf("panel group requires at least one tab")
	}
	if snapshot.InitialBounds != nil &&
		(snapshot.InitialBounds.Width <= 0 || snapshot.InitialBounds.Height <= 0) {
		return fmt.Errorf("panel initial bounds require positive width and height")
	}
	if snapshot.InitialPositionAnchor != nil &&
		(snapshot.InitialBounds == nil || !snapshot.UseInitialPosition) {
		return fmt.Errorf("panel initial position anchor requires transferred initial bounds")
	}
	return nil
}

func validateGroupTab(
	index int,
	tab TabSnapshot,
	clusterID string,
	panelIDs map[string]struct{},
) error {
	if strings.TrimSpace(tab.PanelID) == "" || strings.TrimSpace(tab.ActiveView) == "" {
		return fmt.Errorf("panel tab %d requires panel identity and active view", index)
	}
	if _, exists := panelIDs[tab.PanelID]; exists {
		return fmt.Errorf("panel group contains duplicate panel id %q", tab.PanelID)
	}
	panelIDs[tab.PanelID] = struct{}{}
	if err := validateTabReference(tab); err != nil {
		return fmt.Errorf("panel tab %q: %w", tab.PanelID, err)
	}
	if tab.ClusterID() != clusterID {
		return fmt.Errorf(
			"panel tab %q belongs to cluster %q, not group cluster %q",
			tab.PanelID,
			tab.ClusterID(),
			clusterID,
		)
	}
	return nil
}

func validateGroupTabs(snapshot GroupSnapshot) error {
	panelIDs := make(map[string]struct{}, len(snapshot.Tabs))
	activeFound := false
	for index, tab := range snapshot.Tabs {
		if err := validateGroupTab(index, tab, snapshot.ClusterID, panelIDs); err != nil {
			return err
		}
		if tab.PanelID == snapshot.ActivePanelID {
			activeFound = true
		}
	}
	if !activeFound {
		return fmt.Errorf("active panel %q is not present in the group", snapshot.ActivePanelID)
	}
	return nil
}

func ValidateGroupSnapshot(snapshot GroupSnapshot) error {
	if err := validateGroupSnapshotHeader(snapshot); err != nil {
		return err
	}
	return validateGroupTabs(snapshot)
}

type WindowState string

const (
	WindowStateMissing WindowState = "missing"
	WindowStateOpening WindowState = "opening"
	WindowStateLive    WindowState = "live"
	WindowStateDocking WindowState = "docking"
)

type WindowDescriptor struct {
	TableRevision uint64      `json:"tableRevision,omitempty"`
	WindowName    string      `json:"windowName"`
	ClusterID     string      `json:"clusterId"`
	GroupID       string      `json:"groupId"`
	State         WindowState `json:"state"`
	// TransferID names the window's pending open or dock; empty while live.
	TransferID string `json:"transferId"`
	// Group is the directory's placement for the window: the tabs it holds, or
	// while it opens, the tabs moving into it.
	Group WorkspaceGroup `json:"group"`
}

const NativeDescriptorSchemaVersion = 1

type NativeRole string

const (
	NativeRoleWorkspace NativeRole = "workspace"
	NativeRolePanel     NativeRole = "panel"
)

type WorkspaceDescriptor struct {
	NamedRestore bool               `json:"namedRestore,omitempty"`
	State        *WorkspaceRevision `json:"state,omitempty"`
	WindowName   string             `json:"windowName"`
}

type NativeDescriptor struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Role          NativeRole           `json:"role"`
	Workspace     *WorkspaceDescriptor `json:"workspace,omitempty"`
	Panel         *WindowDescriptor    `json:"panel,omitempty"`
}

const (
	WindowOpenedEventName                      = "panel-window:opened"
	WindowFocusRequestedEventName              = "panel-window:focus-requested"
	WindowCloseRequestedEventName              = "panel-window:close-requested"
	WindowClosedEventName                      = "panel-window:closed"
	WorkspaceCloseRequestedEventName           = "workspace-window:close-requested"
	TabCloseAuthorizedEventName                = "panel-window:tab-close-authorized"
	ApplicationQuitPreflightRequestedEventName = "panel-window:application-quit-preflight-requested"
	ApplicationQuitPreflightSettledEventName   = "panel-window:application-quit-preflight-settled"
)

type WindowOpenedEvent struct {
	WindowName       string        `json:"windowName"`
	TransferID       string        `json:"transferId"`
	SourceWindowName string        `json:"sourceWindowName"`
	ClusterID        string        `json:"clusterId"`
	GroupID          string        `json:"groupId"`
	Tabs             []TabSnapshot `json:"tabs"`
}

type WindowFocusRequestedEvent struct {
	ClusterID   string            `json:"clusterId"`
	PanelID     string            `json:"panelId"`
	ViewRequest *PanelViewRequest `json:"viewRequest,omitempty"`
}

type WindowCloseRequestedEvent struct {
	WindowName string `json:"windowName"`
	Reason     string `json:"reason"`
}

type WindowClosedEvent struct {
	WindowName string `json:"windowName"`
	ClusterID  string `json:"clusterId"`
	GroupID    string `json:"groupId"`
}

type WorkspaceCloseRequestedEvent struct {
	WindowName string `json:"windowName"`
}

type TabCloseAuthorizedEvent struct {
	PanelID string `json:"panelId"`
}

type ApplicationQuitPreflightRequestedEvent struct {
	SwitchingWorkspace bool   `json:"switchingWorkspace,omitempty"`
	TransactionID      string `json:"transactionId"`
	WindowName         string `json:"windowName"`
}

const WindowTransferFailedEventName = "panel-window:transfer-failed"

type WindowTransferFailedEvent struct {
	WindowName string `json:"windowName"`
	TransferID string `json:"transferId"`
	ClusterID  string `json:"clusterId"`
}
