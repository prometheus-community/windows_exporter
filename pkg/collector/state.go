// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"sync"

	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/scrapecache"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	errCollectorBusy    = errors.New("collector is still running")
	errCollectionClosed = errors.New("collection is closed")
)

// collectionState is the state of a Collection that its filtered views share.
type collectionState struct {
	mu         sync.Mutex
	collectors map[string]*collectorState
	// miInitMu serializes the initialization of MI, so that concurrent Build calls of
	// filtered views share one session. It is held during the MI calls, unlike mu.
	miInitMu  sync.Mutex
	miApp     *mi.Application
	miSession *mi.Session
	// closed is true once Collection.Close was called. No Build starts afterwards.
	closed bool

	// scrapeSlot admits one scrape at a time to the collection and its filtered views.
	// Independent collections don't share collector instances, so they don't wait for each other.
	scrapeSlot chan struct{}

	// closeMu serializes Close calls.
	closeMu sync.Mutex
}

func newCollectionState() *collectionState {
	return &collectionState{
		collectors: make(map[string]*collectorState),
		scrapeSlot: make(chan struct{}, 1),
	}
}

// acquireScrapeSlot waits for the scrape slot until ctx is done.
// It also reports whether an earlier scrape held the slot.
func (s *collectionState) acquireScrapeSlot(ctx context.Context) (bool, error) {
	queued := false

	select {
	case s.scrapeSlot <- struct{}{}:
	default:
		queued = true

		select {
		case s.scrapeSlot <- struct{}{}:
		case <-ctx.Done():
			return queued, ctx.Err()
		}
	}

	// The time may have been used up before the scrape got the slot.
	// Don't start a scrape that nobody waits for anymore.
	if err := ctx.Err(); err != nil {
		<-s.scrapeSlot

		return queued, err
	}

	return queued, nil
}

// releaseScrapeSlot releases the slot acquired by acquireScrapeSlot.
func (s *collectionState) releaseScrapeSlot() {
	<-s.scrapeSlot
}

// collector returns the state of the named collector, creating it on first use.
func (s *collectionState) collector(name string) *collectorState {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, ok := s.collectors[name]
	if !ok {
		// A state created after Close must not start anything either.
		state = &collectorState{slot: make(chan struct{}, 1), closing: s.closed}
		s.collectors[name] = state
	}

	return state
}

// all returns the states of all collectors that were built or collected, including
// those that Collection.Enable or Collection.Disable removed from the selection since.
func (s *collectionState) all() map[string]*collectorState {
	s.mu.Lock()
	defer s.mu.Unlock()

	return maps.Clone(s.collectors)
}

// markClosed makes later Build calls fail.
func (s *collectionState) markClosed() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closed = true
}

func (s *collectionState) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.closed
}

func (s *collectionState) session() *mi.Session {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.miSession
}

// setMI stores the MI application and session for closeMI. It returns false if Close was already called.
func (s *collectionState) setMI(app *mi.Application, session *mi.Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return false
	}

	s.miApp = app
	s.miSession = session

	return true
}

// closeMI closes the MI session and application. Later calls do nothing.
func (s *collectionState) closeMI() []error {
	s.mu.Lock()
	app, session := s.miApp, s.miSession
	s.miApp, s.miSession = nil, nil
	s.mu.Unlock()

	var errs []error

	if session != nil {
		if err := session.Close(); err != nil && !errors.Is(err, mi.ErrNotInitialized) {
			errs = append(errs, fmt.Errorf("error from close MI session: %w", err))
		}
	}

	if app != nil {
		if err := app.Close(); err != nil && !errors.Is(err, mi.ErrNotInitialized) {
			errs = append(errs, fmt.Errorf("error from close MI application: %w", err))
		}
	}

	return errs
}

type startResult int

const (
	started startResult = iota
	busy
	notAvailable
)

