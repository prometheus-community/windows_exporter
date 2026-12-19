// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package pdhtest

import (
	"strings"
	"sync"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"golang.org/x/sys/windows"
)

// Fake is a [pdh.NativeAPI] that replays [Data] instead of calling pdh.dll.
//
// Every PdhCollectQueryData call of a query moves its counters to the next
// sample. Reading a counter array before the first collection, after the
// last recorded one, or in a sample that was not recorded returns
// PDH_NO_DATA. A sample whose read failed during the recording returns the
// recorded error. PdhCollectQueryData itself is not recorded: it succeeds for
// every query with counters, so an object that pdh.dll reported as
// PDH_NO_DATA there replays as empty counter arrays instead.
type Fake struct {
	mu       sync.Mutex
	counters map[counterKey]*Counter
	objects  map[string]struct{}

	nextHandle   pdh.CounterHandle
	openQueries  map[pdh.QueryHandle]*fakeQuery
	openCounters map[pdh.CounterHandle]*fakeCounter
}

type fakeQuery struct {
	// collected counts the PdhCollectQueryData calls.
	collected int
}

type fakeCounter struct {
	query    *fakeQuery
	counter  *Counter
	instance string
}

var _ pdh.NativeAPI = (*Fake)(nil)

// NewFake returns a Fake that replays data.
func NewFake(data *Data) *Fake {
	f := &Fake{
		counters:     map[counterKey]*Counter{},
		objects:      map[string]struct{}{},
		openQueries:  map[pdh.QueryHandle]*fakeQuery{},
		openCounters: map[pdh.CounterHandle]*fakeCounter{},
	}

	for _, object := range data.Objects {
		f.objects[strings.ToLower(object.Name)] = struct{}{}

		for i := range object.Counters {
			counter := &object.Counters[i]
			f.counters[newCounterKey(object.Name, counter.Instance, counter.Name)] = counter
		}
	}

	return f
}

func (f *Fake) Load() error {
	return nil
}

func (f *Fake) handle() pdh.CounterHandle {
	f.nextHandle++

	return f.nextHandle
}

func (f *Fake) OpenQuery(query *pdh.QueryHandle) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()

	*query = pdh.QueryHandle(f.handle())
	f.openQueries[*query] = &fakeQuery{}

	return pdh.ErrorSuccess
}

// AddCounter adds a counter that the data holds for the instance. A counter
// path for a single instance also matches the items of that instance in the
// path for all instances ("*").
func (f *Fake) AddCounter(query pdh.QueryHandle, object, instance, counterName string, counter *pdh.CounterHandle) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()

	q, ok := f.openQueries[query]
	if !ok {
		return pdh.InvalidHandle
	}

	if _, ok := f.objects[strings.ToLower(object)]; !ok {
		return pdh.CstatusNoObject
	}

	c := &fakeCounter{query: q}

	if data, ok := f.counters[newCounterKey(object, instance, counterName)]; ok {
		c.counter = data
	} else if data, ok := f.counters[newCounterKey(object, "*", counterName)]; ok && instance != "*" && instance != pdh.InstanceEmpty {
		c.counter = data
		c.instance = instance
	} else {
		return pdh.CstatusNoCounter
	}

	*counter = f.handle()
	f.openCounters[*counter] = c

	return pdh.ErrorSuccess
}

func (f *Fake) RemoveCounter(counter pdh.CounterHandle) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.openCounters[counter]; !ok {
		return pdh.InvalidHandle
	}

	delete(f.openCounters, counter)

	return pdh.ErrorSuccess
}

func (f *Fake) CloseQuery(query pdh.QueryHandle) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()

	q, ok := f.openQueries[query]
	if !ok {
		return pdh.InvalidHandle
	}

	for handle, counter := range f.openCounters {
		if counter.query == q {
			delete(f.openCounters, handle)
		}
	}

	delete(f.openQueries, query)

	return pdh.ErrorSuccess
}

func (f *Fake) CollectQueryData(query pdh.QueryHandle) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()

	q, ok := f.openQueries[query]
	if !ok {
		return pdh.InvalidHandle
	}

	q.collected++

	for _, counter := range f.openCounters {
		if counter.query == q {
			return pdh.ErrorSuccess
		}
	}

	// Like pdh.dll for a query without counters.
	return pdh.NoData
}

