// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package collector_test

import (
	"log/slog"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/pkg/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// sessionCollector remembers the MI session it was built with.
type sessionCollector struct {
	name    string
	session *mi.Session
}

func (c *sessionCollector) GetName() string { return c.name }

func (c *sessionCollector) Build(_ *slog.Logger, session *mi.Session) error {
	c.session = session

	return nil
}

func (*sessionCollector) Close() error { return nil }

func (*sessionCollector) Collect(chan<- prometheus.Metric, time.Duration) error { return nil }

// TestConcurrentBuildSharesMISession checks that views that are built at the
// same time share one MI session, and that Close closes it.
func TestConcurrentBuildSharesMISession(t *testing.T) {
	t.Parallel()

	const views = 8

	collectors := collector.Map{}

	for i := range views {
		name := strconv.Itoa(i)
		collectors[name] = &sessionCollector{name: name}
	}

	collection := collector.New(collectors)
	start := make(chan struct{})
	errs := make(chan error, views)

	var wg sync.WaitGroup

	for i := range views {
		view, err := collection.WithCollectors([]string{strconv.Itoa(i)})
		require.NoError(t, err)

		wg.Go(func() {
			<-start

			errs <- view.Build(t.Context(), slog.New(slog.DiscardHandler))
		})
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	sessions := map[*mi.Session]struct{}{}

	for i := range views {
		c, ok := collectors[strconv.Itoa(i)].(*sessionCollector)
		require.True(t, ok)

		sessions[c.session] = struct{}{}
	}

	require.NoError(t, collection.Close())

	for session := range sessions {
		require.ErrorIs(t, session.Close(), mi.ErrNotInitialized)
	}

	require.Len(t, sessions, 1)
}
