// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package pdhtest

import (
	"math"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"golang.org/x/sys/windows"
)

// Recorder is a [pdh.NativeAPI] that passes the calls to another
// implementation, usually [pdh.DefaultNativeAPI], and records the counter
// data that the collectors read. [Recorder.Data] returns the recording for
// a [Fake].
//
// The recording keeps the sample index of every counter array, so a replay
// that collects the same queries as often returns the same values in the
// same order. A counter array that is not read successfully, e.g. the initial
// sample of a shared query, is recorded as missing and replays PDH_NO_DATA.
//
// A counter path is recorded once. If two queries add the same path, e.g.
// two collectors of the same object, the samples of the later query
// overwrite those of the earlier one.
type Recorder struct {
	next pdh.NativeAPI
	keep func(instance string) bool

	mu       sync.Mutex
	objects  map[string]*Object // by lower-case name
	counters map[counterKey]*recordedCounter
	queries  map[pdh.QueryHandle]*fakeQuery
	handles  map[pdh.CounterHandle]*recordedHandle
}

type recordedCounter struct {
	object  *Object
	counter Counter
}

type recordedHandle struct {
	query   *fakeQuery
	counter *recordedCounter
}

var _ pdh.NativeAPI = (*Recorder)(nil)

// RecorderOption configures a [Recorder].
type RecorderOption func(*Recorder)

// KeepInstances records only the items of the named instances, to keep a
// fixture small, e.g. two cores and _Total of a host with many cores. The
// collector does not see the other instances either, so its metrics during
// the recording match those of the replay. The names are compared
// case-insensitively.
func KeepInstances(names ...string) RecorderOption {
	return KeepInstancesFunc(func(instance string) bool {
		return slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(name, instance) })
	})
}

// KeepInstancesFunc is [KeepInstances] for the instances for which keep returns true.
func KeepInstancesFunc(keep func(instance string) bool) RecorderOption {
	return func(r *Recorder) {
		r.keep = keep
	}
}

// NewRecorder returns a Recorder that passes the calls to next.
func NewRecorder(next pdh.NativeAPI, opts ...RecorderOption) *Recorder {
	r := &Recorder{
		next:     next,
		keep:     func(string) bool { return true },
		objects:  map[string]*Object{},
		counters: map[counterKey]*recordedCounter{},
		queries:  map[pdh.QueryHandle]*fakeQuery{},
		handles:  map[pdh.CounterHandle]*recordedHandle{},
	}

	for _, opt := range opts {
		opt(r)
	}

	return r
}

// Data returns the recorded counter data.
func (r *Recorder) Data() *Data {
	r.mu.Lock()
	defer r.mu.Unlock()

	data := &Data{}

	objects := map[*Object]int{}

	for _, recorded := range r.counters {
		i, ok := objects[recorded.object]
		if !ok {
			i = len(data.Objects)
			objects[recorded.object] = i
			data.Objects = append(data.Objects, Object{Name: recorded.object.Name})
		}

		counter := recorded.counter
		counter.Raw = cloneSamples(counter.Raw)
		counter.Formatted = cloneSamples(counter.Formatted)
		counter.RawStatus = recordedStatus(counter.RawStatus)
		counter.FormattedStatus = recordedStatus(counter.FormattedStatus)

		data.Objects[i].Counters = append(data.Objects[i].Counters, counter)
	}

	data.sort()

	return data
}

func (r *Recorder) Load() error {
	return r.next.Load()
}

func (r *Recorder) OpenQuery(query *pdh.QueryHandle) uint32 {
	ret := r.next.OpenQuery(query)
	if ret == pdh.ErrorSuccess {
		r.mu.Lock()
		r.queries[*query] = &fakeQuery{}
		r.mu.Unlock()
	}

	return ret
}

