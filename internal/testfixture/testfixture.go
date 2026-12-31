// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package testfixture records the data that a collector reads from Windows
// and replays it, so a collector test gets the same values on every host.
//
// A test passes its body to [Run], which replays every recording in the
// testdata directory, one subtest each. A recording is a pair of files named
// after the Windows version it was made on, e.g. server2025.json with the data
// and server2025.prom with the metrics.
//
// With the environment variable WINDOWS_EXPORTER_UPDATE_FIXTURES=1, [Run]
// first runs the body in the subtest "record", which reads from Windows and
// writes the recording of this Windows version. Then it replays all
// recordings, so one that does not replay to the same metrics fails at once:
//
//	$env:WINDOWS_EXPORTER_UPDATE_FIXTURES = 1
//	go test ./internal/collector/cpu -run TestCollectorFixture -count=1
//
// WINDOWS_EXPORTER_FIXTURE_NAME replaces the name, e.g. with exchange2019.
//
// After a change of a collector's metrics, WINDOWS_EXPORTER_UPDATE_FIXTURES=metrics
// rewrites the metrics files of all recordings from their data. It does not
// read Windows, so it also updates recordings of other hosts.
//
// The file has the Windows build of the host and one section per data source. While a fixture replays, a
// supported source without a section has no data, so the test cannot read it
// from the host by accident. Sources without support, e.g. most bindings in
// internal/headers, still read the host. Supported sources:
//
//   - pdh: performance counters, see the package pdhtest.
//   - mi: WMI queries through mi.Session.Query, see the package mitest.
//   - api: functions of internal/headers that use apihook.Call, see the
//     package apitest.
//   - ole: COM interfaces of internal/ole, see the package oletest.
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
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/headers/apihook"
	"github.com/prometheus-community/windows_exporter/internal/headers/apihook/apitest"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/mi/mitest"
	"github.com/prometheus-community/windows_exporter/internal/ole"
	"github.com/prometheus-community/windows_exporter/internal/ole/oletest"
	"github.com/prometheus-community/windows_exporter/internal/osversion"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
	"golang.org/x/sys/windows"
)

// UpdateEnv is the environment variable that makes [Run] record fixtures
// before it replays them.
const UpdateEnv = "WINDOWS_EXPORTER_UPDATE_FIXTURES"

// NameEnv is the environment variable that names the recording that [Run]
// makes. The default is the Windows version, see [hostName].
const NameEnv = "WINDOWS_EXPORTER_FIXTURE_NAME"

//nolint:gochecknoglobals
var replaying, recording atomic.Int32

// Updating reports whether [UpdateEnv] asks to record fixtures.
func Updating() bool {
	update, _ := strconv.ParseBool(os.Getenv(UpdateEnv))

	return update
}

// UpdatingMetrics reports whether [UpdateEnv] asks to rewrite the metrics
// files from the existing recordings.
func UpdatingMetrics() bool {
	return os.Getenv(UpdateEnv) == "metrics"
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

//nolint:gochecknoglobals
var goldenPath atomic.Pointer[string]

// GoldenPath returns the path of the metrics file of the recording that is
// recorded or replayed, or "" outside of [Run].
func GoldenPath() string {
	if path := goldenPath.Load(); path != nil {
		return *path
	}

	return ""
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
	// OSBuild is the Windows build of the recorded host. A replay reports it as
	// [osversion.Build], because some metrics exist only from a certain build on.
	// Recordings without it replay with the build of the host that
	// runs the test.
	OSBuild uint16 `json:"osBuild,omitempty"`

	PDH json.RawMessage `json:"pdh,omitempty"`
	MI  json.RawMessage `json:"mi,omitempty"`
	API json.RawMessage `json:"api,omitempty"`
	OLE json.RawMessage `json:"ole,omitempty"`
}

type options struct {
	pdh []pdhtest.RecorderOption
	api []apitest.RecorderOption
	ole []oletest.RecorderOption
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

// OLE passes options to the recorder of COM calls, e.g.
// [oletest.ReplaceStrings].
func OLE(opts ...oletest.RecorderOption) Option {
	return func(o *options) {
		o.ole = append(o.ole, opts...)
	}
}

// Run replays every recording in the directory dir and runs body for each, in
// a subtest with the name of the recording. When [Updating], it first runs
// body in the subtest "record" to add or replace the recording of this host.
func Run(t *testing.T, dir string, body func(t *testing.T), opts ...Option) {
	t.Helper()

	// Setenv panics if the test calls t.Parallel, which would let other
	// tests read the replaced data sources.
	t.Setenv(UpdateEnv, os.Getenv(UpdateEnv))

	if Updating() {
		name, err := recordingName()
		if err != nil {
			t.Fatal(err)
		}

		if !t.Run("record", func(t *testing.T) {
			t.Helper()
			record(t, filepath.Join(dir, name+".json"), opts)
			body(t)
		}) {
			return
		}
	}

	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}

	goldens, err := filepath.Glob(filepath.Join(dir, "*.prom"))
	if err != nil {
		t.Fatal(err)
	}

	for _, golden := range goldens {
		if path := strings.TrimSuffix(golden, ".prom") + ".json"; !slices.Contains(paths, path) {
			t.Errorf("%s has no recording %s", golden, path)
		}
	}

	if len(paths) == 0 {
		t.Fatalf("no recordings in %s; set %s=1 to record one", dir, UpdateEnv)
	}

	for _, path := range paths {
		t.Run(strings.TrimSuffix(filepath.Base(path), ".json"), func(t *testing.T) {
			t.Helper()
			replay(t, path)
			body(t)
		})
	}
}

// productTypeWorkstation is VER_NT_WORKSTATION, the product type of a client.
const productTypeWorkstation = 1

// recordingName returns the name of a new recording.
func recordingName() (string, error) {
	name := os.Getenv(NameEnv)
	if name == "" {
		version := windows.RtlGetVersion()

		return hostName(version.BuildNumber, version.ProductType != productTypeWorkstation), nil
	}

	if strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		return "", fmt.Errorf("%s=%q: use only lower-case letters, digits, - and _", NameEnv, name)
	}

	return name, nil
}

