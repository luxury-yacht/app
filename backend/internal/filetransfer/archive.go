package filetransfer

import (
	"archive/tar"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var (
	// ErrUnsafeArchive rejects an archive entry that would be written outside
	// the destination. The archive comes from the container, which is not trusted.
	ErrUnsafeArchive = errors.New("archive entry escapes the destination")
	// ErrDestinationExists reports a name already present where a download
	// would land, when overwriting was not asked for.
	ErrDestinationExists = errors.New("destination already exists")
)

// countingReader reports every chunk of file content it passes on.
type countingReader struct {
	reader  io.Reader
	onBytes func(int64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	if n > 0 && c.onBytes != nil {
		c.onBytes(int64(n))
	}
	return n, err
}

// ErrEndMarkerUnwritten is returned by WriteTar when every entry went out in
// full and only the marker that closes the archive did not. A reader has all
// the entries by then.
var ErrEndMarkerUnwritten = errors.New("the archive's end marker was not written")

// ErrBecameFolder is returned when a named entry is a folder although the
// caller said that name may not be one.
var ErrBecameFolder = errors.New("is a folder now and was not one when the copy was checked")

// TarSource is what WriteTar archives: the named entries of a local directory.
type TarSource struct {
	Dir   string
	Names []string
	// MayBeFolder, when set, says which names may be folders. A caller sets
	// it when a folder needs something done first that a file does not, and
	// it did that for some names alone. Unset, any name may be a folder.
	MayBeFolder func(name string) bool
	// OnBytes receives file-content byte counts as they are written.
	OnBytes func(int64)
}

// WriteTar archives the named entries into one stream, each file or directory
// under its own name. A named entry that is a link is archived as what it
// points to; links below a named folder stay links.
func WriteTar(w io.Writer, source TarSource) error {
	writer := tar.NewWriter(w)
	for _, name := range source.Names {
		if err := writeTarTree(writer, source, name); err != nil {
			return err
		}
	}
	// The last entry is out in full once it is flushed.
	if err := writer.Flush(); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("%w: %w", ErrEndMarkerUnwritten, err)
	}
	return nil
}

// writeTarTree archives one named file or directory tree under its name.
func writeTarTree(writer *tar.Writer, source TarSource, base string) error {
	root, err := resolveNamed(filepath.Join(source.Dir, base))
	if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		name := base
		if relative != "." {
			name = path.Join(base, filepath.ToSlash(relative))
		} else if entry.IsDir() && source.MayBeFolder != nil && !source.MayBeFolder(base) {
			// Decided from what is about to be archived, before any of it is.
			return fmt.Errorf("%s %w", base, ErrBecameFolder)
		}
		return writeTarEntry(writer, current, name, entry, source.OnBytes)
	})
}

func writeTarEntry(writer *tar.Writer, current, name string, entry fs.DirEntry, onBytes func(int64)) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	link := ""
	switch kind := localKind(info.Mode()); kind {
	case KindSymlink:
		if link, err = os.Readlink(current); err != nil {
			return err
		}
	case KindOther:
		// Sockets, devices and pipes have no content to copy.
		return nil
	}
	header, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return err
	}
	header.Name = name
	if info.IsDir() {
		header.Name += "/"
	}
	// A root process in the container would chown to these; drop them. Whole
	// seconds and no access/change times keep the plain ustar format, which
	// every tar reads.
	header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
	header.ModTime = header.ModTime.Truncate(time.Second)
	header.AccessTime, header.ChangeTime = time.Time{}, time.Time{}
	if err := writer.WriteHeader(header); err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	return copyFileIntoTar(writer, current, info.Size(), onBytes)
}

func copyFileIntoTar(writer *tar.Writer, current string, size int64, onBytes func(int64)) error {
	file, err := os.Open(current)
	if err != nil {
		return err
	}
	defer file.Close()
	// The header already promised size bytes; a file that changed length while
	// being read cannot be archived consistently.
	if _, err := io.CopyN(writer, &countingReader{reader: file, onBytes: onBytes}, size); err != nil {
		return fmt.Errorf("%s changed while it was being read: %w", filepath.Base(current), err)
	}
	return nil
}