// collectorState tracks the lifecycle of one collector instance.
type collectorState struct {
	// slot is held while Build, Collect or Close of the collector runs.
	// A Collect call that outlives its scrape keeps the slot until it returns,
	// so no scrape starts a second call on the same instance.
	slot chan struct{}

	mu sync.Mutex
	// buildErr is the error of the last Build. A collector that failed to build is not collected.
	buildErr error
	// built is true once Build was called, so Close only closes collectors that may hold resources.
	built bool
	// instance is the collector that was built. Close uses it instead of the selection of the
	// Collection, which can change after Build.
	instance Collector
	// closing is true once Close was called. No Build or Collect starts afterwards.
	closing bool
	// closed is true once Collector.Close was called.
	closed bool
	// busyLogged is true once a scrape logged that it skipped the current run.
	busyLogged bool

	// metrics buffers the metrics of a Collect call, and done receives its result.
	// Only the holder of the slot uses them, so every call reuses them.
	// The holder releases the slot once done was received and metrics is empty.
	metrics chan prometheus.Metric
	done    chan error
}

// metricsBufferSize is the capacity of collectorState.metrics.
const metricsBufferSize = 1000

// tryCollect acquires the slot for a Collect call without waiting.
// On success, it returns the buffers of the call.
func (s *collectorState) tryCollect() (startResult, chan prometheus.Metric, chan error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closing || s.buildErr != nil {
		return notAvailable, nil, nil
	}

	select {
	case s.slot <- struct{}{}:
	default:
		return busy, nil, nil
	}

	if s.metrics == nil {
		s.metrics = make(chan prometheus.Metric, metricsBufferSize)
		s.done = make(chan error, 1)
	}

	return started, s.metrics, s.done
}

// release releases the slot acquired by tryCollect.
func (s *collectorState) release() {
	s.mu.Lock()
	s.busyLogged = false
	s.mu.Unlock()

	<-s.slot
}

// logBusy reports whether a skipped scrape is the first one of the current run.
func (s *collectorState) logBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	first := !s.busyLogged
	s.busyLogged = true

	return first
}

// build runs Collector.Build while it holds the slot and records the result.
// It closes the collector first if it was built before.
// A panic in Collector.Build is returned as an error.
func (s *collectorState) build(ctx context.Context, logger *slog.Logger, miSession *mi.Session, collector Collector) (err error) {
	select {
	case s.slot <- struct{}{}:
	case <-ctx.Done():
		err = context.Cause(ctx)

		s.mu.Lock()
		s.buildErr = err
		s.mu.Unlock()

		return err
	}

	defer func() {
		s.mu.Lock()
		s.buildErr = err
		s.mu.Unlock()

		<-s.slot
	}()

	s.mu.Lock()
	closing := s.closing
	rebuild := s.built
	// An earlier Build may have succeeded, so a rejected one doesn't reset built.
	s.built = s.built || !closing
	s.instance = collector
	s.mu.Unlock()

	if closing {
		return errCollectionClosed
	}

	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v. stack: %s", r, string(debug.Stack()))
		}
	}()

	// Build replaces the handles of an earlier Build without closing them.
	if rebuild {
		if err := collector.Close(); err != nil {
			logger.LogAttrs(ctx, slog.LevelWarn, "failed to close the collector before its new initialization",
				slog.String("collector", collector.GetName()),
				slog.Any("err", err),
			)
		}
	}

	// Cached metrics refer to the descriptors of an earlier Build.
	scrapecache.Reset(collector)

	return collector.Build(logger, miSession)
}

// close calls Collector.Close once the collector is idle. It waits until ctx is done for a running
// Build or Collect call to return. If the call does not return in time, the collector is left open,
// because closing it would release resources that are still in use.
// After close, the collector is never built or collected again.
func (s *collectorState) close(ctx context.Context) (err error) {
	s.mu.Lock()
	s.closing = true
	collector := s.instance
	done := s.closed || !s.built
	s.mu.Unlock()

	if done {
		return nil
	}

	select {
	case s.slot <- struct{}{}:
	default:
		// Only a running collector depends on ctx. An idle one is also closed if another collector
		// has used up the time.
		select {
		case s.slot <- struct{}{}:
		case <-ctx.Done():
			return errCollectorBusy
		}
	}

	// A Build call that waits for the slot sees closing and returns.
	defer func() { <-s.slot }()

	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v. stack: %s", r, string(debug.Stack()))
		}
	}()

	// Release the cached metrics, also if Close panics.
	defer scrapecache.Reset(collector)

	return collector.Close()
}
