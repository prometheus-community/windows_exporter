# Releasing

Immutable releases are enabled for this repository. A published release, its
tag and its assets can never be changed, so **never create a release by hand**
in the GitHub UI.

There are two ways to start a release:

- **Merge the release pull request.** This is the preferred way to release a
  final version from `main`. Follow the steps below.
- **Run the Create tag workflow.** Use it for
  [prereleases and release branches](#prereleases-and-release-branches), and for
  the final version that follows a prerelease.

## Steps

1. Merge the release pull request `chore(release): vX.Y.Z`.
   [semrel](https://www.semrel.io/guide/release-pr/) opens it and updates it
   after every CI run on `main` that passes. Select **Approve workflows to run**
   on it first, because GitHub holds back the checks of pull requests that a
   workflow opened. Keep the title: semrel recognizes the merged release by it.
   Merge only while no CI run on `main` is pending, or the version
   misses the latest changes. The next CI run on `main` that passes tags
   the merged commit and starts CI on the tag.
2. Wait for the [CI run](https://github.com/prometheus-community/windows_exporter/actions/workflows/ci.yml)
   of that tag. It builds and signs the binaries, **pushes the container
   images** and creates a **draft** release with generated notes. The images
   are public before the draft is published.
3. With SignPath signing on, approve the signing request in the SignPath
   portal. The run waits for it up to about 6 hours.
4. Review the draft release and publish it.

## Version

`.semrel.yaml` maps the type in a pull request title to the next version:

| Title | Next version |
|---|---|
| `feat(cpu): ...` | minor |
| `fix(cpu): ...`, `revert(cpu): ...` | patch |
| `feat(cpu)!: ...` or any other type with `!` (breaking change) | minor before 1.0.0, then major |
| `docs`, `ci`, `chore` without `!` | no release |

To change the next version before the release, merge a pull request with a
matching title. The release pull request lists the features, fixes and
breaking changes since the last release and changes no files. The notes of the
GitHub release are generated from the pull request labels.

## Prereleases and release branches

semrel only releases final versions from `main`. For a prerelease such as
`v1.2.3-rc.0`, or a patch version from a release branch, run the
[Create tag](https://github.com/prometheus-community/windows_exporter/actions/workflows/tag.yml)
workflow on `main` or a release branch such as `0.32` with the new tag. It
refuses any other branch. Alternatively, push a `v*` tag on the release commit.
Allowed forms are `v1.2.3`, `v1.2.3-alpha.N`, `v1.2.3-beta.N` (N up to 99) and
`v1.2.3-rc.N` (N up to 899); tags with a suffix become prereleases. Then
continue with step 2.

After a prerelease on `main`, create the tag of its final version with that
workflow too. semrel counts from the prerelease and would skip that version.

semrel only counts the tags on `main`. If a release branch already used the next
version, the `semrel` job fails. Merge a pull request titled `feat: ...` on
`main` to continue with the next minor version.

## Signing

The repository variable `SIGNPATH_ENABLED` selects the signer: `true` uses
SignPath, anything else the self-signed certificate
([`installer/codesign.cer`](installer/codesign.cer), secrets `CODE_SIGN_KEY`
and `CODE_SIGN_PASSWORD`). The SignPath settings are described in
[CONTRIBUTING.md](CONTRIBUTING.md#installer-and-releases).

## If something fails

- A failure that needs no code change (a flaky job, a missed or rejected
  SignPath approval, a missing secret): re-run the failed jobs of the same CI
  run. A re-run replaces the assets of its draft.
- The tag exists, but CI did not start on it: run the CI workflow on that tag by
  hand.
- A failure that needs a code change: a re-run builds the old commit again,
  so merge the fix and release a new version, such as the next `-rc.N` or
  patch version.
- Once a release is published, its tag can no longer be moved or deleted, and
  CI refuses to rebuild it. Release a new version instead.

### Disaster recovery

Until the release is published, its tag is not locked. If a version must not
be skipped, merge the fix first and wait until CI on `main` has finished. Then
delete the draft release and the tag, and create the tag again on the fixed
commit with the Create tag workflow before anything else is merged. Without the
tag, the next CI run on `main` would tag the old release commit again. The new CI run overwrites the container images
already pushed for that version.
