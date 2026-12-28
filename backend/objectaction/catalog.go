// Package objectaction owns the action catalog shared by backend dispatch and
// the generated frontend action contract.
package objectaction

type ID string
type BackendAction = string
type PayloadField string

const (
	ViewDetails              ID            = "view-details"
	ViewMap                  ID            = "view-map"
	ViewLogs                 ID            = "view-logs"
	ViewEvents               ID            = "view-events"
	ViewShell                ID            = "view-shell"
	GoToTable                ID            = "go-to-table"
	GoToNamespace            ID            = "go-to-namespace"
	Diff                     ID            = "diff"
	ViewInvolved             ID            = "view-involved-object"
	EditYAML                 ID            = "edit-yaml"
	TriggerNow               ID            = "trigger-now"
	Suspend                  ID            = "suspend"
	Resume                   ID            = "resume"
	Restart                  ID            = "restart"
	Rollback                 ID            = "rollback"
	Scale                    ID            = "scale"
	ScaleToZero              ID            = "scale-to-zero"
	ResumeFromZero           ID            = "resume-from-zero"
	PortForward              ID            = "port-forward"
	CopyFiles                ID            = "copy-files"
	Cordon                   ID            = "cordon"
	Uncordon                 ID            = "uncordon"
	Drain                    ID            = "drain"
	Delete                   ID            = "delete"
	RemoveFinalizer          ID            = "remove-finalizer"
	RemoveNamespaceFinalizer ID            = "remove-namespace-finalizer"
	FamilyAction             ID            = "family-action"
	BackendDelete            BackendAction = "delete"
	BackendRemoveFinalizer   BackendAction = "removeFinalizer"
	BackendForceDelete       BackendAction = "forceDelete"
	BackendRestart           BackendAction = "restart"
	BackendScale             BackendAction = "scale"
	BackendTrigger           BackendAction = "trigger"
	BackendSuspend           BackendAction = "suspend"
	BackendCordon            BackendAction = "cordon"
	BackendUncordon          BackendAction = "uncordon"
	BackendDrain             BackendAction = "drain"
	BackendStartDrain        BackendAction = "startDrain"
	BackendPortForward       BackendAction = "startPortForward"
	BackendDebugContainer    BackendAction = "createDebugContainer"
	BackendRollback          BackendAction = "rollback"
	BackendFamilyAction      BackendAction = "familyAction"

	scaleFrontendPermission = "target workload scale update"
	scaleBackendPermission  = "resourcePermissionCheck(target-workload-scale, update)"
	scaleDeniedReason       = "scale permission state"
	nodePatchPermissionID   = "node-patch"
)

type PermissionTemplate struct {
	ID           string
	Slot         string
	Verb         string
	Group        *string
	Version      string
	ResourceKind string
	Subresource  string
	Namespace    bool
	Name         bool
}

type Definition struct {
	Key                string
	ID                 ID
	Label              string
	BackendAction      BackendAction
	PayloadFields      []PayloadField
	Permission         *PermissionTemplate
	FrontendPermission string
	BackendPermission  string
	DeniedReason       string
}

type BackendActionDefinition struct {
	Key    string
	Action BackendAction
	// BindsUID says the action ties its writes to target.UID, for every target it
	// accepts except a Helm release, which Helm stores and no action can bind. The
	// frontend sends a UID only for these; the backend refuses one for the rest.
	BindsUID bool
}

func stringPointer(value string) *string { return &value }

func sourcePermission(id, slot, verb string) *PermissionTemplate {
	return &PermissionTemplate{ID: id, Slot: slot, Verb: verb, Namespace: true, Name: true}
}

type fixedPermissionTarget struct {
	group       string
	version     string
	kind        string
	subresource string
	namespace   bool
	name        bool
}

func fixedPermission(id, slot, verb string, target fixedPermissionTarget) *PermissionTemplate {
	return &PermissionTemplate{
		ID: id, Slot: slot, Verb: verb, Group: stringPointer(target.group), Version: target.version,
		ResourceKind: target.kind, Subresource: target.subresource, Namespace: target.namespace, Name: target.name,
	}
}

