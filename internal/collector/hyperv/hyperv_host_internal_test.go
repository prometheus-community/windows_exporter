// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package hyperv

import (
	"fmt"
	"log/slog"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/headers/hcs"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestPublishVMProcessors(t *testing.T) {
	t.Parallel()

	web := hcs.Properties{ID: "11111111-1111-1111-1111-111111111111", Name: "web"}
	db := hcs.Properties{ID: "22222222-2222-2222-2222-222222222222", Name: "db", State: "Running"}
	off := hcs.Properties{ID: "33333333-3333-3333-3333-333333333333", Name: "off", State: "Stopped"}

	total := func(value float64) *float64 { return &value }

	for _, tc := range []struct {
		name    string
		systems []hcs.Properties
		errs    map[string]error
		wantVMs map[string]float64
		// wantTotal is nil if the total must be omitted.
		wantTotal *float64
		wantErr   error
	}{
		{
			name:      "complete",
			systems:   []hcs.Properties{web, db, off},
			wantVMs:   map[string]float64{web.ID: 4, db.ID: 8},
			wantTotal: total(12),
		},
		{
			name:    "one lookup fails",
			systems: []hcs.Properties{web, db},
			errs:    map[string]error{db.ID: windows.ERROR_TIMEOUT},
			wantVMs: map[string]float64{web.ID: 4},
			wantErr: windows.ERROR_TIMEOUT,
		},
		{
			name:    "no processor count",
			systems: []hcs.Properties{web, db},
			errs:    map[string]error{db.ID: errNoProcessorCount},
			wantVMs: map[string]float64{web.ID: 4},
			wantErr: errNoProcessorCount,
		},
		{
			name:    "all lookups fail",
			systems: []hcs.Properties{web, db},
			errs:    map[string]error{web.ID: windows.ERROR_ACCESS_DENIED, db.ID: windows.ERROR_ACCESS_DENIED},
			wantVMs: map[string]float64{},
			wantErr: windows.ERROR_ACCESS_DENIED,
		},
		{
			name:      "VM disappears after the enumeration",
			systems:   []hcs.Properties{web, db},
			errs:      map[string]error{db.ID: hcs.ErrIDNotFound},
			wantVMs:   map[string]float64{web.ID: 4},
			wantTotal: total(4),
		},
		{
			name:      "VM stops during the lookup",
			systems:   []hcs.Properties{web, db},
			errs:      map[string]error{db.ID: hcs.ErrAlreadyStopped},
			wantVMs:   map[string]float64{web.ID: 4},
			wantTotal: total(4),
		},
		{
			name:    "disappeared VM does not hide a failure",
			systems: []hcs.Properties{web, db},
			errs:    map[string]error{web.ID: windows.ERROR_TIMEOUT, db.ID: hcs.ErrIDNotFound},
			wantVMs: map[string]float64{},
			wantErr: windows.ERROR_TIMEOUT,
		},
		{
			name:      "host without VMs",
			wantVMs:   map[string]float64{},
			wantTotal: total(0),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := New(&Config{})
			c.logger = slog.New(slog.DiscardHandler)
			c.buildHostDescriptors()

			ch := make(chan prometheus.Metric, 10)
			err := c.publishVMProcessors(ch, c.labels.Scrape(), tc.systems, func(vmID string) (int, error) {
				if err := tc.errs[vmID]; err != nil {
					return 0, fmt.Errorf("lookup: %w", err)
				}

				return map[string]int{web.ID: 4, db.ID: 8}[vmID], nil
			})

			close(ch)

			if tc.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.wantErr)
			}

			vms := map[string]float64{}

			var gotTotal *float64

			for metric := range ch {
				var m dto.Metric
				require.NoError(t, metric.Write(&m))

				value := m.GetGauge().GetValue()

				if metric.Desc() == c.totalVMProcessorCount {
					gotTotal = &value

					continue
				}

				for _, label := range m.GetLabel() {
					if label.GetName() == "vm_id" {
						vms[label.GetValue()] = value
					}
				}
			}

			require.Equal(t, tc.wantVMs, vms)
			require.Equal(t, tc.wantTotal, gotTotal)
		})
	}
}

func TestParseVMProcessorCount(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		document string
		want     int
		wantErr  error
	}{
		{name: "one node", document: `{"Memory":{"VirtualNodeCount":1,"VirtualNodes":[{"VirtualProcessorCount":4}]}}`, want: 4},
		{name: "two nodes", document: `{"Memory":{"VirtualNodeCount":2,"VirtualNodes":[{"VirtualProcessorCount":4},{"VirtualNodeIndex":1,"VirtualProcessorCount":2}]}}`, want: 6},
		{name: "node without processors", document: `{"Memory":{"VirtualNodes":[{"VirtualProcessorCount":4},{"VirtualNodeIndex":1}]}}`, want: 4},
		{name: "no memory properties", document: `{}`, wantErr: errNoProcessorCount},
		{name: "null memory properties", document: `{"Memory":null}`, wantErr: errNoProcessorCount},
		{name: "no virtual nodes", document: `{"Memory":{}}`, wantErr: errNoProcessorCount},
		{name: "empty virtual nodes", document: `{"Memory":{"VirtualNodeCount":1,"VirtualNodes":[]}}`, wantErr: errNoProcessorCount},
		{name: "zero processors", document: `{"Memory":{"VirtualNodes":[{"VirtualProcessorCount":0}]}}`, wantErr: errNoProcessorCount},
		{name: "negative processors", document: `{"Memory":{"VirtualNodes":[{"VirtualProcessorCount":4},{"VirtualNodeIndex":1,"VirtualProcessorCount":-1}]}}`, wantErr: errNoProcessorCount},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseVMProcessorCount(tc.document)
			require.ErrorIs(t, err, tc.wantErr)
			require.Equal(t, tc.want, got)
		})
	}

	_, err := parseVMProcessorCount(`{`)
	require.Error(t, err)
}
