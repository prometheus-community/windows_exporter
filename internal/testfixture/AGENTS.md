# Test fixtures

- `Run` records or replays every data source of a collector test in one JSON
  file with a section per source. Replay must never read from the host: a
  supported source without a section replays no data, so the test fails
  instead of reading live values. MI queries through
  `mi.Session.Query` replay through `internal/mi/mitest`; `QueryFunc` and
  `QueryUnmarshal` fail instead. Functions of
  `internal/headers` replay if they use `apihook.Call`, so far only `dhcpsapi`;
  the other bindings still read the host. Hook the exported function that
  returns Go values, not the DLL call, and hook the package's `Load` too, or
  the replay fails on a host without the DLL.
- `Run` swaps process-wide implementations and calls `t.Setenv`, so a test
  that calls `t.Parallel` panics. While a fixture replays or records,
  `testutils.TestCollector` treats the collector as required, so missing
  data fails instead of skipping, and a skipped recording fails.
- With `WINDOWS_EXPORTER_UPDATE_FIXTURES=1` (any `strconv.ParseBool` true
  value), `Run` runs the body in a "record" subtest and then a "replay"
  subtest against the new file, so a recording that does not reproduce the
  golden metrics fails right away.
- To add a source: give it a seam that records and replays (see
  `internal/pdh/pdhtest`), a field in `file`, and the install and write steps
  in `replay` and `record`. Record decoded Go values, not native pointers or
  handles, and keep a per-call index where a source is read repeatedly.
- `testutils.RequireGolden` stores the gathered metrics next to the fixture
  while recording and compares them otherwise; it fails outside `Run`. Files
  passed to `WriteWithFixture` are written with the fixture, after the record
  subtest passed, so a failed recording changes no file.
- A replay still reads the host for `osversion.Build()` (`perfdata_min_build`)
  and `QueryPerformanceFrequency`. The latter only for a `PERF_AVERAGE_TIMER`
  counter whose time base the recording could not read, not even after the
  first collection. Keep such counters out of goldens or record them where the
  time base is available.
