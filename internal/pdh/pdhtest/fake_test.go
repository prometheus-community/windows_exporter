// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package pdhtest_test

import (
	"bytes"
	"log/slog"
	"testing"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

type vmRow struct {
	Name       string
	Occurrence int

	Uptime  float64 `perfdata:"Uptime"`
	CPU     float64 `perfdata:"CPU Time"`
	Packets float64 `perfdata:"Packets"`
}

// withNativeAPI runs fn with api installed and restores the previous one
// afterwards, also when an assertion in fn stops the test.
func withNativeAPI(api pdh.NativeAPI, fn func()) {
	restore := pdh.SetNativeAPI(api)
	defer restore()

	fn()
}

// vmData has two samples of an object with duplicate instance names. The
// counters are sorted by name, like a recording.
func vmData() *pdhtest.Data {
	return &pdhtest.Data{Objects: []pdhtest.Object{{
		Name: "Test VM",
		Counters: []pdhtest.Counter{
			{
				Name: "CPU Time", Instance: "*", Type: pdh.PERF_100NSEC_TIMER,
				Raw: [][]pdhtest.Item{
					{{Name: "vm", First: 1e7}, {Name: "vm", First: 2e7}},
					{{Name: "vm", First: 3e7}, {Name: "vm", First: 4e7, Status: pdh.CstatusInvalidData}},
				},
			},
			{
				Name: "Packets", Instance: "*", Type: pdh.PERF_COUNTER_COUNTER,
				Raw: [][]pdhtest.Item{
					{{Name: "vm", First: 5}, {Name: "vm", First: 6}},
					{{Name: "vm", First: 7}, {Name: "vm", First: 8}},
				},
			},
			{
				Name: "Uptime", Instance: "*", Type: pdh.PERF_ELAPSED_TIME, TimeBase: 10,
				Raw: [][]pdhtest.Item{
					{{Name: "vm", First: 100, Second: 200}, {Name: "vm", First: 100, Second: 300}},
					{{Name: "vm", First: 100, Second: 210}, {Name: "vm", First: 100, Second: 310}},
				},
			},
		},
	}}}
}

func TestFakeReplaysSamples(t *testing.T) {
	t.Cleanup(pdh.SetNativeAPI(pdhtest.NewFake(vmData())))

	// The constructor reads the first sample.
	c, err := pdh.NewCollector[vmRow](slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "test vm", pdh.InstancesAll)
	require.NoError(t, err)

	t.Cleanup(c.Close)

	metricType, ok := c.MetricType("Packets")
	require.True(t, ok)
	require.Equal(t, prometheus.CounterValue, metricType)

	var rows []vmRow

	require.NoError(t, c.Collect(&rows))

	// The second instance has no valid CPU Time in the second sample.
	require.Equal(t, []vmRow{{Name: "vm", Occurrence: 0, Uptime: 11, CPU: 3, Packets: 7}}, rows)

	// A collection that was not recorded has no data.
	require.ErrorIs(t, c.Collect(&rows), pdh.ErrNoData)
}

func TestFakeSingleInstanceOfAll(t *testing.T) {
	t.Cleanup(pdh.SetNativeAPI(pdhtest.NewFake(&pdhtest.Data{Objects: []pdhtest.Object{{
		Name: "Processor",
		Counters: []pdhtest.Counter{{
			Name: "Interrupts/sec", Instance: "*", Type: pdh.PERF_COUNTER_COUNTER,
			// The constructor reads the first sample, Collect the second.
			Raw: [][]pdhtest.Item{
				{{Name: "0", First: 0}, {Name: "_Total", First: 0}, {Name: "1", First: 0}},
				{{Name: "0", First: 1}, {Name: "_Total", First: 3}, {Name: "1", First: 2}},
			},
		}},
	}}})))

	type row struct {
		Name       string
		Interrupts float64 `perfdata:"Interrupts/sec"`
	}

	c, err := pdh.NewCollector[row](slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "Processor", pdh.InstancesTotal)
	require.NoError(t, err)

	t.Cleanup(c.Close)

	var rows []row

	require.NoError(t, c.Collect(&rows))
	require.Equal(t, []row{{Name: "_Total", Interrupts: 3}}, rows)
}

func TestFakeFormatted(t *testing.T) {
	t.Cleanup(pdh.SetNativeAPI(pdhtest.NewFake(&pdhtest.Data{Objects: []pdhtest.Object{{
		Name: "Memory",
		Counters: []pdhtest.Counter{{
			Name: "Pages/sec", Instance: pdh.InstanceEmpty, Type: pdh.PERF_COUNTER_COUNTER,
			Formatted: [][]pdhtest.Item{{{Value: 1.5}}, {{Value: 2.5}}},
		}},
	}}})))

	c, err := pdh.NewDynamicCollector(slog.New(slog.DiscardHandler), pdh.CounterTypeFormatted, "Memory", nil, []string{"Pages/sec"})
	require.NoError(t, err)

	t.Cleanup(c.Close)

	var rows []pdh.Row

	require.NoError(t, c.Collect(&rows))
	require.Equal(t, []pdh.Row{{Name: pdh.InstanceEmpty, Values: []float64{2.5}}}, rows)
}

// overcountingAPI reports one more item than the buffer holds.
type overcountingAPI struct {
	pdh.NativeAPI
}

func (a overcountingAPI) GetRawCounterArray(counter pdh.CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	ret := a.NativeAPI.GetRawCounterArray(counter, bufferSize, itemCount, buffer)
	if ret == pdh.ErrorSuccess {
		*itemCount = *bufferSize/uint32(unsafe.Sizeof(pdh.RawCounterItem{})) + 1
	}

	return ret
}

func (a overcountingAPI) GetFormattedCounterArrayDouble(counter pdh.CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	ret := a.NativeAPI.GetFormattedCounterArrayDouble(counter, bufferSize, itemCount, buffer)
	if ret == pdh.ErrorSuccess {
		*itemCount = *bufferSize/uint32(unsafe.Sizeof(pdh.FmtCounterValueItemDouble{})) + 1
	}

	return ret
}

func TestCollectorRejectsItemCountPastBuffer(t *testing.T) {
	t.Cleanup(pdh.SetNativeAPI(overcountingAPI{pdhtest.NewFake(&pdhtest.Data{Objects: []pdhtest.Object{{
		Name: "Memory",
		Counters: []pdhtest.Counter{{
			Name: "Pages/sec", Instance: pdh.InstanceEmpty, Type: pdh.PERF_COUNTER_COUNTER,
			Raw:       [][]pdhtest.Item{{{First: 1}}},
			Formatted: [][]pdhtest.Item{{{Value: 1}}},
		}},
	}}})}))

	for _, resultType := range []pdh.CounterType{pdh.CounterTypeRaw, pdh.CounterTypeFormatted} {
		// The constructor reads the first sample.
		_, err := pdh.NewDynamicCollector(slog.New(slog.DiscardHandler), resultType, "Memory", nil, []string{"Pages/sec"})
		require.ErrorIs(t, err, win32.ErrBufferTooSmall)
	}
}

func TestFakeMissingCounter(t *testing.T) {
	t.Cleanup(pdh.SetNativeAPI(pdhtest.NewFake(vmData())))

	_, err := pdh.NewDynamicCollector(slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "Test VM", pdh.InstancesAll, []string{"Missing"})
	require.ErrorIs(t, err, pdh.NewPdhError(pdh.CstatusNoCounter))

	_, err = pdh.NewDynamicCollector(slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "Missing", pdh.InstancesAll, []string{"Uptime"})
	require.ErrorIs(t, err, pdh.NewPdhError(pdh.CstatusNoObject))
}

func TestFakeSharedQuery(t *testing.T) {
	t.Cleanup(pdh.SetNativeAPI(pdhtest.NewFake(vmData())))

	query, err := pdh.NewQuery()
	require.NoError(t, err)

	t.Cleanup(query.Close)

	c, err := pdh.NewQueryCollector[vmRow](slog.New(slog.DiscardHandler), query, pdh.CounterTypeRaw, "Test VM", pdh.InstancesAll)
	require.NoError(t, err)

	t.Cleanup(c.Close)

	// The constructor took the first sample; Query.Collect takes the second.
	require.NoError(t, query.Collect())

	var rows []vmRow

	require.NoError(t, c.Collect(&rows))
	require.Len(t, rows, 1)
	require.InDelta(t, 7.0, rows[0].Packets, 0)
}

// TestRecorderRoundTrip records the replay of a fixture, writes and reads
// the recording, and checks that it replays the same values.
func TestRecorderRoundTrip(t *testing.T) {
	recorder := pdhtest.NewRecorder(pdhtest.NewFake(vmData()))

	var want []vmRow

	withNativeAPI(recorder, func() {
		c, err := pdh.NewCollector[vmRow](slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "Test VM", pdh.InstancesAll)
		require.NoError(t, err)

		defer c.Close()

		require.NoError(t, c.Collect(&want))
	})

	var buf bytes.Buffer

	recorder.Data().AppendJSON(&buf, "")

	data, err := pdhtest.Parse(buf.Bytes())
	require.NoError(t, err)
	require.Equal(t, vmData(), data)

	t.Cleanup(pdh.SetNativeAPI(pdhtest.NewFake(data)))

	c, err := pdh.NewCollector[vmRow](slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "Test VM", pdh.InstancesAll)
	require.NoError(t, err)

	t.Cleanup(c.Close)

	var got []vmRow

	require.NoError(t, c.Collect(&got))
	require.Equal(t, want, got)
}

func TestRecorderKeepInstances(t *testing.T) {
	recorder := pdhtest.NewRecorder(pdhtest.NewFake(vmData()), pdhtest.KeepInstances("other"))
	t.Cleanup(pdh.SetNativeAPI(recorder))

	c, err := pdh.NewCollector[vmRow](slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "Test VM", pdh.InstancesAll)
	require.NoError(t, err)

	t.Cleanup(c.Close)

	for _, counter := range recorder.Data().Objects[0].Counters {
		require.Equal(t, [][]pdhtest.Item{{}}, counter.Raw, counter.Name)
	}
}

func TestRecorderRecordsStatus(t *testing.T) {
	type row struct {
		Name    string
		Packets float64 `perfdata:"Packets"`
	}

	data := &pdhtest.Data{Objects: []pdhtest.Object{{
		Name: "Test VM",
		Counters: []pdhtest.Counter{{
			Name: "Packets", Instance: "*", Type: pdh.PERF_COUNTER_RAWCOUNT,
			Raw:       [][]pdhtest.Item{nil, {{Name: "vm", First: 7}}},
			RawStatus: []uint32{pdh.CstatusInvalidData, 0},
		}},
	}}}

	recorder := pdhtest.NewRecorder(pdhtest.NewFake(data))

	withNativeAPI(recorder, func() {
		// The constructor reads the first sample, which fails.
		c, err := pdh.NewCollector[row](slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "Test VM", pdh.InstancesAll)
		require.NoError(t, err)

		defer c.Close()

		var rows []row

		require.NoError(t, c.Collect(&rows))
		require.Equal(t, []row{{Name: "vm", Packets: 7}}, rows)
	})

	var buf bytes.Buffer

	recorder.Data().AppendJSON(&buf, "")
	require.Contains(t, buf.String(), `"rawStatus": [3221228474,0]`)

	got, err := pdhtest.Parse(buf.Bytes())
	require.NoError(t, err)
	require.Equal(t, data, got)
}

// lateTimeBase reports the time base 0 with success until the first
// collection, as pdh.dll does for some objects, e.g. SMB Client Shares.
type lateTimeBase struct {
	pdh.NativeAPI

	collected bool
}

func (l *lateTimeBase) CollectQueryData(query pdh.QueryHandle) uint32 {
	l.collected = true

	return l.NativeAPI.CollectQueryData(query)
}

func (l *lateTimeBase) GetCounterTimeBase(counter pdh.CounterHandle, timeBase *int64) uint32 {
	if !l.collected {
		*timeBase = 0

		return pdh.ErrorSuccess
	}

	return l.NativeAPI.GetCounterTimeBase(counter, timeBase)
}

func TestRecorderRecordsLateTimeBase(t *testing.T) {
	type row struct {
		Name    string
		Latency float64 `perfdata:"Latency"`
	}

	data := &pdhtest.Data{Objects: []pdhtest.Object{{
		Name: "Test VM",
		Counters: []pdhtest.Counter{{
			Name: "Latency", Instance: "*", Type: pdh.PERF_AVERAGE_TIMER, TimeBase: 1000,
			Raw: [][]pdhtest.Item{{{Name: "vm", First: 5}}},
		}},
	}}}

	recorder := pdhtest.NewRecorder(&lateTimeBase{NativeAPI: pdhtest.NewFake(data)})
	t.Cleanup(pdh.SetNativeAPI(recorder))

	c, err := pdh.NewCollector[row](slog.New(slog.DiscardHandler), pdh.CounterTypeRaw, "Test VM", pdh.InstancesAll)
	require.NoError(t, err)

	t.Cleanup(c.Close)

	require.Equal(t, data, recorder.Data())
}
