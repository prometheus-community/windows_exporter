# Verifying releases

The commands on this page need the [GitHub CLI](https://cli.github.com/), signed in with `gh auth login`.

## Executables and installers

GitHub adds a [release attestation](https://docs.github.com/en/code-security/concepts/supply-chain-security/immutable-releases)
to each release since 0.32.0. It shows that a file is an unchanged asset of that release, and
from which tag and commit the release is:

```shell
gh release verify-asset v<version> windows_exporter-<version>-amd64.msi --repo prometheus-community/windows_exporter
```

## Container images

Images carry a [build provenance attestation](https://docs.github.com/en/actions/concepts/security/artifact-attestations).
It shows that the CI workflow of this repository built the image, and from which tag and commit.
Images up to 0.32.2 have none.

```shell
gh attestation verify oci://ghcr.io/prometheus-community/windows-exporter:<version> --repo prometheus-community/windows_exporter --signer-workflow prometheus-community/windows_exporter/.github/workflows/ci.yml --source-ref refs/tags/v<version>
```

Images on Docker Hub and quay.io have the same digest and verify the same way.
Without `--source-ref`, the command also accepts images built from a branch.
