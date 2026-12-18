// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package testfixture records the data that a collector reads from Windows
// and replays it, so a collector test gets the same values on every host.
//
// A test passes its body to [Run]. Normally, [Run] replays the fixture file
// while the body runs. With the environment variable
// WINDOWS_EXPORTER_UPDATE_FIXTURES=1, [Run] runs the body twice: the subtest
// "record" reads from Windows and writes what the collector read to the
// fixture file, then the subtest "replay" replays the new file, so a
// recording that does not replay to the same metrics fails at once:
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
// Run changes the data sources for the whole test binary, so a test that
// calls it cannot call t.Parallel.
package testfixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
)

// UpdateEnv is the environment variable that makes [Run] record fixtures
// before it replays them.
const UpdateEnv = "WINDOWS_EXPORTER_UPDATE_FIXTURES"

//nolint:gochecknoglobals
var replaying, recording atomic.Int32

// Updating reports whether [UpdateEnv] asks to record fixtures.
func Updating() bool {
	update, _ := strconv.ParseBool(os.Getenv(UpdateEnv))

	return update
}

// Replaying reports whether a test replays a fixture.
func Replaying() bool {
	return replaying.Load() > 0
}

// Recording reports whether a test records a fixture.
func Recording() bool {
	return recording.Load() > 0
}

// Active reports whether a test replays or records a fixture. A collector
// that misses data then fails instead of being skipped as unsupported, so a
// recording cannot be skipped silently and leave the old fixture behind.
func Active() bool {
	return Replaying() || Recording()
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

// Run runs body while the data sources replay the fixture in path. When
// [Updating], it first runs body in the subtest "record" to record the
// fixture, then in the subtest "replay" to check it.
func Run(t *testing.T, path string, body func(t *testing.T), opts ...Option) {
	t.Helper()

	// Setenv panics if the test calls t.Parallel, which would let other
	// tests read the replaced data sources.
	t.Setenv(UpdateEnv, os.Getenv(UpdateEnv))

	if !Updating() {
		replay(t, path)
		body(t)

		return
	}

	if !t.Run("record", func(t *testing.T) {
		t.Helper()
		record(t, path, opts)
		body(t)
	}) {
		return
	}

	t.Run("replay", func(t *testing.T) {
		t.Helper()
		replay(t, path)
		body(t)
	})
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

	recording.Add(1)

	// Cleanups run in reverse order, so the collectors of the test are
	// closed before the recording is written.
	tb.Cleanup(func() {
		recording.Add(-1)
		restorePDH()

		if tb.Failed() {
			return
		}

		// A skipped test, e.g. on a host without the data source, recorded
		// nothing useful, and the old fixture would look up to date.
		if tb.Skipped() {
			tb.Errorf("the test was skipped, so fixture %s was not recorded", path)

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
