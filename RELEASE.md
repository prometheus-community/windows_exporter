# Releasing

Immutable releases are enabled for this repository. A published release, its
tag and its assets can never be changed, so **never create a release by hand**
in the GitHub UI.

## Steps

1. Run the [Create tag](https://github.com/prometheus-community/windows_exporter/actions/workflows/tag.yml)
   workflow on `main` (or a release branch such as `0.32`) with the new tag. It
   refuses any other branch. Alternatively, push a `v*` tag on the release
   commit. Allowed forms are `v1.2.3`, `v1.2.3-alpha.N`, `v1.2.3-beta.N` (N up
   to 99) and `v1.2.3-rc.N` (N up to 899); tags with a suffix become
   prereleases.
2. Wait for the [CI run](https://github.com/prometheus-community/windows_exporter/actions/workflows/ci.yml)
   of that tag. It builds and signs the binaries, **pushes the container
   images** and creates a **draft** release with generated notes. The images
   are public before the draft is published.
3. With SignPath signing on, approve the signing request in the SignPath
   portal. The run waits for it up to about 6 hours.
4. Review the draft release and publish it.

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
- A failure that needs a code change: a re-run builds the old commit again,
  so merge the fix and release a new version, such as the next `-rc.N` or
  patch version.
- Once a release is published, its tag can no longer be moved or deleted, and
  CI refuses to rebuild it. Release a new version instead.

### Disaster recovery

Until the release is published, its tag is not locked. If a version must not
be skipped, delete the draft release and the tag, merge the fix and create the
tag again on the fixed commit. The new CI run overwrites the container images
already pushed for that version.