// ExtractResult describes what an extraction wrote.
type ExtractResult struct {
	// Bytes is the file content written.
	Bytes int64
	// Skipped counts links and special files, which are never created.
	Skipped int
	// TopLevel lists the first path segment of everything written, in order.
	TopLevel []string
	// Links lists the skipped symbolic links that are entries of the archive's
	// own root: the ones a caller named, which it may fetch again as what
	// they point to.
	Links []string
	// SkippedTop lists every skipped entry of the archive's own root, links
	// included: the names a caller asked for that arrived and hold nothing
	// that is copied.
	SkippedTop []string
}

// Merge adds what a later extraction into the same directory wrote.
func (r ExtractResult) Merge(later ExtractResult) ExtractResult {
	merged := ExtractResult{
		Bytes: r.Bytes + later.Bytes, Skipped: r.Skipped + later.Skipped,
		TopLevel: slices.Clone(r.TopLevel), Links: append(slices.Clone(r.Links), later.Links...),
		SkippedTop: append(slices.Clone(r.SkippedTop), later.SkippedTop...),
	}
	for _, top := range later.TopLevel {
		if !slices.Contains(merged.TopLevel, top) {
			merged.TopLevel = append(merged.TopLevel, top)
		}
	}
	return merged
}

// safeEntryPath returns the cleaned relative path of an archive entry, or ""
// for the archive root itself.
func safeEntryPath(name string) (string, error) {
	if strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
	}
	cleaned := path.Clean(name)
	if cleaned == "." {
		return "", nil
	}
	if !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
	}
	return cleaned, nil
}

// Extract writes the regular files and directories of a tar stream under dir,
// which the caller created empty. Links and special files are never created,
// so no later entry can be redirected through one: symbolic links and special
// files are skipped, and a hard link lands as a copy of the file it names. Two
// names in the archive that are one name on this disk, files or folders at any
// depth, fail with ErrNameClash; nothing is written over and no two folders
// are merged. onBytes receives file-content byte counts as they are written.
func Extract(r io.Reader, dir string, onBytes func(int64)) (ExtractResult, error) {
	extraction := extraction{dir: dir, onBytes: onBytes, folders: map[string]struct{}{}}
	reader := tar.NewReader(r)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return extraction.result, nil
		}
		if err != nil {
			return extraction.result, err
		}
		if err := extraction.header(reader, header); err != nil {
			return extraction.result, err
		}
	}
}

// extraction is one tar stream being written under dir.
type extraction struct {
	dir     string
	onBytes func(int64)
	// folders are the folders made so far, by the path the archive has for
	// them. A folder found on disk that is not among them was made under
	// another spelling.
	folders map[string]struct{}
	result  ExtractResult
}

// header writes one archive entry and records it in the result.
func (e *extraction) header(reader io.Reader, header *tar.Header) error {
	relative, err := safeEntryPath(header.Name)
	if err != nil || relative == "" {
		return err
	}
	written, err := e.entry(reader, header, relative)
	if errors.Is(err, fs.ErrExist) {
		// dir started empty, so an earlier entry has this name on this disk.
		return fmt.Errorf("%w: %s", ErrNameClash, relative)
	}
	if err != nil {
		return err
	}
	top, _, nested := strings.Cut(relative, "/")
	if written < 0 {
		e.result.Skipped++
		if !nested {
			e.result.SkippedTop = append(e.result.SkippedTop, top)
		}
		if header.Typeflag == tar.TypeSymlink && !nested {
			e.result.Links = append(e.result.Links, top)
		}
		return nil
	}
	e.result.Bytes += written
	if !slices.Contains(e.result.TopLevel, top) {
		e.result.TopLevel = append(e.result.TopLevel, top)
	}
	return nil
}

// entry writes one entry at its relative path and returns its content size,
// or -1 when the entry is a kind that is skipped.
func (e *extraction) entry(reader io.Reader, header *tar.Header, relative string) (int64, error) {
	switch header.Typeflag {
	case tar.TypeDir:
		return 0, e.makeFolder(relative)
	case tar.TypeReg:
		return e.write(reader, relative, header.FileInfo().Mode().Perm(), header.ModTime)
	case tar.TypeLink:
		return e.copyEarlierEntry(header, relative)
	default:
		return -1, nil
	}
}

