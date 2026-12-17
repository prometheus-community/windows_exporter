# Test fixtures

- `Use` records or replays every data source of a collector test in one JSON
  file with a section per source. Replay must never read from the host: a
  supported source without a section replays no data, so the test fails
  instead of reading live values. Sources without a seam yet (MI, header
  bindings) still read the host.
- `Use` swaps process-wide implementations; tests that call it do not call
  `t.Parallel`. While a fixture replays, `testutils.TestCollector` treats
  the collector as required, so missing data fails instead of skipping.
- To add a source: give it a seam that records and replays (see
  `internal/pdh/pdhtest`), a field in `file`, and the install and write steps
  in `replay` and `record`. Record decoded Go values, not native pointers or
  handles, and keep a per-call index where a source is read repeatedly.
- `testutils.RequireGolden` stores the gathered metrics next to the fixture,
  recorded with the same environment variable.