var Definitions = []Definition{
	{Key: "viewDetails", ID: ViewDetails, Label: "Open Details"},
	{Key: "viewMap", ID: ViewMap, Label: "Open Map"},
	// Open Logs and Open Events open the object panel on that tab, so they have no
	// backend action. Container logs are read from pods: get on pods/log, the
	// pod's own or any in the namespace for the pods an object owns, gates the
	// item as it does the panel's Logs tab.
	{Key: "viewLogs", ID: ViewLogs, Label: "Open Logs", Permission: fixedPermission("view-logs", "viewLogs", "get", fixedPermissionTarget{group: "", version: "v1", kind: "Pod", subresource: "log", namespace: true, name: true})},
	{Key: "viewEvents", ID: ViewEvents, Label: "Open Events"},
	// Open Shell opens a pod's Shell tab without starting a session, so it has no
	// backend action; PodExecPermissions gate it, as they do the Shell tab.
	{Key: "viewShell", ID: ViewShell, Label: "Open Shell"},
	{Key: "goToTable", ID: GoToTable, Label: "Go to Table View"},
	{Key: "goToNamespace", ID: GoToNamespace, Label: "Go to Namespace"},
	{Key: "diff", ID: Diff, Label: "Diff"},
	{Key: "viewInvolvedObject", ID: ViewInvolved, Label: "View Object"},
	// Edit YAML opens the object panel's YAML tab in edit mode, so it has no
	// backend action; patch on the object, which the YAML save checks, gates it.
	{Key: "editYaml", ID: EditYAML, Label: "Edit YAML", Permission: sourcePermission("edit-yaml", "editYaml", "patch")},
	{Key: "triggerNow", ID: TriggerNow, Label: "Trigger Now", BackendAction: BackendTrigger, Permission: fixedPermission("trigger", "trigger", "create", fixedPermissionTarget{group: "batch", version: "v1", kind: "Job", subresource: "", namespace: true, name: false}), FrontendPermission: "batch/v1 Job create", BackendPermission: "resourcePermissionCheck(job, create)", DeniedReason: "trigger permission state"},
	{Key: "suspend", ID: Suspend, Label: "Suspend", BackendAction: BackendSuspend, PayloadFields: []PayloadField{"suspend"}, Permission: fixedPermission("suspend", "suspend", "patch", fixedPermissionTarget{group: "batch", version: "v1", kind: "CronJob", subresource: "", namespace: true, name: true}), FrontendPermission: "batch/v1 CronJob patch", BackendPermission: "resourcePermissionCheck(cronjob, patch)", DeniedReason: "suspend permission state"},
	{Key: "resume", ID: Resume, Label: "Resume", BackendAction: BackendSuspend, PayloadFields: []PayloadField{"suspend"}, Permission: fixedPermission("suspend", "suspend", "patch", fixedPermissionTarget{group: "batch", version: "v1", kind: "CronJob", subresource: "", namespace: true, name: true}), FrontendPermission: "batch/v1 CronJob patch", BackendPermission: "resourcePermissionCheck(cronjob, patch)", DeniedReason: "suspend permission state"},
	{Key: "restart", ID: Restart, Label: "Restart", BackendAction: BackendRestart, Permission: sourcePermission("restart", "restart", "patch"), FrontendPermission: "target workload patch", BackendPermission: "resourcePermissionCheck(target-workload, patch)", DeniedReason: "restart permission state"},
	{Key: "rollback", ID: Rollback, Label: "Rollback", BackendAction: BackendRollback, PayloadFields: []PayloadField{"revision"}, Permission: sourcePermission("rollback", "rollback", "update"), FrontendPermission: "target workload update", BackendPermission: "resourcePermissionCheck(target-workload, update)", DeniedReason: "rollback permission state"},
	{Key: "scale", ID: Scale, Label: "Scale", BackendAction: BackendScale, PayloadFields: []PayloadField{"replicas"}, Permission: &PermissionTemplate{ID: "scale", Slot: "scale", Verb: "update", Subresource: "scale", Namespace: true, Name: true}, FrontendPermission: scaleFrontendPermission, BackendPermission: scaleBackendPermission, DeniedReason: scaleDeniedReason},
	{Key: "scaleToZero", ID: ScaleToZero, Label: "Scale to 0", BackendAction: BackendScale, PayloadFields: []PayloadField{"replicas"}, Permission: &PermissionTemplate{ID: "scale", Slot: "scale", Verb: "update", Subresource: "scale", Namespace: true, Name: true}, FrontendPermission: scaleFrontendPermission, BackendPermission: scaleBackendPermission, DeniedReason: scaleDeniedReason},
	{Key: "resumeFromZero", ID: ResumeFromZero, Label: "Resume from 0", BackendAction: BackendScale, PayloadFields: []PayloadField{"replicas"}, Permission: &PermissionTemplate{ID: "scale", Slot: "scale", Verb: "update", Subresource: "scale", Namespace: true, Name: true}, FrontendPermission: scaleFrontendPermission, BackendPermission: scaleBackendPermission, DeniedReason: scaleDeniedReason},
	{Key: "portForward", ID: PortForward, Label: "Port Forward", BackendAction: BackendPortForward, PayloadFields: []PayloadField{"portForward"}, Permission: fixedPermission("port-forward", "portForward", "create", fixedPermissionTarget{group: "", version: "v1", kind: "Pod", subresource: "portforward", namespace: true, name: false}), FrontendPermission: "core/v1 Pod portforward create", BackendPermission: "resourcePermissionCheck(pod-portforward, create)", DeniedReason: "port-forward permission state"},
	// Copy Files opens a frontend dialog whose own commands check the exec grant,
	// so it has no backend action; PodExecPermissions gates the menu item.
	{Key: "copyFiles", ID: CopyFiles, Label: "Copy Files"},
	{Key: "cordon", ID: Cordon, Label: "Cordon", BackendAction: BackendCordon, Permission: fixedPermission(nodePatchPermissionID, "cordon", "patch", fixedPermissionTarget{group: "", version: "v1", kind: "Node", subresource: "", namespace: false, name: false}), FrontendPermission: "core/v1 Node get and patch", BackendPermission: "resourcePermissionCheck(node, get) and resourcePermissionCheck(node, patch)", DeniedReason: "cordon permission state"},
	{Key: "uncordon", ID: Uncordon, Label: "Uncordon", BackendAction: BackendUncordon, Permission: fixedPermission(nodePatchPermissionID, "cordon", "patch", fixedPermissionTarget{group: "", version: "v1", kind: "Node", subresource: "", namespace: false, name: false}), FrontendPermission: "core/v1 Node get and patch", BackendPermission: "resourcePermissionCheck(node, get) and resourcePermissionCheck(node, patch)", DeniedReason: "cordon permission state"},
	{Key: "drain", ID: Drain, Label: "Drain", BackendAction: BackendStartDrain, PayloadFields: []PayloadField{"drainOptions"}, Permission: fixedPermission(nodePatchPermissionID, "drain", "patch", fixedPermissionTarget{group: "", version: "v1", kind: "Node", subresource: "", namespace: false, name: false}), FrontendPermission: "core/v1 Node get+patch and Pod eviction create or Pod delete", BackendPermission: "resourcePermissionCheck(node, get) and resourcePermissionCheck(node, patch) and resourcePermissionCheck(pod-eviction, create optional) and resourcePermissionCheck(pod-delete, delete optional)", DeniedReason: "drain permission state"},
	{Key: "delete", ID: Delete, Label: "Delete", BackendAction: BackendDelete, Permission: sourcePermission("delete", "delete", "delete"), FrontendPermission: "target object delete", BackendPermission: "resourcePermissionCheck(target, delete)", DeniedReason: "delete permission state"},
	{Key: "removeFinalizer", ID: RemoveFinalizer, Label: "Remove Finalizer", BackendAction: BackendRemoveFinalizer, PayloadFields: []PayloadField{"finalizer", "finalizerPath"}, Permission: sourcePermission("remove-finalizer", "removeFinalizer", "patch"), FrontendPermission: "target object patch", BackendPermission: "resourcePermissionCheck(target, patch)", DeniedReason: "finalizer removal permission state"},
	{Key: "removeNamespaceFinalizer", ID: RemoveNamespaceFinalizer, Label: "Remove Namespace Finalizer", BackendAction: BackendRemoveFinalizer, PayloadFields: []PayloadField{"finalizer", "finalizerPath"}, Permission: fixedPermission("remove-namespace-finalizer", "removeNamespaceFinalizer", "update", fixedPermissionTarget{group: "", version: "v1", kind: "Namespace", subresource: "finalize", namespace: false, name: true}), FrontendPermission: "core/v1 Namespace finalize update", BackendPermission: "resourcePermissionCheck(namespace-finalize, update)", DeniedReason: "namespace finalizer removal permission state"},
	// Every add-on family action (FamilyActionDefinition) runs as this one action.
	// Menus label each by its own declaration, never by this label. Patch on the
	// object itself gates it, the check the backend makes before writing.
	{Key: "familyAction", ID: FamilyAction, Label: "Family Action", BackendAction: BackendFamilyAction, PayloadFields: []PayloadField{"familyActionId"}, Permission: sourcePermission("family-action", "familyAction", "patch"), FrontendPermission: "target object patch", BackendPermission: "resourcePermissionCheck(target, patch)", DeniedReason: "family action permission state"},
}