// hostName returns the name of a Windows version, e.g. server2025 or
// windows11. An unknown server version is named after its build.
func hostName(build uint32, server bool) string {
	if !server {
		if build >= osversion.V21H2Win11 {
			return "windows11"
		}

		return "windows10"
	}

	switch build {
	case osversion.LTSC2016:
		return "server2016"
	case osversion.LTSC2019:
		return "server2019"
	case osversion.LTSC2022:
		return "server2022"
	case 26100:
		return "server2025"
	default:
		return fmt.Sprintf("server-build%d", build)
	}
}

// setGoldenPath sets [GoldenPath] for the recording in path until the test
// ends.
func setGoldenPath(tb testing.TB, path string) {
	tb.Helper()

	golden := strings.TrimSuffix(path, ".json") + ".prom"
	previous := goldenPath.Swap(&golden)

	tb.Cleanup(func() { goldenPath.Store(previous) })
}

func replay(tb testing.TB, path string) {
	tb.Helper()
	setGoldenPath(tb, path)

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

	oleData := &oletest.Data{}

	if f.OLE != nil {
		if oleData, err = oletest.Parse(f.OLE); err != nil {
			tb.Fatalf("fixture %s: %v", path, err)
		}
	}

	restoreBuild := func() {}
	if f.OSBuild != 0 {
		restoreBuild = osversion.ReplaceBuild(f.OSBuild)
	}

	restorePDH := pdh.SetNativeAPI(pdhtest.NewFake(pdhData))
	restoreMI := mi.SetQueryHook(mitest.NewReplay(miData))
	apiReplay := apitest.NewReplay(apiData)
	restoreAPI := apihook.Set(apiReplay)
	oleReplay := oletest.NewReplay(oleData)
	restoreOLE := ole.SetHook(oleReplay)

	replaying.Add(1)
	tb.Cleanup(func() {
		replaying.Add(-1)
		restoreOLE()
		restoreAPI()
		restoreMI()
		restorePDH()
		restoreBuild()

		if unused := apiReplay.Unused(); len(unused) > 0 && !tb.Failed() {
			tb.Errorf("fixture %s: recorded functions were not called, maybe one lost its hook: %v", path, unused)
		}

		if err := oleReplay.Err(); err != nil {
			tb.Errorf("fixture %s: %v", path, err)
		}
	})
}

func record(tb testing.TB, path string, opts []Option) {
	tb.Helper()
	setGoldenPath(tb, path)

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

	oleRecorder := oletest.NewRecorder(o.ole...)
	restoreOLE := ole.SetHook(oleRecorder)

	recording.Add(1)

	pending.mu.Lock()
	pending.files = map[string][]byte{}
	pending.mu.Unlock()

	// Cleanups run in reverse order, so the collectors of the test are
	// closed before the recording is written.
	tb.Cleanup(func() {
		recording.Add(-1)
		restoreOLE()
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

		oleData, err := oleRecorder.Data()
		if err != nil {
			tb.Errorf("failed to record OLE data: %v", err)

			return
		}

		if err := write(path, pdhRecorder.Data(), miData, apiData, oleData); err != nil {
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

func write(path string, pdhData *pdhtest.Data, miData *mitest.Data, apiData *apitest.Data, oleData *oletest.Data) error {
	var buf bytes.Buffer

	separator := "{"
	section := func(name string) {
		fmt.Fprintf(&buf, "%s\n    %q: ", separator, name)

		separator = ","
	}

	section("osBuild")
	fmt.Fprint(&buf, osversion.Build())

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

	if len(oleData.Objects) > 0 {
		section("ole")

		if err := oleData.AppendJSON(&buf, "    "); err != nil {
			return err
		}
	}

	buf.WriteString("\n}\n")

	return writeFile(path, buf.Bytes())
}