// makeFolder creates the folder at an archive path, and those above it, unless
// this extraction already made it under that path. dir started empty, so a
// name that is taken without that is another entry's on this disk: a folder
// spelled differently, or a file. Using it would merge the two, so it is a
// clash.
func (e *extraction) makeFolder(relative string) error {
	if relative == "." {
		return nil
	}
	if _, made := e.folders[relative]; made {
		return nil
	}
	if err := e.makeFolder(path.Dir(relative)); err != nil {
		return err
	}
	err := os.Mkdir(e.path(relative), 0o755)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: %s", ErrNameClash, relative)
	}
	if err != nil {
		return err
	}
	e.folders[relative] = struct{}{}
	return nil
}

// path is where an archive path lands on disk.
func (e *extraction) path(relative string) string {
	return filepath.Join(e.dir, filepath.FromSlash(relative))
}

// copyEarlierEntry writes a hard-link entry as a copy of the file it refers
// to. tar archives a second name for a file it already archived this way, so
// the name is a file that was asked for; no link is created. The reference
// comes from the container: it must stay inside dir like any entry name, and
// only a regular file this extraction wrote is copied.
func (e *extraction) copyEarlierEntry(header *tar.Header, relative string) (int64, error) {
	linked, err := safeEntryPath(header.Linkname)
	if err != nil {
		return 0, err
	}
	source := e.path(linked)
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() {
		return -1, nil
	}
	// The second name can be the file itself; writing it would empty it. The
	// same path again is nothing new. Another path that is the same file is a
	// name this disk cannot tell from the first, such as one that differs only
	// by case: one of the two would be dropped, so it is a clash.
	if existing, err := os.Lstat(e.path(relative)); err == nil && os.SameFile(info, existing) {
		if linked == relative {
			return -1, nil
		}
		return 0, fmt.Errorf("%w: %s and %s", ErrNameClash, linked, relative)
	}
	file, err := os.Open(source)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	return e.write(file, relative, info.Mode().Perm(), info.ModTime())
}

// write writes one file's content at its relative path and returns its size.
func (e *extraction) write(reader io.Reader, relative string, perm fs.FileMode, modified time.Time) (int64, error) {
	if err := e.makeFolder(path.Dir(relative)); err != nil {
		return 0, err
	}
	target := e.path(relative)
	// Keep the permission bits but always let the owner read and replace it.
	// The file must be new: writing over an earlier entry would drop it.
	file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm|0o600)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(file, &countingReader{reader: reader, onBytes: e.onBytes})
	closeErr := file.Close()
	if copyErr != nil {
		return written, copyErr
	}
	if closeErr != nil {
		return written, closeErr
	}
	if !modified.IsZero() {
		_ = os.Chtimes(target, modified, modified)
	}
	return written, nil
}

// NewStaging creates a hidden directory inside destinationDir for a download
// to extract into, so a rename into place stays on one filesystem.
func NewStaging(destinationDir string) (string, error) {
	return os.MkdirTemp(destinationDir, ".luxury-yacht-copy-*")
}

// DestinationExists reports whether destinationDir already has an entry called name.
func DestinationExists(destinationDir, name string) (bool, error) {
	_, err := os.Lstat(filepath.Join(destinationDir, name))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// ExistingDestinations returns the names destinationDir already has an entry
// for, in the order given. The disk decides what "already has" means: where it
// ignores case, a name is taken by an entry spelled in another case.
func ExistingDestinations(destinationDir string, names []string) ([]string, error) {
	var existing []string
	for _, name := range names {
		exists, err := DestinationExists(destinationDir, name)
		if err != nil {
			return nil, err
		}
		if exists {
			existing = append(existing, name)
		}
	}
	return existing, nil
}

// Unagreed returns the names that are not among those the user agreed to
// replace: the ones a copy must leave alone if they already exist.
func Unagreed(names, replace []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return slices.Contains(replace, name)
	})
}

// ErrReplacedKept reports a copy that landed while what it replaced could not
// be removed. The new entries are in place; the error names the folder that
// still holds the old ones.
var ErrReplacedKept = errors.New("the copy finished, but what it replaced could not be removed")

