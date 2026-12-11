/*
 * backend/resources/common/uid_guard.go
 *
 * Ties a write to one object, so a replacement created under the same name is
 * left alone, and optionally to one version of it. The API server does the
 * checking in every case.
 */

package common

import (
	"maps"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DeleteOptionsForUID limits a delete to the object with this UID. An empty UID
// deletes by name.
func DeleteOptionsForUID(uid string) metav1.DeleteOptions {
	if uid == "" {
		return metav1.DeleteOptions{}
	}
	return metav1.DeleteOptions{Preconditions: metav1.NewUIDPreconditions(uid)}
}

// UserDeleteOptions are the options for a delete the user asked for, limited to the
// object with this UID when one is given. Like kubectl's default, it removes what
// the object owns: left unset, the API server orphans the Pods of a batch/v1 Job or
// a v1 ReplicationController.
func UserDeleteOptions(uid string) metav1.DeleteOptions {
	options := DeleteOptionsForUID(uid)
	background := metav1.DeletePropagationBackground
	options.PropagationPolicy = &background
	return options
}

// PatchForUID limits a JSON merge patch to the object with this UID: a patch
// cannot change an object's UID, so the API server refuses it for any other
// object. An empty UID patches by name. The patch's own metadata, such as
// annotations, is kept beside the UID, which replaces any UID the patch sets.
func PatchForUID(patch map[string]any, uid string) map[string]any {
	if uid == "" {
		return patch
	}
	return withMetadataField(patch, "uid", uid)
}

// PatchAtVersion limits a JSON merge patch to the object with this UID
// (PatchForUID) at this resourceVersion: once the object changes, the API
// server refuses the patch with a conflict, so a write decided on what was read
// never replaces a newer change. An empty version patches the current one.
func PatchAtVersion(patch map[string]any, uid, resourceVersion string) map[string]any {
	guarded := PatchForUID(patch, uid)
	if resourceVersion == "" {
		return guarded
	}
	return withMetadataField(guarded, "resourceVersion", resourceVersion)
}

// withMetadataField copies patch with metadata[key] set, keeping the patch's
// other metadata.
func withMetadataField(patch map[string]any, key, value string) map[string]any {
	guarded := maps.Clone(patch)
	if guarded == nil {
		guarded = map[string]any{}
	}
	metadata, _ := patch["metadata"].(map[string]any)
	metadata = maps.Clone(metadata)
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata[key] = value
	guarded["metadata"] = metadata
	return guarded
}

// SpecPatchForUID is a patch of an object's spec, limited to the object with this
// UID (PatchForUID).
func SpecPatchForUID(spec map[string]any, uid string) map[string]any {
	return PatchForUID(map[string]any{"spec": spec}, uid)
}