func (r *Recorder) AddCounter(query pdh.QueryHandle, object, instance, counterName string, counter *pdh.CounterHandle) uint32 {
	ret := r.next.AddCounter(query, object, instance, counterName, counter)
	if ret != pdh.ErrorSuccess {
		return ret
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	o, ok := r.objects[strings.ToLower(object)]
	if !ok {
		o = &Object{Name: object}
		r.objects[strings.ToLower(object)] = o
	}

	key := newCounterKey(object, instance, counterName)

	recorded, ok := r.counters[key]
	if !ok {
		recorded = &recordedCounter{object: o, counter: Counter{Name: counterName, Instance: instance}}
		r.counters[key] = recorded
	}

	r.handles[*counter] = &recordedHandle{query: r.queries[query], counter: recorded}

	return ret
}

func (r *Recorder) RemoveCounter(counter pdh.CounterHandle) uint32 {
	r.mu.Lock()
	delete(r.handles, counter)
	r.mu.Unlock()

	return r.next.RemoveCounter(counter)
}

func (r *Recorder) CloseQuery(query pdh.QueryHandle) uint32 {
	r.mu.Lock()

	if q, ok := r.queries[query]; ok {
		for handle, recorded := range r.handles {
			if recorded.query == q {
				delete(r.handles, handle)
			}
		}

		delete(r.queries, query)
	}

	r.mu.Unlock()

	return r.next.CloseQuery(query)
}

func (r *Recorder) CollectQueryData(query pdh.QueryHandle) uint32 {
	ret := r.next.CollectQueryData(query)

	r.mu.Lock()
	if q, ok := r.queries[query]; ok {
		q.collected++
	}
	r.mu.Unlock()

	return ret
}

func (r *Recorder) GetCounterInfo(counter pdh.CounterHandle, bufferSize *uint32, buffer *byte) uint32 {
	ret := r.next.GetCounterInfo(counter, bufferSize, buffer)
	if ret != pdh.ErrorSuccess || buffer == nil {
		return ret
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if h, ok := r.handles[counter]; ok {
		h.counter.counter.Type = (*pdh.CounterInfo)(unsafe.Pointer(buffer)).DwType
	}

	return ret
}

func (r *Recorder) GetCounterTimeBase(counter pdh.CounterHandle, timeBase *int64) uint32 {
	ret := r.next.GetCounterTimeBase(counter, timeBase)
	if ret != pdh.ErrorSuccess {
		return ret
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if h, ok := r.handles[counter]; ok {
		h.counter.counter.TimeBase = *timeBase
	}

	return ret
}

// recordTimeBase records the time base of an average timer that had none when
// the collector asked for it. PDH reports 0 for some objects until the query
// is collected for the first time, and the collector does not ask again. A
// replay would use the performance counter frequency of its own host.
func (r *Recorder) recordTimeBase(counter pdh.CounterHandle) {
	r.mu.Lock()
	h, ok := r.handles[counter]
	missing := ok && h.counter.counter.Type == pdh.PERF_AVERAGE_TIMER && h.counter.counter.TimeBase == 0
	r.mu.Unlock()

	if missing {
		var timeBase int64

		r.GetCounterTimeBase(counter, &timeBase)
	}
}

func (r *Recorder) GetRawCounterArray(counter pdh.CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	ret := r.next.GetRawCounterArray(counter, bufferSize, itemCount, buffer)
	if ret != pdh.ErrorSuccess {
		if ret != pdh.MoreData {
			r.record(counter, false, nil, ret)
		}

		return ret
	}

	r.recordTimeBase(counter)
	r.filter(counter, buffer, itemCount, unsafe.Sizeof(pdh.RawCounterItem{}))

	items := make([]Item, 0, *itemCount)

	if *itemCount > 0 {
		for _, item := range unsafe.Slice((*pdh.RawCounterItem)(unsafe.Pointer(buffer)), *itemCount) {
			items = append(items, Item{
				Name:       utf16PtrToString(item.SzName),
				Status:     item.RawValue.CStatus,
				First:      item.RawValue.FirstValue,
				Second:     item.RawValue.SecondValue,
				MultiCount: item.RawValue.MultiCount,
			})
		}
	}

	r.record(counter, false, items, pdh.ErrorSuccess)

	return ret
}

func (r *Recorder) GetFormattedCounterArrayDouble(counter pdh.CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	ret := r.next.GetFormattedCounterArrayDouble(counter, bufferSize, itemCount, buffer)
	if ret != pdh.ErrorSuccess {
		if ret != pdh.MoreData {
			r.record(counter, true, nil, ret)
		}

		return ret
	}

	r.filter(counter, buffer, itemCount, unsafe.Sizeof(pdh.FmtCounterValueItemDouble{}))

	items := make([]Item, 0, *itemCount)

	if *itemCount > 0 {
		for _, item := range unsafe.Slice((*pdh.FmtCounterValueItemDouble)(unsafe.Pointer(buffer)), *itemCount) {
			value := item.FmtValue.DoubleValue
			// JSON has no NaN or Inf. PDH can report them with an invalid status.
			if math.IsNaN(value) || math.IsInf(value, 0) {
				value = 0
			}

			items = append(items, Item{
				Name:   utf16PtrToString(item.SzName),
				Status: item.FmtValue.CStatus,
				Value:  value,
			})
		}
	}

	r.record(counter, true, items, pdh.ErrorSuccess)

	return ret
}

// filter removes the items of instances that [KeepInstances] does not keep
// from the counter array in buffer, so the collector reads the same items
// during the recording as during the replay. Only a path for all instances
// is filtered, so an object without instances keeps its item.
func (r *Recorder) filter(counter pdh.CounterHandle, buffer *byte, itemCount *uint32, itemSize uintptr) {
	r.mu.Lock()
	h, ok := r.handles[counter]
	r.mu.Unlock()

	if !ok || h.counter.counter.Instance != "*" || *itemCount == 0 {
		return
	}

	var kept uint32

	for i := range *itemCount {
		item := unsafe.Add(unsafe.Pointer(buffer), uintptr(i)*itemSize)

		// SzName is the first field of both item types.
		if !r.keep(utf16PtrToString(*(**uint16)(item))) {
			continue
		}

		// Copy the bytes: the names stay where they are, so the pointers
		// remain valid, and no GC write barrier runs on the buffer.
		if kept != i {
			dst := unsafe.Add(unsafe.Pointer(buffer), uintptr(kept)*itemSize)
			copy(unsafe.Slice((*byte)(dst), itemSize), unsafe.Slice((*byte)(item), itemSize))
		}

		kept++
	}

	*itemCount = kept
}

// record stores the items of the current sample of the query of counter.
// nil items record a sample without data.
func (r *Recorder) record(counter pdh.CounterHandle, formatted bool, items []Item, status uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()

	h, ok := r.handles[counter]
	if !ok || h.query == nil || h.query.collected == 0 {
		return
	}

	samples, statuses := &h.counter.counter.Raw, &h.counter.counter.RawStatus
	if formatted {
		samples, statuses = &h.counter.counter.Formatted, &h.counter.counter.FormattedStatus
	}

	for len(*samples) < h.query.collected {
		*samples = append(*samples, nil)
	}

	for len(*statuses) < h.query.collected {
		*statuses = append(*statuses, 0)
	}

	(*samples)[h.query.collected-1] = items
	(*statuses)[h.query.collected-1] = status
}

// recordedStatus returns a copy of status, or nil if every read succeeded.
func recordedStatus(status []uint32) []uint32 {
	if !slices.ContainsFunc(status, func(s uint32) bool { return s != 0 }) {
		return nil
	}

	return slices.Clone(status)
}

func cloneSamples(samples [][]Item) [][]Item {
	if samples == nil {
		return nil
	}

	clone := make([][]Item, len(samples))
	for i, sample := range samples {
		clone[i] = slices.Clone(sample)
	}

	return clone
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}

	return windows.UTF16PtrToString(p)
}