// ErrChangedKept reports an entry a copy landed and could not take back when
// the copy was undone, because another program had written to it or worked
// inside it since. It is left where it landed, with that program's work.
var ErrChangedKept = errors.New("another program changed what the copy had already put in place, so it was left there")

// ErrNameClash reports two entries that have one name on this computer's disk
// (names that differ only by case on a disk that ignores case, for instance),
// so both cannot be kept.
var ErrNameClash = errors.New("two entries have the same name on this computer's disk")

// requireDistinctStaged checks that every name is an entry of the staging
// directory and that no two names are the same entry there. The staging
// directory is inside the destination, so names it cannot tell apart are
// names the destination cannot tell apart either.
func requireDistinctStaged(stagingDir string, names []string) error {
	staged := make([]fs.FileInfo, 0, len(names))
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(stagingDir, name))
		if err != nil {
			return err
		}
		for earlier, other := range staged {
			if os.SameFile(other, info) {
				return fmt.Errorf("%w: %s and %s", ErrNameClash, names[earlier], name)
			}
		}
		staged = append(staged, info)
	}
	return nil
}

// committedEntry is one name a commit has started on.
type committedEntry struct {
	name string
	// replaced is where the entry that was at the destination waits, or "".
	replaced string
	// landed is the entry the commit placed at the destination, as identify
	// read it; nil until then.
	landed fs.FileInfo
	// contents is what the entry held below itself when it was staged; see
	// contentsOf.
	contents [sha256.Size]byte
}

// contentsOf sums up everything below path: each entry's place in the tree
// with its kind, permissions, size and modification time. Two readings agree
// only while nothing below has been added, removed or written to. A file has
// nothing below it. A move within a disk leaves all of this as it was, so the
// sum of a staged folder is still its sum once it has landed.
func contentsOf(path string) ([sha256.Size]byte, error) {
	sum := sha256.New()
	err := filepath.WalkDir(path, func(entryPath string, entry fs.DirEntry, err error) error {
		if err != nil || entryPath == path {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(path, entryPath)
		if err != nil {
			return err
		}
		fmt.Fprintf(sum, "%q %d %d %d\n", relative, info.Mode(), info.Size(), info.ModTime().UnixNano())
		return nil
	})
	var total [sha256.Size]byte
	copy(total[:], sum.Sum(nil))
	return total, err
}

// committer moves staged entries into a destination. It keeps every entry it
// replaces until all the new ones are in place, so a commit that cannot
// finish can put the destination back as it found it.
type committer struct {
	// move and removeAll are moveInto and os.RemoveAll outside tests.
	move      func(from, to string) (movedEntry, error)
	removeAll func(path string) error

	stagingDir     string
	destinationDir string
	// replace are the names that may take the place of an entry already there.
	replace []string
	// setAside holds the replaced entries, each in a folder of its own so they
	// keep their names; "" until the first entry is replaced.
	setAside string
	entries  []committedEntry
	// spellings are the destination's entries by the name its disk has for
	// them, read the first time an entry is replaced.
	spellings map[string]fs.DirEntry
}

// Commit moves the named staged entries into destinationDir and removes the
// staging directory. An entry already at the destination is replaced whole
// when its name is in replace; a name that is not refuses the commit with
// ErrDestinationExists and changes nothing. Either every entry lands or the
// destination is put back as it was: nothing is replaced for good until all
// the new entries are in place. Names that are one entry on this disk are
// refused with ErrNameClash before anything moves. On an error the staging
// directory is left for the caller to remove.
func Commit(stagingDir, destinationDir string, names, replace []string) error {
	return committer{move: moveInto, removeAll: os.RemoveAll}.commit(stagingDir, destinationDir, names, replace)
}

func (c committer) commit(stagingDir, destinationDir string, names, replace []string) error {
	c.stagingDir, c.destinationDir, c.replace = stagingDir, destinationDir, replace
	if err := requireDistinctStaged(stagingDir, names); err != nil {
		return err
	}
	existing, err := ExistingDestinations(destinationDir, Unagreed(names, replace))
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return fmt.Errorf("%w: %s", ErrDestinationExists, strings.Join(existing, ", "))
	}
	for _, name := range names {
		if err := c.place(name); err != nil {
			return errors.Join(err, c.putBack())
		}
	}
	// Every entry has landed. The staging folder is empty now; if it cannot be
	// removed here the caller still removes it.
	_ = c.removeAll(stagingDir)
	return c.clearAway()
}

