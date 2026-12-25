/*
 * backend/object_yaml_shared_keys.go
 *
 * Lists whose items share a merge key, in a strategic merge patch. Such a patch
 * finds a list item by one field (a port by its number), but Kubernetes accepts
 * several items with the same one (53/TCP and 53/UDP), so it would change or
 * drop the wrong item. These lists are merged here, item by item, and sent whole.
 */

package backend

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/mergepatch"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
)

// secondItemKeys holds, by merge key, the further field that tells apart items
// sharing it, and the value the API server gives that field when it is left out.
var secondItemKeys = map[string]struct{ field, fallback string }{
	"containerPort": {field: "protocol", fallback: "TCP"},
	"port":          {field: "protocol", fallback: "TCP"},
	"topologyKey":   {field: "whenUnsatisfiable"},
}

// mergeSharedKeyLists prepares the baseline, the edited, and the live object
// for strategic patches between them, which would mix up list items that share a
// merge key. It takes every such list out of all three and, where the edit
// changed it, gives the edited object the merge of the edit with the live list,
// marked to replace the stored one. It returns a merge conflict when the edit and
// a live change set the same field differently; the edit's value is then used.
func mergeSharedKeyLists(base, edited, live map[string]interface{}, schema strategicpatch.LookupPatchMeta) error {
	var conflict error
	for _, field := range slices.Sorted(maps.Keys(edited)) {
		var clash error
		switch value := edited[field].(type) {
		case map[string]interface{}:
			// A field the kind does not have is left for the API server to judge.
			if child, _, err := schema.LookupPatchMetadataForStruct(field); err == nil {
				clash = mergeSharedKeyLists(asFields(base[field]), value, asFields(live[field]), child)
			}
		case []interface{}:
			if itemSchema, mergeKey := mergeKeyedList(schema, field); mergeKey != "" {
				clash = mergeSharedKeyList(base, edited, live, field, itemSchema, mergeKey)
			}
		}
		conflict = cmp.Or(conflict, clash)
	}
	return conflict
}

// mergeKeyedList returns the merge key by which a patch finds the items of a
// list, and the schema of an item. The key is empty for a list replaced whole.
func mergeKeyedList(schema strategicpatch.LookupPatchMeta, field string) (strategicpatch.LookupPatchMeta, string) {
	items, meta, err := schema.LookupPatchMetadataForSlice(field)
	if err != nil || !slices.Contains(meta.GetPatchStrategies(), "merge") {
		return nil, ""
	}
	return items, meta.GetPatchMergeKey()
}

// unfinishedListEntry reports the first list item without its merge key, such as
// a "- " with nothing after it or a field name without a value. No patch can be
// built from it, and strategicpatch's own error only prints the list.
func unfinishedListEntry(fields map[string]interface{}, schema strategicpatch.LookupPatchMeta, path string) error {
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		var found error
		switch value := fields[field].(type) {
		case map[string]interface{}:
			if child, _, err := schema.LookupPatchMetadataForStruct(field); err == nil {
				found = unfinishedListEntry(value, child, path+field+".")
			}
		case []interface{}:
			if itemSchema, mergeKey := mergeKeyedList(schema, field); mergeKey != "" {
				found = unfinishedEntryOf(value, itemSchema, mergeKey, path+field)
			}
		}
		if found != nil {
			return found
		}
	}
	return nil
}

func unfinishedEntryOf(items []interface{}, itemSchema strategicpatch.LookupPatchMeta, mergeKey, path string) error {
	for index, item := range items {
		fields := asFields(item)
		key := fields[mergeKey]
		if key == nil {
			// The API server's kind of error: a mistake in the YAML, not a failure of the app.
			return apierrors.NewBadRequest(fmt.Sprintf(
				"Entry %d of %s has no value for %s. Finish the entry or remove it.", index+1, path, mergeKey))
		}
		if found := unfinishedListEntry(fields, itemSchema, fmt.Sprintf("%s[%v].", path, key)); found != nil {
			return found
		}
	}
	return nil
}

// mergeSharedKeyList does the work of mergeSharedKeyLists for one list, or for
// the lists inside its items when their merge keys tell them apart.
func mergeSharedKeyList(
	base, edited, live map[string]interface{},
	field string,
	itemSchema strategicpatch.LookupPatchMeta,
	mergeKey string,
) error {
	before, mine, theirs := asItems(base[field]), asItems(edited[field]), asItems(live[field])
	if slices.ContainsFunc(mine, func(item interface{}) bool { return asFields(item)[mergeKey] == nil }) {
		return nil // Building the patch fails on it; see unfinishedListEntry.
	}
	shared := sharedKeys(before, mine, theirs, mergeKey)
	if len(shared) == 0 {
		var conflict error
		for _, item := range mine {
			fields := asFields(item)
			conflict = cmp.Or(conflict, mergeSharedKeyLists(
				itemWithKey(before, mergeKey, fields[mergeKey]), fields,
				itemWithKey(theirs, mergeKey, fields[mergeKey]), itemSchema,
			))
		}
		return conflict
	}

	for _, object := range []map[string]interface{}{base, edited, live} {
		delete(object, field)
	}
	if reflect.DeepEqual(before, mine) {
		return nil
	}
	merged, clash := mergeSharedKeyItems(before, mine, theirs, mergeKey, shared)
	var conflict error
	if clash {
		conflict = mergepatch.NewErrConflict(
			mergepatch.ToYAMLOrError(map[string]interface{}{field: merged}),
			mergepatch.ToYAMLOrError(map[string]interface{}{field: theirs}),
		)
	}
	if theirs != nil {
		// Without a stored list to replace, the directive itself would be stored.
		merged = append(merged, map[string]interface{}{"$patch": "replace"})
	}
	edited[field] = merged
	return conflict
}

