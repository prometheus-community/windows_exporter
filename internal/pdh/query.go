// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package pdh

import (
	"fmt"
	"sync"
)

// Query is a PDH query that several collectors share, so one
// PdhCollectQueryData samples all of them. Windows serves counter samples of
// a process one at a time, so every query waits for the others during a
// scrape; collectors that are always read together, such as the IPv4 and IPv6
// objects of a protocol, wait only once in one query.
//
// Create the collectors with [NewQueryCollector]. [Query.Collect] takes the
// sample; [Collector.Collect] of a collector in the query reads the latest
// sample without taking a new one.
type Query struct {
	mu     sync.Mutex
	api    NativeAPI
	handle pdhQueryHandle
}

// NewQuery opens a query for [NewQueryCollector]. The caller must Close it
// after the collectors in it.
func NewQuery() (*Query, error) {
	api := currentNativeAPI()

	if err := api.Load(); err != nil {
		return nil, err
	}

	var handle pdhQueryHandle

	if ret := api.OpenQuery(&handle); ret != ErrorSuccess {
		return nil, NewPdhError(ret)
	}

	return &Query{api: api, handle: handle}, nil
}

// Collect takes one sample of all counters in the query.
func (q *Query) Collect() error {
	if q == nil {
		return ErrPerformanceCounterNotInitialized
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	if q.handle == 0 {
		return ErrPerformanceCounterNotInitialized
	}

	if ret := q.api.CollectQueryData(q.handle); ret != ErrorSuccess {
		return fmt.Errorf("failed to collect query data: %w", NewPdhError(ret))
	}

	return nil
}

// Close closes the query and all counters in it.
func (q *Query) Close() {
	if q == nil {
		return
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	if q.handle != 0 {
		q.api.CloseQuery(q.handle)
	}

	q.handle = 0
}