func (f *Fake) GetCounterInfo(counter pdh.CounterHandle, bufferSize *uint32, buffer *byte) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()

	c, ok := f.openCounters[counter]
	if !ok {
		return pdh.InvalidHandle
	}

	size := uint32(unsafe.Sizeof(pdh.CounterInfo{}))
	if buffer == nil || *bufferSize < size {
		*bufferSize = size

		return pdh.MoreData
	}

	*bufferSize = size

	// Write the fields, not the struct: a typed store of its pointer fields
	// into the []byte buffer would run a GC write barrier on stale bytes.
	info := (*pdh.CounterInfo)(unsafe.Pointer(buffer))
	info.DwLength = size
	info.DwType = c.counter.Type

	return pdh.ErrorSuccess
}

func (f *Fake) GetCounterTimeBase(counter pdh.CounterHandle, timeBase *int64) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()

	c, ok := f.openCounters[counter]
	if !ok {
		return pdh.InvalidHandle
	}

	if c.counter.TimeBase == 0 {
		return pdh.NoData
	}

	*timeBase = c.counter.TimeBase

	return pdh.ErrorSuccess
}

func (f *Fake) GetRawCounterArray(counter pdh.CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	return f.getCounterArray(counter, false, bufferSize, itemCount, buffer)
}

func (f *Fake) GetFormattedCounterArrayDouble(counter pdh.CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	return f.getCounterArray(counter, true, bufferSize, itemCount, buffer)
}

// getCounterArray writes the items of the current sample to buffer in the
// layout of pdh.dll: the item array, followed by the NUL-terminated UTF-16
// instance names that the items point to.
func (f *Fake) getCounterArray(counter pdh.CounterHandle, formatted bool, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()

	c, ok := f.openCounters[counter]
	if !ok {
		return pdh.InvalidHandle
	}

	samples, statuses := c.counter.Raw, c.counter.RawStatus
	if formatted {
		samples, statuses = c.counter.Formatted, c.counter.FormattedStatus
	}

	// A collection that the recording did not have, before the first one
	// or after the last one, has no data, so a test that collects more
	// often than the recording fails instead of reading a stale sample.
	if c.query.collected == 0 || c.query.collected > len(samples) {
		return pdh.NoData
	}

	if i := c.query.collected - 1; i < len(statuses) && statuses[i] != pdh.ErrorSuccess {
		return statuses[i]
	}

	sample := samples[c.query.collected-1]
	if sample == nil {
		return pdh.NoData
	}

	items := make([]Item, 0, len(sample))
	names := make([][]uint16, 0, len(sample))

	for _, item := range sample {
		if c.instance != "" && !strings.EqualFold(item.Name, c.instance) {
			continue
		}

		name, err := windows.UTF16FromString(item.Name)
		if err != nil {
			return pdh.CstatusBadCountername
		}

		items = append(items, item)
		names = append(names, name)
	}

	itemSize := unsafe.Sizeof(pdh.RawCounterItem{})
	if formatted {
		itemSize = unsafe.Sizeof(pdh.FmtCounterValueItemDouble{})
	}

	size := uintptr(len(items)) * itemSize
	for _, name := range names {
		size += uintptr(len(name)) * unsafe.Sizeof(uint16(0))
	}

	if size > uintptr(*bufferSize) || (buffer == nil && size > 0) {
		*bufferSize = uint32(size)

		return pdh.MoreData
	}

	*bufferSize = uint32(size)
	*itemCount = uint32(len(items))

	nameOffset := uintptr(len(items)) * itemSize

	for i, item := range items {
		namePtr := (*uint16)(unsafe.Add(unsafe.Pointer(buffer), nameOffset))
		copy(unsafe.Slice(namePtr, len(names[i])), names[i])
		nameOffset += uintptr(len(names[i])) * unsafe.Sizeof(uint16(0))

		itemPtr := unsafe.Add(unsafe.Pointer(buffer), uintptr(i)*itemSize)

		// Write the values without the name, then the name pointer as an
		// integer, like pdh.dll: a typed pointer store into the []byte
		// buffer would run a GC write barrier on the stale bytes it replaces.
		if formatted {
			(*pdh.FmtCounterValueItemDouble)(itemPtr).FmtValue = pdh.FmtCounterValueDouble{
				CStatus:     item.Status,
				DoubleValue: item.Value,
			}
		} else {
			(*pdh.RawCounterItem)(itemPtr).RawValue = pdh.RawCounter{
				CStatus:     item.Status,
				FirstValue:  item.First,
				SecondValue: item.Second,
				MultiCount:  item.MultiCount,
			}
		}

		// SzName is the first field of both item types.
		*(*uintptr)(itemPtr) = uintptr(unsafe.Pointer(namePtr))
	}

	return pdh.ErrorSuccess
}
