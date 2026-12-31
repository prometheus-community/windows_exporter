# PDH package

`internal/pdh` wraps the Performance Data Helper API for the typed collectors
(`NewCollector`, `NewQueryCollector`) and the configurable `performancecounter`
collector (`NewDynamicCollector`).

## Ownership

- Constructors return either a value and a nil error, or nil and an error.
  `NewCollector` and `NewDynamicCollector` close the query they opened, and
  `NewQueryCollector` removes the counters it added to the shared query,
  before they return an error. Callers never close a value they did not
  receive; `Collector.Close` and `Query.Close` accept nil receivers.
- Collectors usually assign the result to a field before checking the error,
  so after an error the field is nil. A `Build` that tolerates the error must
  check the field for nil in `Collect`; the parent `Close` can close the field
  unconditionally.
- `newCollector` holds the lock of a shared query while it adds counters, so
  its error paths use `Collector.release`, which expects the caller to hold
  the locks or be the only user. `Close` takes the locks and calls it.
- Close collectors of a `Query` before the query itself.

## Missing data

- `Collect` returns `ErrNoData` for a sample without rows, and the scrape still
  counts as success, because many objects can be empty. Wrap the call with
  `RequireData` for an object that has data on every host, such as `Memory` or
  `TCPv4`, so that the collector fails instead of dropping its metrics.

## Struct tags

- `perfdata:"Counter"` marks a `float64` field; `perfdata:"Counter,secondvalue"`
  receives the second raw value (the base of a ratio or average).
- `perfdata_min_build:"<build>"` skips a counter that is missing on an older
  Windows build. The value must be a decimal build number that fits a
  `uint16`; anything else is a constructor error, so a typo cannot silently
  disable the check.

## Native calls

- The wrappers return PDH status codes. A path that cannot be converted to
  UTF-16 (it contains a NUL character) returns `CstatusBadCountername`
  instead of passing a NULL path to PDH.
- Build a `pdh.Error` with `NewPdhError` only for a status that is reported as
  an error: it formats the message text with `FormatMessage`.
- `Query` and `Collector` call PDH through the `NativeAPI` they were created
  with, so a test can replace pdh.dll with `SetNativeAPI`. Per-scrape calls
  pass pointers into `collectState`, not to local variables: an interface
  call moves the variables its pointer arguments point to onto the heap.

## Recorded fixtures

- `testfixture.Run(t, "testdata", body)` replays the data recorded on real
  hosts, so a collector test sees the same values on every machine.
  The PDH section is replayed through `pdhtest.Fake`. With
  `WINDOWS_EXPORTER_UPDATE_FIXTURES=1` the body first runs against pdh.dll,
  the file is written from what the collector read, and the body runs again
  against the new file; pass
  `testfixture.PDH(pdhtest.KeepInstances(...))` to keep it small. See
  `internal/testfixture` and `internal/collector/cpu/cpu_test.go`.
- A replay counts `PdhCollectQueryData` calls per query, so the test must
  build and collect the same way as the recording; a collection past the
  recorded ones has no data. A failed read is recorded with its status
  (`rawStatus`, `formattedStatus`) and replays the same status. Recorded fixtures do not prove that a counter exists on
  another Windows build, and `perfdata_min_build` is checked against the
  build of the host that replays them.
