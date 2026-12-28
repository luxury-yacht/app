# Application Updates

Wails v3 downloads, verifies, stages, replaces, and relaunches. Luxury Yacht owns
release discovery, eligibility, consent, process lifecycle, recovery, and publication.
The website hosts manual recovery guidance only, never discovery or payloads.

Code: `backend/update_*.go`, `backend/internal/appupdates`,
`internal/{updateidentity,updatestate,updatetemp,windowsinstall}`,
`cmd/project/*release*.go`, `.github/workflows/release.yml`.

## Runtime and user contract

- One `UpdateCoordinator` per process checks at startup and every six hours. All
  windows show the same snapshot. Snapshots can arrive out of order, so consumers keep
  the highest `revision`.
- Checks only discover. **Download Update** is consent to download and stage one known
  version. **Restart to Update** is separate consent to quit, replace, and relaunch. No
  updater window, background download, or forced restart.
- About is the only surface for notes, progress, failures, and recovery. The header chip
  is a label that opens it. Both read `updatePresentation.ts`, so they cannot disagree.
- Stable builds accept only newer stable releases. Beta builds accept newer beta or
  stable ones. Skip hides one exact version from automatic checks; a manual check may
  show it.

## Installation eligibility

Finding a release and installing it are separate capabilities.

| Installation | Check | Self-update | Evidence, or what is offered instead |
| --- | --- | --- | --- |
| macOS app bundle directly in `/Applications` or `~/Applications` | Yes | When the volume and the bundle's parent are writable | Otherwise the authenticated download |
| Windows, per-user | Yes | Yes | Valid adjacent marker (`nsis`, `user`) |
| Windows, all-users | Yes | No | Exact HKLM registration (64-bit view, naming the running executable and the `uninstall.exe` beside it) plus a machine marker; the registration alone only when no marker exists. Offers the download |
| Linux portable, per-user | Yes | When the target's parent supports create and rename | Valid adjacent marker (`portable`, `user`); otherwise the portable download |
| Linux DEB or RPM | Yes, with a valid package marker | No | Explains that the package manager owns it |
| Development, server, expired beta, invalid, or unknown | No | No | Offers downloads |

- On Windows and Linux, never infer ownership from a path or filename. The marker's schema,
  product, distribution, scope, and exact location decide (`internal/updateidentity`).
  macOS has no marker, so the location above is the evidence.
- `luxuryYacht.updaterTargets` in `build/config.yml` is the only list of published
  targets. A build whose target is missing never checks, so it cannot fail repeatedly.

### Windows distribution

- There are two installers, per-user (recommended) and all-users. The package task
  builds once: the updater executable is a byte-for-byte copy of the installed binary.
- Automatic update never asks for elevation or changes scope. The per-user installer
  refuses to install over an all-users one, so changing scope means uninstalling first.
- After an update, startup clears the recorded attempt before it repairs the uninstall
  entry's version. The repair first checks the per-user marker and the HKCU registration,
  and refuses on a mismatch. All-users metadata stays with its installer.

### Linux distributions

- One binary per architecture feeds DEB, RPM, the portable installer, and the updater
  archive. A package marker never makes an executable replaceable.
- The portable installer needs no elevation and checks an existing install by its
  marker, never by comparing bytes.
- Desktop entry and icon use `org.wails.luxury_yacht`, the ID Wails derives from the app
  name. Keep them aligned on a rename or Wails upgrade, or Wayland docks lose the icon.
- Uninstall removes only the installation it verified. It deletes the updater temp root
  only when the root's marker names this product and user and every entry is updater
  staging or a helper log.
- `-updater.tar.gz` holds only the executable and is the only Linux update payload. The
  suffix keeps it apart from the portable installer.

## Release and trust contract

- A public GitHub Release is the whole update unit: manual installers, updater payloads,
  and exactly one `updater.json` with the version, channel, and each payload's URL, name,
  size, SHA-512 digest, and Ed25519ph signature. **Only payload digests are signed.** The
  manifest's other fields are only as trustworthy as the GitHub release.
