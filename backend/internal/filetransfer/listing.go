package filetransfer

import (
	"slices"
	"strconv"
	"strings"
)

// EntryKind is what a directory entry is, as far as a copy cares.
type EntryKind string

const (
	KindDirectory EntryKind = "directory"
	KindFile      EntryKind = "file"
	KindSymlink   EntryKind = "symlink"
	// KindOther is a socket, device, pipe or anything else a copy skips.
	KindOther EntryKind = "other"
)

// Entry is one row of a directory listing, on this computer or in a container.
type Entry struct {
	Name string    `json:"name"`
	Kind EntryKind `json:"kind"`
	// LinkTo is what a symbolic link points to once followed to its end: a
	// directory, a file or something else. Empty for an entry that is not a
	// link, and for a link that cannot be followed (its target is gone or out
	// of reach), which has nothing to copy.
	LinkTo EntryKind `json:"linkTo,omitempty"`
	// Size is in bytes, for files and symlinks; a link that could be followed
	// carries the size of what it points to. Meaningful only with HasDetails.
	Size int64 `json:"size"`
	// ModifiedUnix is seconds since the epoch, of what a followed link points
	// to. Meaningful only with HasDetails.
	ModifiedUnix int64 `json:"modifiedUnix"`
	// HasDetails is false when only the name and directory-ness are known,
	// which is all a container without `stat` can report.
	HasDetails bool `json:"hasDetails"`
	// Hidden marks an entry a file browser leaves out unless asked: a name
	// starting with a dot, or one this computer's OS flags as hidden. It only
	// affects what is listed, never what a copy includes.
	Hidden bool `json:"hidden"`
}

// hiddenName reports a dot-name, which Unix tools hide by convention.
func hiddenName(name string) bool {
	return strings.HasPrefix(name, ".")
}

// ParseNameListing reads `ls -1Ap` output: one name per line, directories
// marked by a trailing slash. Everything else is a file until stat says more.
func ParseNameListing(output string) []Entry {
	lines := strings.Split(output, "\n")
	entries := make([]Entry, 0, len(lines))
	for _, line := range lines {
		name := strings.TrimSuffix(line, "\r")
		kind := KindFile
		if strings.HasSuffix(name, "/") {
			kind = KindDirectory
			name = strings.TrimSuffix(name, "/")
		}
		if name == "" || name == "." || name == ".." {
			continue
		}
		entries = append(entries, Entry{Name: name, Kind: kind, Hidden: hiddenName(name)})
	}
	return entries
}

// ListsItself reports that `ls` printed the path it was given back, which it
// does for a path that is not a directory. An entry inside a directory can
// never contain a slash.
func ListsItself(entries []Entry) bool {
	for _, entry := range entries {
		if strings.Contains(entry.Name, "/") {
			return true
		}
	}
	return false
}

type statDetails struct {
	kind     EntryKind
	size     int64
	modified int64
}

func statKind(fileType string) EntryKind {
	switch fileType {
	case "directory":
		return KindDirectory
	case "regular file", "regular empty file":
		return KindFile
	case "symbolic link":
		return KindSymlink
	default:
		return KindOther
	}
}

func parseStatLine(line, prefix string) (string, statDetails, bool) {
	parts := strings.SplitN(strings.TrimSuffix(line, "\r"), "|", 4)
	if len(parts) != 4 || !strings.HasPrefix(parts[3], prefix) {
		return "", statDetails{}, false
	}
	size, sizeErr := strconv.ParseInt(parts[1], 10, 64)
	modified, modifiedErr := strconv.ParseInt(parts[2], 10, 64)
	if sizeErr != nil || modifiedErr != nil {
		return "", statDetails{}, false
	}
	details := statDetails{kind: statKind(parts[0]), modified: modified}
	if details.kind == KindFile || details.kind == KindSymlink {
		details.size = size
	}
	return strings.TrimPrefix(parts[3], prefix), details, true
}

// parseStatOutput reads `stat -c StatFormat` output for paths under dir, by
// entry name. Lines that are not such a path are ignored.
func parseStatOutput(dir, output string) map[string]statDetails {
	prefix := joinRemote(dir, "")
	byName := make(map[string]statDetails)
	for _, line := range strings.Split(output, "\n") {
		if name, details, ok := parseStatLine(line, prefix); ok {
			byName[name] = details
		}
	}
	return byName
}

// ApplyStatDetails merges `stat -c StatFormat` output for paths under dir into
// the entries. Entries stat did not report keep what the name listing said.
func ApplyStatDetails(entries []Entry, dir, output string) []Entry {
	byName := parseStatOutput(dir, output)
	merged := make([]Entry, len(entries))
	for i, entry := range entries {
		merged[i] = entry
		details, ok := byName[entry.Name]
		if !ok {
			continue
		}
		merged[i].Kind = details.kind
		merged[i].Size = details.size
		merged[i].ModifiedUnix = details.modified
		merged[i].HasDetails = true
	}
	return merged
}

// ApplyLinkTargets merges `stat -L -c StatFormat` output for paths under dir
// into the entries that are links: each takes the kind, size and time of what
// it points to. A link stat could not follow keeps its own details and no
// LinkTo; entries that are not links are left alone.
func ApplyLinkTargets(entries []Entry, dir, output string) []Entry {
	targets := parseStatOutput(dir, output)
	merged := slices.Clone(entries)
	for i, entry := range merged {
		target, ok := targets[entry.Name]
		if entry.Kind != KindSymlink || !ok || target.kind == KindSymlink {
			continue
		}
		merged[i].LinkTo = target.kind
		merged[i].Size = target.size
		merged[i].ModifiedUnix = target.modified
	}
	return merged
}