// clearAway removes what the commit replaced. The new entries are in place by
// now, so a failure here undoes nothing: the error says the copy finished and
// names the folder that still holds the old entries.
func (c *committer) clearAway() error {
	if c.setAside == "" {
		return nil
	}
	if c.removeAll(c.setAside) == nil {
		return nil
	}
	// A folder that cannot be written to keeps its contents from being removed.
	makeFoldersWritable(c.setAside)
	if err := c.removeAll(c.setAside); err != nil {
		return fmt.Errorf("%w and is kept in %s: %w", ErrReplacedKept, c.setAside, err)
	}
	return nil
}

// makeFoldersWritable lets the owner list and change every folder under root,
// so that what they hold can be removed. Folders it cannot change are left.
func makeFoldersWritable(root string) {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
}

// place moves one staged entry to the destination, first setting aside an
// entry already there. What it did is recorded even when it fails part-way.
func (c *committer) place(name string) error {
	target := filepath.Join(c.destinationDir, name)
	exists, err := DestinationExists(c.destinationDir, name)
	if err != nil {
		return err
	}
	if exists && !slices.Contains(c.replace, name) {
		// It appeared after the check that the names were free.
		return fmt.Errorf("%w: %s", ErrDestinationExists, name)
	}
	staged := filepath.Join(c.stagingDir, name)
	// Read while the entry is still where nothing else writes.
	contents, err := contentsOf(staged)
	if err != nil {
		return err
	}
	c.entries = append(c.entries, committedEntry{name: name, contents: contents})
	entry := &c.entries[len(c.entries)-1]
	if exists {
		if entry.replaced, err = c.moveAside(target, name); err != nil {
			entry.replaced = ""
			return err
		}
	}
	moved, err := c.move(staged, target)
	if errors.Is(err, fs.ErrExist) {
		// It appeared after the look above. The move takes a free name only,
		// so it is still there.
		return fmt.Errorf("%w: %s", ErrDestinationExists, name)
	}
	if err != nil {
		return err
	}
	entry.landed = moved.placed
	return nil
}

// moveAside moves the entry at target out of the way and returns where it is.
func (c *committer) moveAside(target, name string) (string, error) {
	if c.setAside == "" {
		dir, err := os.MkdirTemp(c.destinationDir, ".luxury-yacht-replaced-*")
		if err != nil {
			return "", err
		}
		c.setAside = dir
	}
	holder, err := os.MkdirTemp(c.setAside, "*")
	if err != nil {
		return "", err
	}
	// Kept under its own spelling, so that it can be put back under it.
	kept := filepath.Join(holder, c.spelledAs(name))
	_, err = c.move(target, kept)
	return kept, err
}

// spelledAs returns the name the destination's disk has for the entry that
// name reaches. The two differ where the disk ignores case and the entry is
// spelled another way.
func (c *committer) spelledAs(name string) string {
	if c.spellings == nil {
		c.spellings = map[string]fs.DirEntry{}
		entries, _ := os.ReadDir(c.destinationDir)
		for _, entry := range entries {
			c.spellings[entry.Name()] = entry
		}
	}
	if _, exact := c.spellings[name]; exact {
		return name
	}
	reached, err := os.Lstat(filepath.Join(c.destinationDir, name))
	if err != nil {
		return name
	}
	var sameFile []string
	for spelling, entry := range c.spellings {
		if info, err := entry.Info(); err == nil && os.SameFile(info, reached) {
			sameFile = append(sameFile, spelling)
		}
	}
	return ownSpelling(name, sameFile)
}

// ownSpelling picks, among the destination's names for one file, the one that
// name reaches. A file can have unrelated names too (hard links), so only a
// name that differs by case is taken for it, or the single name there is.
// Failing both, the entry keeps the name it was asked for by.
func ownSpelling(name string, sameFile []string) string {
	for _, spelling := range sameFile {
		if strings.EqualFold(spelling, name) {
			return spelling
		}
	}
	if len(sameFile) == 1 {
		return sameFile[0]
	}
	return name
}

