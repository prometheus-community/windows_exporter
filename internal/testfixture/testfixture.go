// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package testfixture records the data that a collector reads from Windows
// and replays it, so a collector test gets the same values on every host.
//
// A test calls [Use] before it builds the collector. Normally, [Use] replays
// the fixture file. With the environment variable
// WINDOWS_EXPORTER_UPDATE_FIXTURES set, the test reads from Windows and [Use]
// writes what the collector read to the fixture file:
//
//	$env:WINDOWS_EXPORTER_UPDATE_FIXTURES = 1
//	go test ./internal/collector/cpu -run TestCollectorFixture -count=1
//
// The file has one section per data source. While a fixture replays, a
// supported source without a section has no data, so the test cannot read it
// from the host by accident. Sources without support, e.g. MI for now, still
// read the host. Supported sources:
//
//   - pdh: performance counters, see the package pdhtest.
//
// Use changes the data sources for the whole test binary, so a test that
// calls it must not call t.Parallel.
package testfixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
)

// UpdateEnv is the environment variable that makes [Use] record fixtures
// instead of replaying them.
const UpdateEnv = "WINDOWS_EXPORTER_UPDATE_FIXTURES"

//nolint:gochecknoglobals
var replaying atomic.Int32

// Updating reports whether fixtures are recorded instead of replayed.
func Updating() bool {
	return os.Getenv(UpdateEnv) != ""
}

// Replaying reports whether a test replays a fixture. A collector that
// misses data in the fixture then fails instead of being skipped as
// unsupported.
func Replaying() bool {
	return replaying.Load() > 0
}

// file is the content of a fixture file.
type file struct {
	PDH json.RawMessage `json:"pdh,omitempty"`
}

type options struct {
	pdh []pdhtest.RecorderOption
}

// Option configures the recording of a fixture.
type Option func(*options)

// PDH passes options to the PDH recorder, e.g. [pdhtest.KeepInstances].
func PDH(opts ...pdhtest.RecorderOption) Option {
	return func(o *options) {
		o.pdh = append(o.pdh, opts...)
	}
}

// Use makes the data sources that tb reads replay the fixture in path, or
// record it when [Updating].
func Use(tb testing.TB, path string, opts ...Option) {
	tb.Helper()

	if Updating() {
		record(tb, path, opts)

		return
	}

	replay(tb, path)
}

func replay(tb testing.TB, path string) {
	tb.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		tb.Fatal(err)
	}

	var f file

	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&f); err != nil {
		tb.Fatalf("failed to read fixture %s: %v", path, err)
	}

	if decoder.More() {
		tb.Fatalf("failed to read fixture %s: content after the JSON object", path)
	}

	pdhData := &pdhtest.Data{}

	if f.PDH != nil {
		if pdhData, err = pdhtest.Parse(f.PDH); err != nil {
			tb.Fatalf("fixture %s: %v", path, err)
		}
	}

	restorePDH := pdh.SetNativeAPI(pdhtest.NewFake(pdhData))

	replaying.Add(1)
	tb.Cleanup(func() {
		replaying.Add(-1)
		restorePDH()
	})
}

func record(tb testing.TB, path string, opts []Option) {
	tb.Helper()

	var o options
	for _, opt := range opts {
		opt(&o)
	}

	pdhRecorder := pdhtest.NewRecorder(pdh.DefaultNativeAPI(), o.pdh...)
	restorePDH := pdh.SetNativeAPI(pdhRecorder)

	// Cleanups run in reverse order, so the collectors of the test are
	// closed before the recording is written.
	tb.Cleanup(func() {
		restorePDH()

		// A skipped test, e.g. on a host without the data source, recorded
		// nothing useful.
		if tb.Failed() || tb.Skipped() {
			return
		}

		if err := write(path, pdhRecorder.Data()); err != nil {
			tb.Error(err)
		}
	})
}

func write(path string, pdhData *pdhtest.Data) error {
	var buf bytes.Buffer

	buf.WriteString("{")

	if len(pdhData.Objects) > 0 {
		buf.WriteString("\n    \"pdh\": ")
		pdhData.AppendJSON(&buf, "    ")
	}

	buf.WriteString("\n}\n")

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("failed to write fixture %s: %w", path, err)
	}

	return nil
}
