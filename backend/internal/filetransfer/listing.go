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

// hiddenName reports a dot-name, which Unix tools hide by convention. It counts
// on Windows too, so both panes follow one rule on every OS.
func hiddenName(name string) bool {
	return strings.HasPrefix(name, ".")
}

// ParseNames reads NamesCommand or FoldersCommand output for an already
// cleaned directory: the names of its entries, each exactly as the container
// has it. Output that was cut short ends in a name without its NUL, which is
// left out.
func ParseNames(dir, output string) []string {
	prefix := joinRemote(dir, "")
	records := strings.Split(output, "\x00")
	records = records[:len(records)-1]
	names := make([]string, 0, len(records))
	for _, record := range records {
		name, under := strings.CutPrefix(record, prefix)
		if under && name != "" && !strings.Contains(name, "/") {
			names = append(names, name)
		}
	}
	return names
}

// NamedEntries are the entries for a directory's names. Each is a file until
// stat, or the directory's list of folders, says more.
func NamedEntries(names []string) []Entry {
	entries := make([]Entry, len(names))
	for i, name := range names {
		entries[i] = Entry{Name: name, Kind: KindFile, Hidden: hiddenName(name)}
	}
	return entries
}

// MarkFolders sets the kind of the entries named in folders to directory.
func MarkFolders(entries []Entry, folders []string) []Entry {
	marked := slices.Clone(entries)
	for i, entry := range marked {
		if slices.Contains(folders, entry.Name) {
			marked[i].Kind = KindDirectory
		}
	}
	return marked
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

// statFields reads the type, size and time that open a `stat -c StatFormat`
// record and returns what follows them: the path and the rest of the output.
func statFields(output string) (statDetails, string, bool) {
	fileType, rest, typed := strings.Cut(output, "|")
	sizeText, rest, sized := strings.Cut(rest, "|")
	modifiedText, rest, timed := strings.Cut(rest, "|")
	size, sizeErr := strconv.ParseInt(sizeText, 10, 64)
	modified, modifiedErr := strconv.ParseInt(modifiedText, 10, 64)
	if !typed || !sized || !timed || sizeErr != nil || modifiedErr != nil || strings.Contains(fileType, "\n") {
		return statDetails{}, "", false
	}
	details := statDetails{kind: statKind(fileType), modified: modified}
	if details.kind == KindFile || details.kind == KindSymlink {
		details.size = size
	}
	return details, rest, true
}

// statRecord reads the record for path from the start of the output and
// returns what follows it. A record ends at a line break, and a path may hold
// one, so the path is matched whole and what follows must be the end of the
// output or another record.
func statRecord(output, path string) (statDetails, string, bool) {
	details, rest, ok := statFields(output)
	if !ok {
		return statDetails{}, "", false
	}
	after, named := strings.CutPrefix(rest, path+"\n")
	if !named {
		return statDetails{}, "", false
	}
	if _, next, another := statFields(after); after != "" && !(another && strings.HasPrefix(next, "/")) {
		return statDetails{}, "", false
	}
	return details, after, true
}

// parseStatOutput reads `stat -c StatFormat` output for the named entries of
// dir. stat prints a record for each path it could read, in the order it was
// given them, so the output is read in that order, each record matched
// against the path it must be for. A name stat did not report has no record
// and is passed over; a line that is no record ends the reading.
func parseStatOutput(dir string, names []string, output string) map[string]statDetails {
	byName := make(map[string]statDetails)
	rest := output
	for _, name := range names {
		if details, after, ok := statRecord(rest, joinRemote(dir, name)); ok {
			byName[name] = details
			rest = after
		}
	}
	return byName
}

// ApplyStatDetails merges `stat -c StatFormat` output for the entries of dir,
// asked about in this order, into them. Entries stat did not report keep what
// the name listing said.
func ApplyStatDetails(entries []Entry, dir, output string) []Entry {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name
	}
	byName := parseStatOutput(dir, names, output)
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

// ApplyLinkTargets merges `stat -L -c StatFormat` output for the links among
// the entries of dir, asked about in this order, into them: each takes the
// kind, size and time of what it points to. A link stat could not follow keeps
// its own details and no LinkTo; entries that are not links are left alone.
func ApplyLinkTargets(entries []Entry, dir, output string) []Entry {
	var links []string
	for _, entry := range entries {
		if entry.Kind == KindSymlink {
			links = append(links, entry.Name)
		}
	}
	targets := parseStatOutput(dir, links, output)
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
