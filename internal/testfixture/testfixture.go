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
// from the host by accident. Sources without support, e.g. most bindings in
// internal/headers, still read the host. Supported sources:
//
//   - pdh: performance counters, see the package pdhtest.
//   - mi: WMI queries through mi.Session.Query, see the package mitest.
//   - api: functions of internal/headers that use apihook.Call, see the
//     package apitest.
//
// Run changes the data sources for the whole test binary, so a test that
// calls it cannot call t.Parallel.
package testfixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/headers/apihook"
	"github.com/prometheus-community/windows_exporter/internal/headers/apihook/apitest"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/mi/mitest"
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

//nolint:gochecknoglobals
var pending struct {
	mu    sync.Mutex
	files map[string][]byte
}

// WriteWithFixture writes b to path together with the fixture that the test
// records, after the test passed, so a failed recording does not leave a
// new file next to an old fixture. It fails the test if no fixture is
// recorded.
func WriteWithFixture(tb testing.TB, path string, b []byte) {
	tb.Helper()

	pending.mu.Lock()
	defer pending.mu.Unlock()

	if pending.files == nil {
		tb.Fatalf("no fixture is recorded, so %s cannot be written", path)
	}

	pending.files[path] = bytes.Clone(b)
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
	MI  json.RawMessage `json:"mi,omitempty"`
	API json.RawMessage `json:"api,omitempty"`
}

type options struct {
	pdh []pdhtest.RecorderOption
	api []apitest.RecorderOption
}

// Option configures the recording of a fixture.
type Option func(*options)

// PDH passes options to the PDH recorder, e.g. [pdhtest.KeepInstances].
func PDH(opts ...pdhtest.RecorderOption) Option {
	return func(o *options) {
		o.pdh = append(o.pdh, opts...)
	}
}

// API passes options to the recorder of API functions, e.g.
// [apitest.KeepElements].
func API(opts ...apitest.RecorderOption) Option {
	return func(o *options) {
		o.api = append(o.api, opts...)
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

	miData := &mitest.Data{}

	if f.MI != nil {
		if miData, err = mitest.Parse(f.MI); err != nil {
			tb.Fatalf("fixture %s: %v", path, err)
		}
	}

	apiData := &apitest.Data{}

	if f.API != nil {
		if apiData, err = apitest.Parse(f.API); err != nil {
			tb.Fatalf("fixture %s: %v", path, err)
		}
	}

	restorePDH := pdh.SetNativeAPI(pdhtest.NewFake(pdhData))
	restoreMI := mi.SetQueryHook(mitest.NewReplay(miData))
	restoreAPI := apihook.Set(apitest.NewReplay(apiData))

	replaying.Add(1)
	tb.Cleanup(func() {
		replaying.Add(-1)
		restoreAPI()
		restoreMI()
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

	miRecorder := mitest.NewRecorder()
	restoreMI := mi.SetQueryHook(miRecorder)

	apiRecorder := apitest.NewRecorder(o.api...)
	restoreAPI := apihook.Set(apiRecorder)

	recording.Add(1)

	pending.mu.Lock()
	pending.files = map[string][]byte{}
	pending.mu.Unlock()

	// Cleanups run in reverse order, so the collectors of the test are
	// closed before the recording is written.
	tb.Cleanup(func() {
		recording.Add(-1)
		restoreAPI()
		restoreMI()
		restorePDH()

		pending.mu.Lock()
		files := pending.files
		pending.files = nil
		pending.mu.Unlock()

		if tb.Failed() {
			return
		}

		// A skipped test, e.g. on a host without the data source, recorded
		// nothing useful, and the old fixture would look up to date.
		if tb.Skipped() {
			tb.Errorf("the test was skipped, so fixture %s was not recorded", path)

			return
		}

		miData, err := miRecorder.Data()
		if err != nil {
			tb.Errorf("failed to record MI data: %v", err)

			return
		}

		apiData, err := apiRecorder.Data()
		if err != nil {
			tb.Errorf("failed to record API data: %v", err)

			return
		}

		if err := write(path, pdhRecorder.Data(), miData, apiData); err != nil {
			tb.Error(err)

			return
		}

		for _, file := range slices.Sorted(maps.Keys(files)) {
			if err := writeFile(file, files[file]); err != nil {
				tb.Error(err)
			}
		}
	})
}

func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	if err := os.WriteFile(path, b, 0o600); err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}

	return nil
}

func write(path string, pdhData *pdhtest.Data, miData *mitest.Data, apiData *apitest.Data) error {
	var buf bytes.Buffer

	separator := "{"
	section := func(name string) {
		fmt.Fprintf(&buf, "%s\n    %q: ", separator, name)

		separator = ","
	}

	if len(pdhData.Objects) > 0 {
		section("pdh")
		pdhData.AppendJSON(&buf, "    ")
	}

	if len(miData.Queries) > 0 {
		section("mi")

		if err := miData.AppendJSON(&buf, "    "); err != nil {
			return err
		}
	}

	if len(apiData.Functions) > 0 {
		section("api")

		if err := apiData.AppendJSON(&buf, "    "); err != nil {
			return err
		}
	}

	if buf.Len() == 0 {
		buf.WriteString("{")
	}

	buf.WriteString("\n}\n")

	return writeFile(path, buf.Bytes())
}
