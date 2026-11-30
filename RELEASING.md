# Releasing

Immutable releases are enabled for this repository. A published release, its
tag and its assets can never be changed, so **never create a release by hand**
in the GitHub UI.

## Steps

1. Run the [Create tag](https://github.com/prometheus-community/windows_exporter/actions/workflows/tag.yml)
   workflow on `main` with the new tag, for example `v1.2.3`,
   `v1.2.3-beta.1` or `v1.2.3-rc.1`. Pushing the same `v*` tag from a local
   clone works too.
2. Wait for the [CI run](https://github.com/prometheus-community/windows_exporter/actions/workflows/ci.yml)
   of that tag. It builds and signs the binaries, pushes the container images
   and creates a **draft** release with generated notes. Tags with a suffix
   such as `-beta.1` become pre-releases.
3. With SignPath signing on, approve the signing request in the SignPath
   portal while the run waits.
4. Review the draft release and publish it.

## Signing

The repository variable `SIGNPATH_ENABLED` selects the signer: `true` uses
SignPath, anything else the self-signed certificate
([`installer/codesign.cer`](installer/codesign.cer), secrets `CODE_SIGN_KEY`
and `CODE_SIGN_PASSWORD`).

## If something fails

Fix the problem and re-run the failed jobs of the same CI run while the
release is still a draft. Once a release is published, do not rebuild its tag;
release a new version instead.

Details for changing the release workflow are in
[CONTRIBUTING.md](CONTRIBUTING.md#installer-and-releases).