// sharedKeys returns the merge keys that do not say which item is meant: one that
// a version of the list repeats, or one that the edit and a live change each
// added for a different item. An item whose second key alone changed is still
// the same item.
func sharedKeys(before, mine, theirs []interface{}, mergeKey string) map[string]bool {
	shared := map[string]bool{}
	secondKeys := func(items []interface{}) map[string]string {
		seconds := make(map[string]string, len(items))
		for _, item := range items {
			id := itemIDOf(item, mergeKey)
			if _, repeated := seconds[id.key]; repeated {
				shared[id.key] = true
			}
			seconds[id.key] = id.second
		}
		return seconds
	}
	beforeSeconds, mineSeconds, theirSeconds := secondKeys(before), secondKeys(mine), secondKeys(theirs)
	for key, second := range mineSeconds {
		_, began := beforeSeconds[key]
		theirSecond, live := theirSeconds[key]
		if !began && live && theirSecond != second {
			shared[key] = true
		}
	}
	return shared
}

// mergeSharedKeyItems applies the edit (before → mine) to the live items
// (theirs), in the edit's order with items added elsewhere at the end.
func mergeSharedKeyItems(before, mine, theirs []interface{}, mergeKey string, shared map[string]bool) ([]interface{}, bool) {
	_, beforeByID := itemsByID(before, mergeKey, shared)
	mineIDs, mineByID := itemsByID(mine, mergeKey, shared)
	theirIDs, theirsByID := itemsByID(theirs, mergeKey, shared)

	ids := mineIDs
	for _, id := range theirIDs {
		if _, listed := mineByID[id]; !listed {
			ids = append(ids, id)
		}
	}
	merged := []interface{}{}
	conflict := false
	for _, id := range ids {
		item, clash := mergeEdit(beforeByID[id], mineByID[id], theirsByID[id])
		conflict = conflict || clash
		if item != nil {
			merged = append(merged, item)
		}
	}
	return merged, conflict
}

// mergeEdit returns the edited value where the edit changed it and the live one
// otherwise, field by field; nil means absent. It reports a conflict, and keeps
// the edited value, when both changed it to something different.
func mergeEdit(before, mine, theirs interface{}) (interface{}, bool) {
	switch {
	case reflect.DeepEqual(mine, before):
		return theirs, false
	case reflect.DeepEqual(theirs, before), reflect.DeepEqual(theirs, mine):
		return mine, false
	}
	mineFields, theirFields := asFields(mine), asFields(theirs)
	if mineFields == nil || theirFields == nil {
		return mine, true
	}
	beforeFields := asFields(before)
	fields := maps.Clone(theirFields)
	maps.Copy(fields, mineFields)
	conflict := false
	for field := range fields {
		value, clash := mergeEdit(beforeFields[field], mineFields[field], theirFields[field])
		conflict = conflict || clash
		if value == nil {
			delete(fields, field)
			continue
		}
		fields[field] = value
	}
	return fields, conflict
}

// itemID identifies a list item. Kubernetes tolerates lists that repeat even the
// second key (environment variables), so repeats are told apart by their order.
type itemID struct {
	key, second string
	repeat      int
}

func itemIDOf(item interface{}, mergeKey string) itemID {
	fields, second := asFields(item), secondItemKeys[mergeKey]
	id := itemID{key: fmt.Sprint(fields[mergeKey]), second: second.fallback}
	if value := fields[second.field]; value != nil {
		id.second = fmt.Sprint(value)
	}
	return id
}

// itemsByID identifies items by their merge key, and those that share it by all
// of their identity.
func itemsByID(items []interface{}, mergeKey string, shared map[string]bool) ([]itemID, map[itemID]interface{}) {
	ids := make([]itemID, 0, len(items))
	byID := make(map[itemID]interface{}, len(items))
	for _, item := range items {
		id := itemIDOf(item, mergeKey)
		if !shared[id.key] {
			id.second = ""
		}
		for byID[id] != nil {
			id.repeat++
		}
		ids = append(ids, id)
		byID[id] = item
	}
	return ids, byID
}

func itemWithKey(items []interface{}, mergeKey string, value interface{}) map[string]interface{} {
	for _, item := range items {
		if fields := asFields(item); fields != nil && reflect.DeepEqual(fields[mergeKey], value) {
			return fields
		}
	}
	return nil
}

func asFields(value interface{}) map[string]interface{} {
	fields, _ := value.(map[string]interface{})
	return fields
}

func asItems(value interface{}) []interface{} {
	items, _ := value.([]interface{})
	return items
}