// putBack undoes a commit that could not finish, newest entry first, and
// reports every entry it could not undo. An entry that was replaced and cannot
// be put back stays in the set-aside folder, which is then kept and named.
func (c *committer) putBack() error {
	var failures []error
	for _, entry := range slices.Backward(c.entries) {
		if err := c.restore(entry); err != nil {
			failures = append(failures, err)
		}
	}
	switch {
	case c.setAside == "":
		return errors.Join(failures...)
	case len(failures) > 0:
		return fmt.Errorf("what was being replaced is kept in %s: %w", c.setAside, errors.Join(failures...))
	}
	return c.removeAll(c.setAside)
}

// restore undoes one entry: the new entry goes back to the staging directory,
// then the one it replaced returns to the destination under its own spelling.
func (c *committer) restore(entry committedEntry) error {
	if entry.landed != nil {
		if err := c.takeBack(entry); err != nil {
			return err
		}
	}
	if entry.replaced == "" {
		return nil
	}
	_, err := c.move(entry.replaced, filepath.Join(c.destinationDir, filepath.Base(entry.replaced)))
	return err
}

// takeBack moves the entry this commit landed back into the staging
// directory, and only that entry, as it landed. The staging directory is
// deleted afterwards, so whatever another program has put under the name
// since is not the commit's to move: it is left where it is. So is the landed
// entry itself once another program has written to it or worked inside it,
// which the error then says (ErrChangedKept). A name is all a move can be
// given, so one that changes hands in the instant before the move is caught
// after it, where nothing else reaches: an entry that is not the landed one
// goes back.
func (c *committer) takeBack(entry committedEntry) error {
	target := filepath.Join(c.destinationDir, entry.name)
	there, err := identify(target)
	if err != nil || !os.SameFile(entry.landed, there) {
		// Removed or replaced by another program since it landed.
		return nil
	}
	if !sameEntry(entry.landed, there) || !entry.holdsWhatLanded(target) {
		return fmt.Errorf("%w: %s", ErrChangedKept, entry.name)
	}
	back := filepath.Join(c.stagingDir, entry.name)
	moved, err := c.move(target, back)
	if err != nil {
		return err
	}
	if sameEntry(entry.landed, moved.took) && arrived(back, moved) && entry.holdsWhatLanded(back) {
		return nil
	}
	if _, err := c.move(back, target); err == nil {
		return nil
	}
	// Its name was taken again meanwhile. It is kept beside what was replaced,
	// in the folder the error names.
	kept, err := c.moveAside(back, entry.name)
	if err != nil {
		return fmt.Errorf("%s belongs to another program and is left in %s: %w", entry.name, c.stagingDir, err)
	}
	return fmt.Errorf("%s was put there by another program while the copy was undone; it is kept at %s", entry.name, kept)
}

// holdsWhatLanded reports whether everything below path is still what the
// entry held when it was staged.
func (entry committedEntry) holdsWhatLanded(path string) bool {
	contents, err := contentsOf(path)
	return err == nil && contents == entry.contents
}

// movedEntry is what a move did: the entry it took from the old name and the
// entry now under the new one, each as identify reads one. They are one and
// the same unless the disk made the move a copy.
type movedEntry struct {
	took   fs.FileInfo
	placed fs.FileInfo
}

// arrived reports whether the entry now at path is the one the move says it
// placed there. A move reads what it takes just before taking it; this is the
// look afterwards, at a path nothing else writes to.
func arrived(path string, moved movedEntry) bool {
	there, err := identify(path)
	return err == nil && sameEntry(moved.placed, there)
}

// identify reads which entry a path names right now: the file or folder
// itself, which stays what it is when it is renamed.
func identify(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	// Windows reads what tells one file from another on first use, by path.
	// Read it now, while the path still names this entry.
	os.SameFile(info, info)
	return info, nil
}

// sameEntry reports whether what a name holds now is an entry read earlier,
// untouched since. The disk's number for a file can be given to a new file
// once the old one is gone, so the size, mode and time must agree as well. An
// entry another program has written to is no longer the one that was read.
func sameEntry(read, now fs.FileInfo) bool {
	return os.SameFile(read, now) &&
		read.Mode() == now.Mode() &&
		read.Size() == now.Size() &&
		read.ModTime().Equal(now.ModTime())
}
