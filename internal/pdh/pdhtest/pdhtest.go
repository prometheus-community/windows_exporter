// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package pdhtest replays recorded performance counter data, so tests of a
// PDH-based collector get the same values on every host.
//
// A test calls [Use] before it builds the collector. Normally, [Use] replays
// the fixture file through a [Fake]. With the environment variable
// WINDOWS_EXPORTER_UPDATE_FIXTURES set, it runs the test against pdh.dll
// and writes the counter arrays that the collector read to the fixture file:
//
//	$env:WINDOWS_EXPORTER_UPDATE_FIXTURES = 1
//	go test ./internal/collector/cpu -run TestCollectorFixture -count=1
//
// Use changes the PDH implementation for the whole test binary, so a test
// that calls it must not call t.Parallel.
package pdhtest

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/pdh"
)

// UpdateEnv is the environment variable that makes [Use] record fixtures
// instead of replaying them.
const UpdateEnv = "WINDOWS_EXPORTER_UPDATE_FIXTURES"

//nolint:gochecknoglobals
var replaying atomic.Int32

// Replaying reports whether a test replays a fixture. A collector without a
// counter of the fixture then fails instead of being skipped as unsupported.
func Replaying() bool {
	return replaying.Load() > 0
}

// Updating reports whether fixtures are recorded instead of replayed.
func Updating() bool {
	return os.Getenv(UpdateEnv) != ""
}

// Use makes the PDH queries and collectors that tb creates replay the counter
// data in path, or record it when [Updating]. The options apply to recording.
func Use(tb testing.TB, path string, opts ...RecorderOption) {
	tb.Helper()

	if !Updating() {
		data, err := ReadFile(path)
		if err != nil {
			tb.Fatal(err)
		}

		restore := pdh.SetNativeAPI(NewFake(data))

		replaying.Add(1)
		tb.Cleanup(func() {
			replaying.Add(-1)
			restore()
		})

		return
	}

	recorder := NewRecorder(pdh.DefaultNativeAPI(), opts...)
	restore := pdh.SetNativeAPI(recorder)

	// Cleanups run in reverse order, so the collectors of the test are
	// closed before the recording is written.
	tb.Cleanup(func() {
		restore()

		// A skipped test, e.g. on a host without the counters, recorded nothing useful.
		if tb.Failed() || tb.Skipped() {
			return
		}

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			tb.Error(err)

			return
		}

		if err := recorder.Data().WriteFile(path); err != nil {
			tb.Error(err)
		}
	})
}
