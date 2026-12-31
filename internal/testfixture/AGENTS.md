# Test fixtures

- `Run` records or replays every data source of a collector test in one JSON
  file with a section per source. Replay must never read from the host: a
  supported source without a section replays no data, so the test fails
  instead of reading live values. MI queries through
  `mi.Session.Query` replay through `internal/mi/mitest`; the other query
  functions fail instead. Functions of `internal/headers`
  replay if they use `apihook.Call`, so far `clusapi`, `cri`, `dhcpsapi`, `hcn`,
  `virtdisk`, parts of `hcs` and `sysinfoapi.GetComputerName`; the other
  bindings still read the host. A collector that calls Windows itself can hook
  its own function, as `container` does for job objects. Hook the exported function that returns Go
  values, not the DLL call, and hook the package's `Load` too, or the replay
  fails on a host without the DLL. Use `apihook.CallArg` for a function that is
  called for several paths or IDs, so the order of the calls does not matter.
- COM calls through the getters of `internal/ole` replay through
  `internal/ole/oletest`. A recording identifies a call by its vtable slot and
  its input, so changing a slot, or reading one more property, needs a new
  recording. A replay fails if a call was not recorded, also if the
  collector only logs the error, or if an object was not released exactly once. It cannot
  notice a wrong slot, only a recording on a real host can. A method with
  pointer arguments must not use `GetObjectArg`; use `Invoke` or add a getter
  that records the input. `oletest.ReplaceStrings` hides private names.
- A recording is a pair `<name>.json` and `<name>.prom` in `testdata`. The name
  is the Windows version of the host, e.g. `server2025`, or the value of
  `WINDOWS_EXPORTER_FIXTURE_NAME`. `Run` replays all pairs, so a collector can
  have one per Windows or role version. Keep other `.json` files out of the
  directory. After a change of the collector's metrics, run its
  test with `WINDOWS_EXPORTER_UPDATE_FIXTURES=metrics`: it rewrites every
  `.prom` file from the recorded data without reading Windows. Check the diff.
- `Run` swaps process-wide implementations and calls `t.Setenv`, so a test
  that calls `t.Parallel` panics. While a fixture replays or records,
  `testutils.TestCollector` treats the collector as required, so missing
  data fails instead of skipping, and a skipped recording fails.
- With `WINDOWS_EXPORTER_UPDATE_FIXTURES=1` (any `strconv.ParseBool` true
  value), `Run` runs the body in a "record" subtest and then replays all
  recordings with the new one, so a recording that does not reproduce the
  golden metrics fails right away.
- To add a source: give it a seam that records and replays (see
  `internal/pdh/pdhtest`), a field in `file`, and the install and write steps
  in `replay` and `record`. Record decoded Go values, not native pointers or
  handles, and keep a per-call index where a source is read repeatedly.
- `testutils.RequireGolden` stores the gathered metrics next to the fixture
  while recording and compares them otherwise; it fails outside `Run`. Files
  passed to `WriteWithFixture` are written with the fixture, after the record
  subtest passed, so a failed recording changes no file.
- If two queries of a collector read the same counter, a recording keeps only
  one of the two samples, and the replay that follows the recording can fail on
  that metric. Check that nothing else differs, then run the test once with
  `WINDOWS_EXPORTER_UPDATE_FIXTURES=metrics`.
- A recording has the build of its host as `osBuild`, and a replay reports it
  through `osversion.Build()`, so version-dependent metrics match. Older
  recordings lack it and replay with the build of the current host. Code that
  picks a structure layout by build must not run in a replay.
- A replay still reads the host for `QueryPerformanceFrequency`, but only for a
  `PERF_AVERAGE_TIMER` counter whose time base the recording could not read, not
  even after the first collection. Keep such counters out of goldens or record them where the
  time base is available.