- The app picks a release, then reads that release's `updater.json` from its public
  download URL. Payloads use the public URL too, because the API URL Wails exposes is
  not the one the manifest names.
- Any missing, duplicate, oversized, malformed, or mismatched metadata fails closed.
  Wails verifies the payload against the manifest and the embedded public key.
- Release tooling takes targets from `build/config.yml` and exact payload names. It
  rejects globs, directories, installers in place of payloads, and duplicates.
- Publish only through a draft: build, validate, sign, and verify everything, upload to
  a draft, then make it public in one final edit.
- Never overwrite a release automatically. A failed publish leaves a draft for an
  operator to repair or delete before rerunning everything.
- A manual **Release** run is a dry run unless **Create GitHub release** is checked. Only
  a dry run may skip tests or platforms.
- Local check with a complete `artifacts/`:
  `RELEASE_DRY_RUN=true mise exec -- wails3 task release:app`.

Before a stable rollout, drill the failed-draft recovery against a disposable repository
that your `gh` account can create and delete releases in. It refuses
`luxury-yacht/app`:

```sh
RELEASE_DRAFT_DRILL_REPOSITORY=owner/disposable-repository \
RELEASE_DRAFT_DRILL_CONFIRM=create-and-delete-disposable-draft \
mise exec -- wails3 task release:failed-draft-drill
```

## Staging, restart, and recovery

- `internal/updatetemp` creates and validates a private per-user temp root before any
  Wails or child process starts. Unix requires the current user and owner-only
  permissions. Windows creates it with a user-only access list, and rejects a reused path
  that another account or a group owns.
- Wails stages beside the install target, so its swap is a rename on one filesystem.
  Only an installation that can update itself stages or sweeps there. Records already
  there stay valid if it loses that permission.
- **Cleanup deletes only what is provably ours.** The orphan sweep never touches a
  recorded path. In the temp root it removes all other staging and helper logs. Beside the
  target, which can be shared as `/Applications` is, it removes only a `wails-update-*`
  directory whose single entry is this app's payload. Recorded staging goes once its
  update ends, and only from directly below the target's directory or the temp root.
- Save `PreparedUpdate` after verification and before showing "ready". Restart turns it
  into an `UpdateAttempt` in one step, then the helper takes over.
- `ServiceShutdown` cancels work and removes staging that is not part of an attempt.
- At the next launch, the target version means success and the source version means the
  helper restored the old app. Any other version means another install replaced it, so
  the record is cleared without a failure.
- Reconciling consumes the attempt, so act on its outcome even when a later step fails.
  That launch disables installation, and the next one retries the cleanup.
- A defect found after launch is fixed by a higher signed version or a manual installer,
  never by a downgrade.

## Factory Reset

Orchestration: [application lifecycle](../architecture/application-lifecycle.md#factory-reset).

- `UpdateCoordinator` resets live and saved updater state. Its paths are validated
  before deletion and never listed as raw paths in the static manifest.
- Reset cancels a running check or download first. It is refused during a restart
  handoff, because that is recovery state.
- It tries every artifact, keeps failures for a retry, and deletes the state file last.
  Repeating it is safe.
- If startup rejected the temp root, updates stay off and reset leaves that path alone.

## Signing keys

- Commit only the public key. The private key is an unencrypted PEM in the protected
  `UPDATER_PRIVATE_KEY_PEM` secret, reaches only the release runner's temp directory, is
  never logged, and is deleted after signing. A dry run that builds every platform signs
  with it too, and keeps the result as `prepared-release-assets`.
- Wails accepts one public key. To rotate: ship a release signed by the old key that
  embeds the new one, wait for adoption, then sign with the new key. Clients that miss
  it need a manual installer.
- On suspected compromise, stop publishing. Never rely on a transition that the
  compromised key signs.

## Validation

Prove channel selection, fail-closed manifests, consent boundaries, eligibility per
platform, shutdown and restart order, recovery, signature verification,
draft-before-public order, and an installed-app smoke test for every enabled platform
and architecture. CI drills both Windows installers
(`build/windows/package-drill.ps1`).
