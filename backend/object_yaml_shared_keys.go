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
		beforeByKey, theirsByKey := itemsByKey(before, mergeKey), itemsByKey(theirs, mergeKey)
		var conflict error
		for _, item := range mine {
			key := itemIDOf(item, mergeKey).key
			conflict = cmp.Or(conflict, mergeSharedKeyLists(beforeByKey[key], asFields(item), theirsByKey[key], itemSchema))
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
// (theirs), in the edit's order with items added elsewhere where they were added.
func mergeSharedKeyItems(before, mine, theirs []interface{}, mergeKey string, shared map[string]bool) ([]interface{}, bool) {
	began, edited, live := listItems(before, mergeKey, shared), listItems(mine, mergeKey, shared), listItems(theirs, mergeKey, shared)
	if countPairs(began, edited, live) > maxItemPairs {
		merged, conflict := mergeEdit(before, mine, theirs)
		return asItems(merged), conflict
	}
	for index := range began {
		began[index].number = index
	}
	pairItems(began, edited)
	pairItems(began, live)
	pairEqualItems(began, edited, live)
	pairEqualItems(began, live, edited)
	numberNewItems(began, edited, live)

	beganValues, editedValues, liveValues := valuesByNumber(began), valuesByNumber(edited), valuesByNumber(live)
	merged := []interface{}{}
	conflict := false
	for _, number := range withLiveItems(numbersOf(edited), numbersOf(live)) {
		item, clash := mergeEdit(beganValues[number], editedValues[number], liveValues[number])
		conflict = conflict || clash
		if item != nil {
			merged = append(merged, item)
		}
	}
	return merged, conflict
}

// maxItemPairs limits the time and memory for pairing items that repeat an identity. A
// list with more, such as one that repeats a variable over 500 times, is merged as one value.
const maxItemPairs = 250_000

// countPairs returns how many pairs of items can have to be compared.
func countPairs(versions ...[]listItem) int {
	most := map[itemID]int{}
	for _, items := range versions {
		for id, places := range placesByID(items) {
			most[id] = max(most[id], len(places))
		}
	}
	pairs := 0
	for _, count := range most {
		pairs += count * count
	}
	return pairs
}

// listItem is an item of one version of a list. Its number is the same in every
// version that has the item.
type listItem struct {
	itemID
	value  interface{}
	number int
}

// notNumbered is the number of an item that is not found in another version yet.
const notNumbered = -1

// listItems identifies items by their merge key, and those that share it by their
// second key too.
func listItems(items []interface{}, mergeKey string, shared map[string]bool) []listItem {
	listed := make([]listItem, len(items))
	for index, item := range items {
		id := itemIDOf(item, mergeKey)
		if !shared[id.key] {
			id.second = ""
		}
		listed[index] = listItem{itemID: id, value: item, number: notNumbered}
	}
	return listed
}

// placesByID returns where the items with each identity are, in order.
func placesByID(items []listItem) map[itemID][]int {
	places := make(map[itemID][]int, len(items))
	for place, item := range items {
		places[item.itemID] = append(places[item.itemID], place)
	}
	return places
}

// numberSet returns the numbers that the items have.
func numberSet(items []listItem) map[int]bool {
	numbers := make(map[int]bool, len(items))
	for _, item := range items {
		if item.number != notNumbered {
			numbers[item.number] = true
		}
	}
	return numbers
}

func numbersOf(items []listItem) []int {
	numbers := make([]int, len(items))
	for index, item := range items {
		numbers[index] = item.number
	}
	return numbers
}

func valuesByNumber(items []listItem) map[int]interface{} {
	values := make(map[int]interface{}, len(items))
	for _, item := range items {
		values[item.number] = item.value
	}
	return values
}

// pairScore says how well two items match: not at all, changed, or unchanged.
func pairScore(earlier, later listItem) int {
	switch {
	case earlier.itemID != later.itemID:
		return 0
	case reflect.DeepEqual(earlier.value, later.value):
		return 3
	}
	return 1
}

// pairItems gives the items of a later list the numbers they have in the earlier
// one. Items can share their whole identity (Kubernetes tolerates that for
// environment variables), so they are paired by their content and by the items
// around them: in one order, with as many unchanged items as possible. Counting
// repeats instead would take the second for the first once the first is deleted.
func pairItems(earlier, later []listItem) {
	pairsByBest, best := scorePairs(earlier, later)
	for i, j := 0, 0; best > 0; {
		pair := nextPair(pairsByBest[best], i, j)
		later[pair.later].number = earlier[pair.earlier].number
		i, j, best = pair.earlier+1, pair.later+1, best-pair.score
	}
	pairMovedItems(earlier, later)
}

// itemPair is a place in each of two lists whose items match.
type itemPair struct{ earlier, later, score int }

// scorePairs returns the pairs of matching items by the highest score that a pair and
// ones after it in both lists reach together, and the highest of these scores. It looks
// at matching pairs only: a table of all pairs takes too much memory for a long list.
func scorePairs(earlier, later []listItem) (map[int][]itemPair, int) {
	places := placesByID(later)
	pairsByBest := map[int][]itemPair{}
	reached := make(suffixMaximum, len(later)+1)
	for i := len(earlier) - 1; i >= 0; i-- {
		matches := places[earlier[i].itemID]
		totals := make([]int, len(matches))
		for index, j := range matches {
			score := pairScore(earlier[i], later[j])
			totals[index] = score + reached.from(j+1)
			pairsByBest[totals[index]] = append(pairsByBest[totals[index]], itemPair{i, j, score})
		}
		for index, j := range matches {
			reached.raise(j, totals[index])
		}
	}
	return pairsByBest, reached.from(0)
}

// nextPair chooses between pairs that lead to the same score, from the places i and j
// on: one with the later item at j, else the last earlier item that has one.
func nextPair(pairs []itemPair, i, j int) itemPair {
	next := itemPair{earlier: -1}
	for _, pair := range pairs {
		if pair.earlier < i || pair.later < j {
			continue
		}
		switch atJ, nextAtJ := pair.later == j, next.later == j; {
		case next.earlier < 0, atJ && !nextAtJ:
			next = pair
		case atJ && pair.earlier < next.earlier:
			next = pair
		case !nextAtJ && pair.earlier > next.earlier:
			next = pair
		case !nextAtJ && pair.earlier == next.earlier && pair.later < next.later:
			next = pair
		}
	}
	return next
}

// suffixMaximum holds a value for each place of a list and answers the highest one from
// a place on, in few steps (a Fenwick tree, counted from the end).
type suffixMaximum []int

func (m suffixMaximum) raise(place, value int) {
	for node := len(m) - 1 - place; node < len(m); node += node & -node {
		m[node] = max(m[node], value)
	}
}

func (m suffixMaximum) from(place int) int {
	highest := 0
	for node := len(m) - 1 - place; node > 0; node -= node & -node {
		highest = max(highest, m[node])
	}
	return highest
}

// pairMovedItems pairs the items that are left because their order changed: those
// whose identity is unique, and unchanged ones.
func pairMovedItems(earlier, later []listItem) {
	earlierPlaces, laterPlaces, used := placesByID(earlier), placesByID(later), numberSet(later)
	for j, item := range later {
		if item.number != notNumbered {
			continue
		}
		places := earlierPlaces[item.itemID]
		unique := len(places) == 1 && len(laterPlaces[item.itemID]) == 1
		later[j].number = unusedNumber(earlier, places, used, func(other listItem) bool {
			return unique || pairScore(other, item) > 1
		})
	}
}

// pairEqualItems pairs an unchanged item with an equal one of the baseline that the
// other version kept unchanged, if that version changed or removed its own. Equal items
// can stand in for each other: when each side removes one of two, the one that is left
// is the same item, not two that were each removed by someone. They cannot when both
// sides kept another value of it between the two, because the last value counts.
func pairEqualItems(earlier, later, other []listItem) {
	places, used, usedByOther := placesByID(earlier), numberSet(later), numberSet(other)
	kept := unchangedNumbers(earlier, other)
	for place, item := range later {
		number := item.number
		if number == notNumbered || kept[number] || pairScore(earlier[number], item) <= 1 {
			continue
		}
		sameItem := places[item.itemID]
		equal := unusedNumber(earlier, sameItem, used, func(candidate listItem) bool {
			return kept[candidate.number] && pairScore(candidate, item) > 1 &&
				!keptBetween(earlier, sameItem, candidate.number, number, used, usedByOther)
		})
		if equal != notNumbered {
			later[place].number = equal
			delete(used, number)
		}
	}
}

// keptBetween reports whether both sides kept another value of the same item between
// two equal ones of the baseline. It gets the places of the item, and the numbers that
// each side has. A number of the baseline is a place in it.
func keptBetween(earlier []listItem, places []int, first, second int, mine, theirs map[int]bool) bool {
	return slices.ContainsFunc(places, func(place int) bool {
		return place > min(first, second) && place < max(first, second) &&
			mine[place] && theirs[place] && pairScore(earlier[place], earlier[first]) == 1
	})
}

// unchangedNumbers returns the numbers of the items that are as they were earlier.
func unchangedNumbers(earlier, later []listItem) map[int]bool {
	numbers := map[int]bool{}
	for _, item := range later {
		if item.number != notNumbered && pairScore(earlier[item.number], item) > 1 {
			numbers[item.number] = true
		}
	}
	return numbers
}

// numberNewItems numbers the items that the baseline does not have. The edit and a
// live change can have added the same one. An item that adds to repeats of its
// identity is one more, unless both added an equal one.
func numberNewItems(began, edited, live []listItem) {
	next := len(began)
	for i := range edited {
		if edited[i].number == notNumbered {
			edited[i].number = next
			next++
		}
	}
	beganPlaces, editedPlaces, used := placesByID(began), placesByID(edited), numberSet(live)
	for j, item := range live {
		if item.number != notNumbered {
			continue
		}
		repeats := len(beganPlaces[item.itemID]) > 0
		number := unusedNumber(edited, editedPlaces[item.itemID], used, func(other listItem) bool {
			return other.number >= len(began) && (!repeats || pairScore(other, item) > 1)
		})
		if number == notNumbered {
			number = next
			next++
		}
		live[j].number = number
	}
}

// unusedNumber returns the number of the first of the items at the places that fits and
// that the other list has not used yet, and marks it as used.
func unusedNumber(items []listItem, places []int, used map[int]bool, fits func(listItem) bool) int {
	for _, place := range places {
		if item := items[place]; !used[item.number] && fits(item) {
			used[item.number] = true
			return item.number
		}
	}
	return notNumbered
}

// withLiveItems adds the live items that the edit does not list: each after the live
// items before it, and the first ones before those after them. Order can carry meaning:
// an environment variable can refer only to earlier ones.
func withLiveItems(edited, live []int) []int {
	places := make(map[int]int, len(edited))
	for place, number := range edited {
		places[number] = place
	}
	at := len(edited)
	for _, number := range live {
		if place, listed := places[number]; listed {
			at = min(at, place)
		}
	}
	// added holds the live items to add before each place of the edit, and at its end.
	added := make([][]int, len(edited)+1)
	for _, number := range live {
		if place, listed := places[number]; listed {
			at = max(at, place+1)
		} else {
			added[at] = append(added[at], number)
		}
	}
	numbers := make([]int, 0, len(edited)+len(live))
	for place, number := range edited {
		numbers = append(append(numbers, added[place]...), number)
	}
	return append(numbers, added[len(edited)]...)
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

// itemID identifies a list item.
type itemID struct{ key, second string }

func itemIDOf(item interface{}, mergeKey string) itemID {
	fields, second := asFields(item), secondItemKeys[mergeKey]
	id := itemID{key: fmt.Sprint(fields[mergeKey]), second: second.fallback}
	if value := fields[second.field]; value != nil {
		id.second = fmt.Sprint(value)
	}
	return id
}

func itemsByKey(items []interface{}, mergeKey string) map[string]map[string]interface{} {
	byKey := make(map[string]map[string]interface{}, len(items))
	for _, item := range items {
		byKey[itemIDOf(item, mergeKey).key] = asFields(item)
	}
	return byKey
}

func asFields(value interface{}) map[string]interface{} {
	fields, _ := value.(map[string]interface{})
	return fields
}

func asItems(value interface{}) []interface{} {
	items, _ := value.([]interface{})
	return items
}
