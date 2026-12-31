# Contributing

windows_exporter uses GitHub to manage reviews of pull requests.

These guidelines apply to everyone, whether a change is written by hand or with
the help of AI tools. AI agents read the same rules through
[AGENTS.md](AGENTS.md); see also [AI Guidance](#ai-guidance).

* If you are a new contributor see: [Steps to Contribute](#steps-to-contribute)

* If you have a trivial fix or improvement, go ahead and create a pull request,
  addressing (with `@...`) a suitable maintainer of this repository (see
  [MAINTAINERS.md](MAINTAINERS.md)) in the description of the pull request.

* If you plan to do something more involved, first discuss your ideas
  as a [GitHub issue](https://github.com/prometheus-community/windows_exporter/issues).
  This will avoid unnecessary work and surely give you and us a good deal
  of inspiration. New collectors need discussion with maintainers first and
  are unlikely to be accepted: prefer the configurable `performancecounter`
  collector where it can provide the requested metrics.

* Relevant coding style guidelines are the [Go Code Review
  Comments](https://code.google.com/p/go-wiki/wiki/CodeReviewComments)
  and the _Formatting and style_ section of Peter Bourgon's [Go: Best
  Practices for Production
  Environments](https://peter.bourgon.org/go-in-production/#formatting-and-style).
  gofmt and [golangci-lint](https://github.com/golangci/golangci-lint) are your friends.

* Be sure to [sign off your work](#sign-off-your-work).

## Sign off your work

The [Developer Certificate of Origin](https://developercertificate.org/) (DCO)
certifies that you wrote or otherwise have the right to submit the code you
contribute. Every commit needs a `Signed-off-by` line with your name and email,
matching the commit author. `git commit -s` adds it. The
[DCO check](https://github.com/apps/dco) fails a pull request with an unsigned
commit.

## Steps to Contribute

Should you wish to work on an issue, please claim it first by commenting on the GitHub issue that you want to work on it. This is to prevent duplicated efforts from contributors on the same issue.
For quickly compiling and testing your changes do:

```bash
# For building.
go build -o windows_exporter.exe ./cmd/windows_exporter/
./windows_exporter.exe

# For testing.
make test         # Make sure all the tests pass before you commit and push :)
```

To run a collection of Go linters through [`golangci-lint`](https://github.com/golangci/golangci-lint), do:
```bash
make lint
```

If it reports an issue and you think that the warning needs to be disregarded or is a false-positive, you can add a special comment `//nolint:linter1[,linter2,...]` before the offending line. Use this sparingly though, fixing the code to comply with the linter's recommendation is in general the preferred course of action. See [this section of the golangci-lint documentation](https://golangci-lint.run/usage/false-positives/#nolint-directive) for more information.

All our issues are regularly tagged so that you can also filter down the issues involving the components you want to work on. For our labeling policy refer [the wiki page](https://github.com/prometheus/prometheus/wiki/Label-Names-and-Descriptions).

## Development and checks

Use the Go version specified in [`go.mod`](go.mod) and the linter version pinned
in [`Makefile`](Makefile). Do not change versions to work around a local tooling
problem. Follow [`.golangci.yaml`](.golangci.yaml), [`.editorconfig`](.editorconfig)
and [`.gitattributes`](.gitattributes); keep LF line endings and the existing
license headers (`SPDX-License-Identifier: MIT`, enforced by `goheader`).
Use structured `slog` attributes and the existing Windows API wrappers (`golang.org/x/sys/windows`, `NewLazySystemDLL`). `LazyProc.Call`
panics for a missing export: add every proc a binding calls without its own
`Find` check to the package's `lazyproc.Once` list, and call the package's
`Load` in the `Build` of each collector that uses it. New calls that run on
every scrape use `syscall.SyscallN(proc.Addr(), ...)` instead of `proc.Call`:
the variadic `Call` moves the values its pointer arguments point to onto the
heap, `SyscallN` keeps them on the stack. Some bindings, e.g. dhcpsapi and
clusapi, still use `Call`. Before slicing a buffer by an element count that Windows
returned, check the count with `win32.SliceBuffer` or `win32.CheckBuffer`. If a header precedes the
elements, define a struct with a method that returns them, like `mibTable` in iphlpapi. Mirrors of native structs
that MI or COM read by offset need `unsafe.Sizeof`/`Offsetof` checks, see
[`internal/mi/layout.go`](internal/mi/layout.go).

Before committing, run the repository checks from its root:

```sh
make fmt
make lint
make test
```

If GNU Make is unavailable on Windows, use the equivalent commands from the
current Makefile. Its current formatter and linter commands are:

```powershell
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 fmt
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...
go test ./...
```

Release builds apply a `go build -overlay` from
[`tools/go-overlay`](tools/go-overlay/main.go) that removes the 32 MiB FIPS
140-3 entropy buffer Go links into every binary (golang/go#81956). It is pinned
to the checksum of the patched standard library file, so a Go update that
changes that file fails the build job until the overlay is refreshed or, once Go
fixes the issue, removed. Plain `go build` and `make build` do not apply it.

For collector or concurrency changes, also run the affected packages natively
on Windows with `go test -race -count=1 -timeout=10m <packages>`. Add regression
tests for behavior changes and benchmarks for performance improvements. Check
actual emitted metric values, types and labels through registry gathering;
configuration or struct assertions alone do not prove publication is correct.

Write invisible or non-ASCII whitespace in source and test data as Go escapes
(`\u00a0`, `\u3000`, `\u200b`), never as literal characters. Renovate warns about
hidden Unicode on `main`, and literals are hard to review.

Keep [`README.md`](README.md), or `README-containers.md` once it exists, at
most 25000 bytes: after a merge,
[`container_description.yml`](.github/workflows/container_description.yml)
pushes it to Docker Hub, which rejects anything larger. The super-linter job
checks the size. Put longer topics in a page under [`docs`](docs) and link it.

Read [`docs/ci-testing.md`](docs/ci-testing.md) before changing fixtures or test
skip rules. `WINDOWS_EXPORTER_TEST_COLLECTORS` lists collectors provisioned by CI;
their failures must fail tests. Optional roles may be absent locally. Report
skipped coverage and checks blocked by missing tools, permissions, services or
network access in the PR. Do not claim that cross-compilation or a fixture test
exercised a live Windows role.

## Collector implementation rules

- Preserve metric names, label sets, types, units, defaults and configuration
  compatibility unless the change intentionally updates that contract. Update
  the corresponding collector documentation and affected queries together.
  Replace published metrics with a hard rename: do not keep deprecated copies
  or aliases, and list the change in the upgrade guide of the next release,
  [`docs/upgrade/<version>.md`](docs/upgrade). For 0.32, a test in
  `internal/metriccontract` generates the compatibility recording rules
  `docs/upgrade/0.32.prom` from the rename and instance label tables of
  `docs/upgrade/0.32.md`; regenerate them with
  `UPDATE_COMPATIBILITY_RULES=1 go test ./internal/metriccontract/`.
- Name metrics after the Prometheus conventions: publish base units (seconds,
  bytes, hertz, ratios from 0 to 1) and put the unit in the name (`_seconds`,
  `_bytes`, `_hertz`, `_ratio`), never `_mhz`, `_percent`, `_minutes`,
  `_milliseconds`, `_microseconds`, `_kb` or an `_in_<unit>` infix. Convert
  Windows values explicitly (MHz, percent, KiB, ms). Counters end in `_total`;
  gauges never do. List renamed metrics in the upgrade guide.
- Name the label that identifies a PDH or WMI instance after the entity it
  identifies: `service`, `process`, `queue`, `disk`, `volume`, `nic`, `core`,
  `vm`, `site`, `app`, `database`, `node`, `resource`, `resource_group`,
  `cluster`, `network`, `pool`, `virtual_disk`, `connection`, `folder` and so
  on. Never use the generic `name`, and never `instance`: it collides with the
  target label that Prometheus adds. Reuse the key that other collectors use for
  the same concept. Descriptive attributes of an info metric (for example the
  processor model in `windows_cpu_info{name}`) are not instance keys.
- Determine metric types per counter, using `pdh.Collector.MetricType` where
  appropriate. Raw PDH values can be cumulative numerators, ticks or counts,
  even when the Windows counter name says average, percentage or seconds.
  Convert units explicitly; expose the base/operation count needed for ratios.
  With `pdh.CounterTypeRaw`, `internal/pdh` converts the time types to seconds:
  the 100 ns timers and `PERF_COUNTER_100NS_QUEUELEN_TYPE` by dividing by
  `pdh.TicksPerSecond`, and `PERF_AVERAGE_TIMER` by dividing by the counter's
  own time base (its `,secondvalue` stays the operation count). Don't scale
  these again in a collector.
  Never publish an invalid sample as zero: that can look like a counter reset.
- Keep the typed PDH collectors and `perfdata` tags. `internal/pdh` passes
  instance names through unchanged, so a `#N` in a name always comes from
  Windows (IIS recycling, `Ethernet#2`). Some objects report one name several
  times per sample (`Process`, `.NET CLR *`, Exchange ADAccess processes,
  Hyper-V objects keyed by user-chosen VM or switch names). Rows without an
  `Occurrence int` field get only the first valid instance of a name, and pdh
  logs a warning once. Any object keyed by names users or applications choose
  can repeat them: declare the field there and choose the label value,
  usually with `pdh.SuffixDuplicates`. Those suffixes are not stable
  identities. Do not remove every name ending in `_Total`: legitimate process and database
  names can use that suffix. Use the shared aggregate-instance policy.
  `pdh.Collector.Collect` reuses the backing array of its destination slice
  and `Row.Values`; do not keep rows, sub-slices or pointers into it across
  scrapes.
- PDH collectors add counters by English path. On a Windows installation
  without en-US resources, the 009 name table holds localized names for v2
  (manifest-based) counter sets such as `SMB Server Shares` or `HTTP Service`;
  `internal/pdh/localized.go` then maps the English names through the v2
  registration API. Classic (v1) sets such as `Processor` are not affected.
- Keep `Build`, `Collect` and `Close` serialized for each collector instance.
  Filtered `WithCollectors` views share execution state and do not own shutdown;
  the original `Collection` owns collectors and MI resources. A timed-out call
  may still be running: prevent overlap, drain late metrics and do not free its
  resources while it runs. Honor the supplied scrape budget in blocking APIs.
  The collection reuses a collector's metrics channel for every call, so
  `Collect` must not send after it returned, for example from a goroutine it
  doesn't wait for: the metric would show up in the next scrape.
  `Build` has no budget: bound its MI probe queries with `mi.BuildQueryTimeout`.
  A non-positive MI query timeout selects `mi.DefaultQueryTimeout` (5s), which
  is too short for slow providers.
- Collectors that reuse metrics or label pairs between scrapes keep an
  `internal/metriccache` or `internal/labelcache` field and list it in
  `ScrapeCaches()` (`internal/scrapecache`). The collection resets these caches
  before `Build` and after `Close`, and begins a scrape before and ends it after
  each `Collect`; `Collect` gets it with `Scrape()`. Do not call `Begin`,
  `Commit` or `Reset` in collectors. A direct `Collect` call, as in most tests,
  runs without the caches; use `testutils.Collect` or `scrapecache.Begin` to
  test the cached path.
- Release resources after partial initialization and on error paths. PDH
  constructors release what they opened and return a nil collector or query
  with an error, so close only what was returned without one; `Close` is
  nil-safe (see [`internal/pdh/AGENTS.md`](internal/pdh/AGENTS.md)).
  Sub-collector cleanup closures must read the initialized field when
  called; method values captured before initialization can retain nil receivers.
  Stop background workers before releasing the resources they use, and recover
  panics inside the goroutine that can panic.
- Inspect every independent cause in joined errors. An expected no-data or
  unsupported-subsystem error must not hide an unrelated failure. Preserve valid
  metrics from successful parts of a scrape and the existing child-success
  metrics for collectors with sub-collectors.
- Match native function signatures, struct layouts and buffer-size units to the
  Windows API contract. Query required buffer sizes safely and retry when they
  grow. Distinguish bytes from UTF-16 characters, signed integers from bit
  patterns, and MI NULL values from populated unions. Respect borrowed/owned
  pointers, allocator-specific cleanup and COM thread initialization; use the
  native COM helpers rather than restoring the removed `go-ole` dependency.
  Run COM calls on an `ole.Worker` or another long-lived COM thread that
  `Build` starts and `Close` stops; initializing and uninitializing COM per
  scrape unloads in-process COM servers each time. A COM call cannot be
  interrupted: if `Collect` waits for one, wait without a deadline of its own
  (`ole.Do` with `context.Background()`), so that the collection's busy-skip
  handles a hung call instead of every later scrape queueing behind it.
- A collector's `Close` waits at most 3 seconds (`closeTimeout`) for its own
  workers, below the 5 seconds the collection gives all collectors to close.
  Document what a worker still running after that does with its resources.
- Keep CLI and YAML validation consistent. Reject unknown fields, unsupported
  sub-collector names and invalid values; preserve CLI precedence and repeated
  flag/list behavior. Changes to config shapes also need schema, flag parsing
  and documentation updates. A collector is registered once, in the
  `registrations` table of `pkg/collector/map.go`, with a `Config` field whose
  YAML key is the collector name and a `docs/collector.<name>.md`;
  `TestRegistrations` checks that they agree. The configuration file schema in
  `internal/config` only checks keys: the flags parse and validate the values.
  Register include/exclude expression flags with `utils.RegexpFlag`, which
  anchors the expression, stores the compiled `*regexp.Regexp` in the config
  and names the flag in parse errors; use `utils.IsMatchAll`/`IsMatchNone` to
  detect unfiltered defaults.
- For textfiles, keep HELP/type metadata consistent across files and preserve
  unrelated valid series when reporting duplicates or parse failures. Publish
  producer output by replacing a temporary file in the same directory. File
  mtime indicates accepted input; a producer's last-success timestamp indicates
  data freshness. Use emitted exporter/collector signals in alert examples.

## Dashboards, rules and runbooks

Read [`contrib/mixin/README.md`](contrib/mixin/README.md) and
[`contrib/dashboard/README.md`](contrib/dashboard/README.md) before editing monitoring artifacts.
Edit the Jsonnet/Grafonnet source under `contrib/mixin/dashboards`, including its
tab modules and shared builders, and regenerate `contrib/dashboard/windows-exporter-*.json`:
the full dashboard `windows-exporter-dashboard.json` and one dashboard per tab.
Do not hand-edit generated JSON. Tab dashboards keep only the variables their
panels reference, so reference variables as `$name` or `${name}`.
Gate every tab, row, panel and variable on the collectors it queries with
`on('<collector>')` (names from `_config.collectors`), and run
`jsonnet -J vendor tests/dashboard.test.jsonnet` to check the layout for several
collector selections.

From `contrib/mixin`, install the tools pinned in `mise.toml` with
`mise install`, then run `mise run fmt`, `mise run generate`,
`mise run check-dashboards` and `mise run test`. Keep generated artifacts in
sync. The tests cover Jsonnet format, dashboard parity, promtool rules/tests,
offline pint lint, dashboard lint and runbook coverage.

The tasks are POSIX shell scripts (`set -eu`, `trap`, `mktemp`, `$(...)`) that
also call `rm`, `cp`, `diff`, `git` and, for `check-runbooks`, `python3`. On
Windows, mise runs inline tasks with `cmd /c` by default, so run them in WSL, or
from Git Bash with `MISE_WINDOWS_DEFAULT_INLINE_SHELL_ARGS="bash -c"` and Git's
`bash` (not `C:\Windows\System32\bash.exe`, which starts WSL) first on `PATH`.

Without mise, run the Jsonnet tools with `go run` at the versions pinned in
`mise.toml`, for example
`go run github.com/google/go-jsonnet/cmd/jsonnet@v0.22.0` (also `jsonnetfmt`
and `jsonnet-lint`) and
`go run github.com/jsonnet-bundler/jsonnet-bundler/cmd/jb@v0.6.0 install`. That
covers formatting, generation and the Jsonnet tests; promtool, pint and
dashboard-linter still need their release binaries, so report those checks as
skipped. A Windows checkout with `core.autocrlf` has CRLF sources, so compare
generated output with `diff --strip-trailing-cr`.

`go test ./internal/metriccontract/` checks that every `windows_` metric name
in the readme files, `docs/collector.*.md`, the runbooks, the mixin and the
dashboards is created by a collector; it reads the Go sources, so it also runs
on Linux. When documentation names a renamed or removed metric on purpose, add
it to `historicalReferences` in that test with the reason.

Preserve target/device labels, apply counter rates before aggregation, and
handle zero denominators. Keep optional-role alerts configurable and provide a
runbook for each alert. Check required collector availability and the Grafana
version documented by the dashboard.

## Installer and releases

To cut a release, follow [RELEASE.md](RELEASE.md). The notes below are for
changing the installer or the release workflow.

- The CI package job validates installer changes with
  [`tools/test-installer.ps1`](tools/test-installer.ps1), which installs the
  service for real. Never run it on a developer machine. Never upgrade from a
  0.31.x package there: its `taskkill /T` follows stale parent process IDs and
  can kill the runner agent, which fails the job with "The hosted runner lost
  communication with the server" and no logs.
- The default `config.yaml` is created by the `CreateConfigFile` custom action,
  not by a component, so Windows Installer never removes it. The package
  creates it only when not uninstalling and deletes it on a full uninstall
  (not an upgrade) only while it is still empty, so user configuration stays.
- The installer remembers its settings properties in
  `HKLM\SOFTWARE\prometheus-community\windows_exporter` (component `C_Settings`
  in [`installer/main.wxs`](installer/main.wxs)). `RegistrySearch` reads them
  into `REMEMBERED_*` and guarded `SetProperty` actions restore each one that
  is not on the command line, in the UI sequence and, unless the UI already
  did it (`SETTINGS_RESTORED`), in the execute sequence. Properties with a
  default (`LISTEN_PORT`, `CONFIG_FILE`) must not have a `Value` in the
  `Property` table, or nothing is ever restored: their defaults are set after
  the restore. A new settings property must be added to both `foreach` lists.
  Never remember `SERVICE_PASSWORD`.
- Never put a property that a user can set into the code of a PowerShell custom
  action. `KillProcess` reads the install folder from the remembered settings
  instead. Start programs by their full path below `[WindowsFolder]`.
- When a standard user repairs the package, Windows asks for administrator
  credentials only if the repair runs an elevated custom action
  ([KB5067315](https://support.microsoft.com/help/5067315)). Keep at least one
  that runs on every repair, currently `KillProcess` and
  `ConfigureServiceRecovery`.
- Release builds give the executable and the MSI a numeric four-part version
  computed in the CI build job (`output/FILE_VERSION`): the fourth field is N
  for `alpha.N`/`beta.N`, 100+N for `rc.N` and 1000 for the release, so MDM
  tools that compare file versions update from one beta to the next and to the
  final release. Windows Installer itself ignores the fourth field.
- A release is built once, by the CI run for its tag: a tag push, or the
  dispatch that the `semrel` job of CI or the Create tag workflow
  ([`tag.yml`](.github/workflows/tag.yml)) starts after creating the tag with
  `GITHUB_TOKEN`, which cannot trigger the push run itself. That run pushes the
  container images and creates a draft release with the same signed
  executables; a maintainer publishes it. Releases are immutable once
  published, so never upload assets after publishing, and never let a second
  run build the same tag. Start releases only by merging the release pull
  request, with that workflow or with a tag push, never by creating a release
  with a new tag in the GitHub UI. See [RELEASE.md](RELEASE.md).
- The next version comes from the pull request titles, see
  [RELEASE.md](RELEASE.md#version).
- The `docker` job attests the build provenance (`actions/attest`) of each pushed
  image by its digest. The release assets need no such step: GitHub attests the
  assets of an immutable release when it is published.
- The repository variable `SIGNPATH_ENABLED` selects the release signer. Set
  to `true`, releases are signed by SignPath as described below. Otherwise the
  package job of a `v*` tag build signs both executables and then both MSIs
  in place with the self-signed certificate ([`installer/codesign.cer`](installer/codesign.cer),
  secrets `CODE_SIGN_KEY` and `CODE_SIGN_PASSWORD`), so the MSI carries the
  signed executable. Both modes take the release executable from the MSI with
  the same script, and the self-signed mode accepts the untrusted root of that
  certificate only.
- Release signing with SignPath sends only the two MSIs. The installer artifact
  configuration in the SignPath portal (not in this repository) must deep-sign
  `windows_exporter.exe` inside each package before signing the package.
  [`installer/extract-executable.ps1`](installer/extract-executable.ps1) then
  takes the executable out of the signed MSI for the release assets and the
  container image, and the package job fails unless both files carry a valid
  signature from the same certificate. With the `test-signing` policy
  (`vars.SIGNPATH_SIGNING_POLICY_SLUG`) the root of that certificate is not
  trusted on the runner, so the job accepts an untrusted root, and nothing
  else, for that policy only. Builds without SignPath check that the
  extracted executable is the built one.
  It unpacks the cabinet with 7-Zip: `expand.exe` copies the WiX cabinet as a
  plain file, and the libarchive `tar.exe` of Windows fails on some of its LZX
  blocks.

## Dependency management

The Prometheus project uses [Go modules](https://golang.org/cmd/go/#hdr-Modules__module_versions__and_more) to manage dependencies on external packages.

To add or update a new dependency, use the `go get` command:

```bash
# Pick the latest tagged release.
go get example.com/some/module/pkg@latest

# Pick a specific version.
go get example.com/some/module/pkg@vX.Y.Z
```

Tidy up the `go.mod` and `go.sum` files:

```bash
# The GO111MODULE variable can be omitted when the code isn't located in GOPATH.
GO111MODULE=on go mod tidy
```

You have to commit the changes to `go.mod` and `go.sum` before submitting the pull request.

## Component notes

Many directories, for example most collectors under
[`internal/collector`](internal/collector), have an `AGENTS.md` with notes on
that component: PDH counter dumps with types and units, Windows API pitfalls
and debugging techniques. They are written for humans and AI agents alike.
Read the one for the area you change, and update it when a change establishes
a useful implementation detail or debugging technique. Background on the
source layout, debugging and live validation is in the root
[AGENTS.md](AGENTS.md).

## Pull Request Checklist

* Branch from the current upstream main branch and, if needed, rebase to the current main branch before submitting your pull request. If it doesn't merge cleanly with main you may be asked to rebase your changes.

* Commits should be as small as possible, while ensuring that each commit is correct independently (i.e., each commit should compile and pass tests).

* The PR title should be of the format `type(scope): what this PR does`, for example `feat(cpu): add support for thing`, `fix(logical_disk): skip offline disks` or `docs: fix typo`. The type is `feat` for new functionality, `fix` for corrected behavior, or one of `docs`, `ci`, `chore` and `revert`. The scope names the collector, the package or another area such as `mixin` or `installer`. Only `feat` and `fix` need one. Add `!` before the colon for a breaking change, such as `feat(cpu)!:`. The [next version](RELEASE.md#version) depends on the title.

* If your patch is not getting reviewed or you need a specific person to review it, you can @-reply a reviewer asking for a review in the pull request or a comment.

* Add tests relevant to the fixed bug or new feature.

* Preserve unrelated local changes; use a separate worktree when needed.

* Follow [`.github/PULL_REQUEST_TEMPLATE.md`](.github/PULL_REQUEST_TEMPLATE.md).
  The title format is checked by
  [`.github/workflows/pr-check.yaml`](.github/workflows/pr-check.yaml).
  Explain the problem, resulting behavior and validation, including any limits
  and skipped checks.

### Pull request labels

Before merging, maintainers apply at least one label from
[`.github/release.yml`](.github/release.yml). Contributors don't need to;
the required labels check stays red until a maintainer has labeled the PR.

- `💥 breaking-change`: breaking changes
- `✨ enhancement`: user-visible functionality
- `🐞 bug`: fixes
- `🛠️ dependencies`: dependency updates
- `📖 docs`: documentation
- `chore`: internal performance work, tests, CI, or maintenance

Add `💥 breaking-change` alongside any other applicable label.

## AI Guidance

Using AI tools to help write your PR is acceptable, but as the author, you are
responsible for understanding every change. If you used AI tools in preparing
your PR, you must disclose this in the description of your PR. For example,
including "This PR was written in part with the assistance of generative AI,"
in the PR description is sufficient.

Listing AI tooling as a co-author, co-signing commits using an AI tool, or
using the `Assisted-by`, `Co-developed-by` or similar commit trailer is not allowed.

The commit message or the PR description is the primary way in which you
communicate the intention of a pull request to maintainers and other
contributors.

Please do not use AI to generate the commit message, as it can often turn into
an unnecessary wall of text, with code-level details about the change, without
capturing original motivations for it. If such a description is raised, it
will be ignored for review until rectified.

Do not leave the first review of AI generated changes to the reviewers. Verify
the changes (code review, testing, etc.) before submitting your PR. Reviewers
may ask questions about your AI-assisted code, and if you cannot explain why a
change was made, the PR will be closed.

When responding to review comments, you must do so without relying on AI
tools. Reviewers want to engage directly with you, not with generated
responses. If you do not engage directly with reviewers, the PR will be closed.