var FrontendBackendActions = []BackendActionDefinition{
	{Key: "delete", Action: BackendDelete, BindsUID: true},
	{Key: "removeFinalizer", Action: BackendRemoveFinalizer},
	{Key: "restart", Action: BackendRestart, BindsUID: true},
	{Key: "scale", Action: BackendScale, BindsUID: true},
	{Key: "trigger", Action: BackendTrigger},
	{Key: "suspend", Action: BackendSuspend, BindsUID: true},
	{Key: "cordon", Action: BackendCordon, BindsUID: true},
	{Key: "uncordon", Action: BackendUncordon, BindsUID: true},
	{Key: "startDrain", Action: BackendStartDrain, BindsUID: true},
	{Key: "startPortForward", Action: BackendPortForward},
	{Key: "createDebugContainer", Action: BackendDebugContainer},
	{Key: "rollback", Action: BackendRollback},
	{Key: "familyAction", Action: BackendFamilyAction, BindsUID: true},
}

var BackendOnlyActions = []BackendActionDefinition{
	{Key: "forceDelete", Action: BackendForceDelete, BindsUID: true},
	{Key: "drain", Action: BackendDrain, BindsUID: true},
}

var NodePermissions = []PermissionTemplate{
	*fixedPermission("node-get", "cordon", "get", fixedPermissionTarget{group: "", version: "v1", kind: "Node", subresource: "", namespace: false, name: false}),
	*fixedPermission(nodePatchPermissionID, "cordon", "patch", fixedPermissionTarget{group: "", version: "v1", kind: "Node", subresource: "", namespace: false, name: false}),
	*fixedPermission("pod-eviction-create", "drain", "create", fixedPermissionTarget{group: "", version: "v1", kind: "Pod", subresource: "eviction", namespace: false, name: false}),
	*fixedPermission("pod-delete", "drain", "delete", fixedPermissionTarget{group: "", version: "v1", kind: "Pod", subresource: "", namespace: false, name: false}),
}

// PodExecPermissions are the alternative grants for running a command in a
// pod's container. Websocket exec upgrades a GET and SPDY a POST, so either
// verb suffices; an action gated by them is offered when any one is allowed.
var PodExecPermissions = []PermissionTemplate{
	*fixedPermission("pod-exec-get", "copyFiles", "get", fixedPermissionTarget{group: "", version: "v1", kind: "Pod", subresource: "exec", namespace: true, name: false}),
	*fixedPermission("pod-exec-create", "copyFiles", "create", fixedPermissionTarget{group: "", version: "v1", kind: "Pod", subresource: "exec", namespace: true, name: false}),
}
