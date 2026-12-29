---
name: draft-release-notes
description: Generate release notes from git log since last tag, following [Keep a Changelog](https://keepachangelog.com) and project conventions
---

# Release Notes

Draft the unreleased notes in [pending.md](../../../docs/release/pending.md) from commits since
the last tag. The release inserts that file verbatim below its own heading and version lines, so
it holds only category sections and bullets: no version, date, or release heading.

`/draft-release-notes [<from-tag> [<to-ref>]]` defaults to the latest tag
(`git tag --sort=-v:refname | head -1`) through `HEAD`.

## Steps

1. **Read the current notes.** Compare `pending.md` with
   `git show <from-tag>:docs/release/pending.md`. If they are identical, they belong to the
   tagged release: start a fresh file. Otherwise the entries are unreleased: keep their
   wording and merge into them.
2. **Read commits** with `git log <range> --oneline`. When a message is unclear, read the
   change to find its user-visible effect.
3. **Sort** into `### Added`, `### Changed`, `### Deprecated`, `### Removed`, `### Fixed`, and
   `### Security`, in that order and only when a section has entries. Never leave out a
   deprecation, removal, or breaking change.
4. **Merge** each item into an existing area bullet, as a sub-bullet or tighter wording,
   before adding a new one.
5. **Write** the file and show the diff. If the update rewrites or removes existing
   unreleased entries, show the proposed file and wait for approval first, unless the
   maintainer asked for exactly that, such as "clean it up".

## Style

- **Write for users skimming what changed:** "Favorites save views with their filters", not
  "implement fav persistence layer with JSON serialization".
- **Lead with the feature or area:** "Rollback for Deployments, DaemonSets, and
  StatefulSets".
- **Group by area.** A plain lead bullet, not bold, names it, and two-space-indented sub-bullets give
  specifics, one short sentence each. Group related fixes under one bullet.
- **At most about four sub-bullets per area,** naming what a user can now do. A small feature is
  one line. In a bug-fix release keep every fix users can see, as a short sub-bullet under its
  area, and say in your reply what you left out.
- **One change, one entry.** Check that nothing is under both Changed and Fixed. Say when a
  number on screen will look different after the update.
- **Leave out** PR numbers, commit hashes, version bumps, internal changes with no
  user-visible effect, cosmetic details, and fixes to features that are new in the same
  unreleased notes.
