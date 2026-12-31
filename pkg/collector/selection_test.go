// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package collector_test

import (
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/pkg/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

type ownedCollector struct {
	collects, closes atomic.Int32
}

func (*ownedCollector) GetName() string { return "test" }

func (*ownedCollector) Build(*slog.Logger, *mi.Session) error { return nil }

func (c *ownedCollector) Close() error {
	c.closes.Add(1)

	return nil
}

func (c *ownedCollector) Collect(chan<- prometheus.Metric, time.Duration) error {
	c.collects.Add(1)

	return nil
}

// TestCloseAfterSelection checks that Close also closes collectors that were
// removed from the selection after they were built, and that views don't collect them anymore.
func TestCloseAfterSelection(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*collector.Collection) error{
		"unchanged": func(*collector.Collection) error { return nil },
		"disable": func(c *collector.Collection) error {
			c.Disable([]string{"test"})

			return nil
		},
		"enable": func(c *collector.Collection) error { return c.Enable(nil) },
	} {
		for _, built := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "", false: " before build"}[built], func(t *testing.T) {
				t.Parallel()

				logger := slog.New(slog.DiscardHandler)
				c := &ownedCollector{}
				collection := collector.New(collector.Map{"test": c})

				view, err := collection.WithCollectors([]string{"test"})
				require.NoError(t, err)

				if built {
					require.NoError(t, collection.Build(t.Context(), logger))
				}

				require.NoError(t, change(collection))
				require.NoError(t, view.Close())
				require.Zero(t, c.closes.Load())
				require.NoError(t, collection.Close())
				require.NoError(t, collection.Close())

				if built {
					require.EqualValues(t, 1, c.closes.Load())
				} else {
					require.Zero(t, c.closes.Load())
				}

				handler, err := view.NewHandler(time.Minute, logger, nil)
				require.NoError(t, err)

				registry := prometheus.NewRegistry()
				registry.MustRegister(handler)

				_, err = registry.Gather()
				require.NoError(t, err)
				require.Zero(t, c.collects.Load())
			})
		}
	}
}
