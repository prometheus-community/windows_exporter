// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package pdh

import "sync"

type (
	// QueryHandle identifies a PDH query of a [NativeAPI].
	QueryHandle = pdhQueryHandle
	// CounterHandle identifies a counter of a [NativeAPI] query.
	CounterHandle = pdhCounterHandle
)

// NativeAPI holds the PDH functions that [Query] and [Collector] call. The
// default implementation calls pdh.dll. Tests replace it with [SetNativeAPI]
// to replay recorded counter data, see the package pdhtest.
//
// The methods follow the pdh.dll functions of the same name and return PDH
// status codes. The array functions fill buffer with the items followed by
// their instance names, like pdh.dll.
type NativeAPI interface {
	// Load reports whether the implementation can be used, see [Load].
	Load() error
	OpenQuery(query *QueryHandle) uint32
	// AddCounter adds the counter by its English names. The default
	// implementation falls back to the localized names of a v2 counter set.
	AddCounter(query QueryHandle, object, instance, counterName string, counter *CounterHandle) uint32
	RemoveCounter(counter CounterHandle) uint32
	CloseQuery(query QueryHandle) uint32
	CollectQueryData(query QueryHandle) uint32
	// GetCounterInfo writes a [CounterInfo] without explain text to buffer.
	GetCounterInfo(counter CounterHandle, bufferSize *uint32, buffer *byte) uint32
	GetCounterTimeBase(counter CounterHandle, timeBase *int64) uint32
	// GetRawCounterArray writes [RawCounterItem] values to buffer.
	GetRawCounterArray(counter CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32
	// GetFormattedCounterArrayDouble writes [FmtCounterValueItemDouble] values to buffer.
	GetFormattedCounterArrayDouble(counter CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32
}

//nolint:gochecknoglobals
var (
	nativeAPIMu sync.Mutex
	nativeAPI   NativeAPI = dllAPI{}
)

// DefaultNativeAPI returns the implementation that calls pdh.dll.
//
//nolint:ireturn // The implementation is unexported.
func DefaultNativeAPI() NativeAPI {
	return dllAPI{}
}

// SetNativeAPI makes queries and collectors created after the call use api.
// A query or collector keeps the implementation it was created with, so it
// can be closed after the restore. The returned function restores the
// previous implementation.
//
// SetNativeAPI is meant for tests. It changes the implementation for the
// whole process, so tests that use it must not run in parallel.
func SetNativeAPI(api NativeAPI) func() {
	nativeAPIMu.Lock()
	defer nativeAPIMu.Unlock()

	previous := nativeAPI
	nativeAPI = api

	return func() {
		nativeAPIMu.Lock()
		defer nativeAPIMu.Unlock()

		nativeAPI = previous
	}
}

//nolint:ireturn // Callers keep the implementation they were created with.
func currentNativeAPI() NativeAPI {
	nativeAPIMu.Lock()
	defer nativeAPIMu.Unlock()

	return nativeAPI
}

// dllAPI calls pdh.dll.
type dllAPI struct{}

func (dllAPI) Load() error {
	return Load()
}

func (dllAPI) OpenQuery(query *QueryHandle) uint32 {
	return OpenQuery(0, 0, query)
}

func (dllAPI) AddCounter(query QueryHandle, object, instance, counterName string, counter *CounterHandle) uint32 {
	return addEnglishCounter(query, object, instance, counterName, counter)
}

func (dllAPI) RemoveCounter(counter CounterHandle) uint32 {
	return RemoveCounter(counter)
}

func (dllAPI) CloseQuery(query QueryHandle) uint32 {
	return CloseQuery(query)
}

func (dllAPI) CollectQueryData(query QueryHandle) uint32 {
	return CollectQueryData(query)
}

func (dllAPI) GetCounterInfo(counter CounterHandle, bufferSize *uint32, buffer *byte) uint32 {
	return GetCounterInfo(counter, 0, bufferSize, buffer)
}

func (dllAPI) GetCounterTimeBase(counter CounterHandle, timeBase *int64) uint32 {
	return GetCounterTimeBase(counter, timeBase)
}

func (dllAPI) GetRawCounterArray(counter CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	return GetRawCounterArray(counter, bufferSize, itemCount, buffer)
}

func (dllAPI) GetFormattedCounterArrayDouble(counter CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	return GetFormattedCounterArrayDouble(counter, bufferSize, itemCount, buffer)
}
