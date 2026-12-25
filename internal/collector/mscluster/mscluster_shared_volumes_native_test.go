// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package mscluster

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/headers/clusapi"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"golang.org/x/sys/windows"
)

type partitionFixtureSource struct {
	partitions []clusapi.Partition
	err        error
	started    chan struct{}
	release    chan struct{}
	closeCount int

	states        clusapi.SharedVolumeStates
	statesErr     error
	statesRelease chan struct{}
}

func (s *partitionFixtureSource) DiskPartitions(time.Time) ([]clusapi.Partition, error) {
	if s.started != nil {
		close(s.started)
		<-s.release
	}

	return s.partitions, s.err
}

func (s *partitionFixtureSource) SharedVolumeStates(time.Time) (clusapi.SharedVolumeStates, error) {
	if s.statesRelease != nil {
		<-s.statesRelease
	}

	return s.states, s.statesErr
}

func (s *partitionFixtureSource) Close() error {
	s.closeCount++

	return nil
}

// partitionFixture matches the example output in #2301: 18128 MiB free.
func partitionFixture() clusapi.Partition {
	return clusapi.Partition{
		Resource:    "Cluster Virtual Disk (ClusterPerformanceHistory)",
		DeviceName:  `C:\ClusterStorage\Volume1`,
		VolumeLabel: "ClusterPerformanceHistory   ",
		VolumeGUID:  windows.GUID{Data1: 0xd3dbada3, Data2: 0x448f, Data3: 0x4c4c, Data4: [8]byte{0xbe, 0x4d, 0x12, 0x2b, 0x7f, 0x29, 0x60, 0x07}},
		TotalBytes:  21474836480 + 4096,
		FreeBytes:   19008585728 + 1048575,
	}
}

func gatherSharedVolumes(t *testing.T, partitions []clusapi.Partition, inputErr error) (map[string]*dto.MetricFamily, error) {
	t.Helper()

	c := New(&Config{CollectorsEnabled: []string{subCollectorSharedVolumes}})
	c.buildSharedVolumesDescriptors()

	return gatherPublished(t, func(ch chan<- prometheus.Metric) error {
		c.publishSharedVolumeCapacity(ch, partitions)

		return inputErr
	})
}

func TestSharedVolumesNativeMetricContract(t *testing.T) {
	families, err := gatherSharedVolumes(t, []clusapi.Partition{partitionFixture()}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(families) != 3 {
		t.Fatalf("families = %d", len(families))
	}

	labels := map[string]string{"shared_volume": "ClusterPerformanceHistory", "volume_guid": "d3dbada3-448f-4c4c-be4d-122b7f296007"}

	for name, want := range map[string]float64{"total_bytes": 21474836480, "free_bytes": 1.9008585728e+10} {
		family := families["windows_mscluster_shared_volumes_"+name]
		if family.GetType() != dto.MetricType_GAUGE || len(family.GetMetric()) != 1 {
			t.Fatalf("invalid family %s", name)
		}

		metric := family.GetMetric()[0]
		if metric.GetGauge().GetValue() != want {
			t.Errorf("%s = %v, want %v", name, metric.GetGauge().GetValue(), want)
		}

		if !maps.Equal(metricLabels(metric), labels) {
			t.Errorf("%s labels = %v", name, metricLabels(metric))
		}
	}

	info := families["windows_mscluster_shared_volumes_info"].GetMetric()[0]
	if info.GetGauge().GetValue() != 1 || !maps.Equal(metricLabels(info), map[string]string{"shared_volume": "ClusterPerformanceHistory", "path": `C:\ClusterStorage\Volume1`, "volume_guid": "d3dbada3-448f-4c4c-be4d-122b7f296007"}) {
		t.Fatalf("info = %v", metricLabels(info))
	}
}

func TestSharedVolumesPartialResults(t *testing.T) {
	cause := errors.New("resource failed")
	second := partitionFixture()
	second.VolumeLabel = "CSV02"
	second.VolumeGUID.Data1++

	families, err := gatherSharedVolumes(t, []clusapi.Partition{partitionFixture(), second}, cause)
	if !errors.Is(err, cause) {
		t.Fatalf("lost cause: %v", err)
	}

	for name, family := range families {
		if len(family.GetMetric()) != 2 {
			t.Errorf("%s samples = %d", name, len(family.GetMetric()))
		}
	}
}

func TestSharedVolumesCloseWaitsForCollection(t *testing.T) {
	source := &partitionFixtureSource{partitions: []clusapi.Partition{partitionFixture()}, started: make(chan struct{}), release: make(chan struct{})}
	c := New(&Config{CollectorsEnabled: []string{subCollectorSharedVolumes}})
	c.sharedVolumesSource = source
	c.buildSharedVolumesDescriptors()

	collectDone := make(chan error, 1)
	go func() { collectDone <- c.Collect(make(chan prometheus.Metric, 100), time.Second) }()

	<-source.started

	closeDone := make(chan error, 1)
	go func() { closeDone <- c.Close() }()

	select {
	case err := <-closeDone:
		t.Fatalf("closed during collection: %v", err)
	case <-time.After(10 * time.Millisecond):
	}

	close(source.release)

	if err := <-collectDone; err != nil {
		t.Fatal(err)
	}

	if err := <-closeDone; err != nil {
		t.Fatal(err)
	}

	if err := c.Close(); err != nil || source.closeCount != 1 {
		t.Fatalf("close count = %d, err = %v", source.closeCount, err)
	}
}

func TestSharedVolumesRepeatedBuildClosesOldSource(t *testing.T) {
	source := &partitionFixtureSource{}
	c := New(&Config{CollectorsEnabled: []string{"unsupported"}})
	c.sharedVolumesSource = source

	if err := c.Build(slog.Default(), nil); err == nil {
		t.Fatal("accepted unsupported collector")
	}

	if source.closeCount != 1 || c.sharedVolumesSource != nil {
		t.Fatal("old shared volumes source leaked")
	}
}

func BenchmarkSharedVolumesPublication(b *testing.B) {
	c := New(&Config{CollectorsEnabled: []string{subCollectorSharedVolumes}})
	c.buildSharedVolumesDescriptors()

	partitions := []clusapi.Partition{partitionFixture()}
	ch := make(chan prometheus.Metric, 3)

	b.ReportAllocs()

	for b.Loop() {
		c.publishSharedVolumeCapacity(ch, partitions)

		for range 3 {
			<-ch
		}
	}
}

func TestSharedVolumesStateMetrics(t *testing.T) {
	c := New(&Config{CollectorsEnabled: []string{subCollectorSharedVolumes}})
	c.buildSharedVolumesDescriptors()

	partition := partitionFixture()
	volumeName := `\\?\Volume{D3DBADA3-448F-4C4C-BE4D-122B7F296007}\`
	partitions := []clusapi.Partition{partition}
	states := clusapi.SharedVolumeStates{
		States: []clusapi.SharedVolumeState{
			{Resource: partition.Resource, VolumeName: volumeName, NodeName: "NODE1", State: clusapi.SharedVolumeStateActive, HasReasons: true},
			{Resource: partition.Resource, VolumeName: volumeName, NodeName: "NODE2", State: clusapi.SharedVolumeStateActiveRedirected, HasReasons: true, RedirectedIOReason: 0x20 | 0x40},
			{Resource: partition.Resource, VolumeName: "Volume1", NodeName: "NODE3", State: 9},
		},
	}

	families, err := gatherPublished(t, func(ch chan<- prometheus.Metric) error {
		c.publishSharedVolumeCapacity(ch, partitions)
		c.publishSharedVolumeStates(ch, partitions, states)

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	values := map[string]float64{}

	for _, name := range []string{"state", "redirected_io_reason", "block_redirected_io_reason"} {
		family := families["windows_mscluster_shared_volumes_"+name]
		if family.GetType() != dto.MetricType_GAUGE {
			t.Fatalf("%s type = %v", name, family.GetType())
		}

		for _, metric := range family.GetMetric() {
			labels := metricLabels(metric)
			if labels["shared_volume"] != "ClusterPerformanceHistory" || labels["volume_guid"] != "d3dbada3-448f-4c4c-be4d-122b7f296007" {
				t.Errorf("%s labels = %v", name, labels)
			}

			values[name+"/"+labels["node"]+"/"+labels["state"]+labels["reason"]] = metric.GetGauge().GetValue()
		}
	}

	for key, want := range map[string]float64{
		"state/NODE1/direct":                                    1,
		"state/NODE1/file_system_redirected":                    0,
		"state/NODE2/file_system_redirected":                    1,
		"state/NODE2/direct":                                    0,
		"state/NODE3/unknown":                                   1,
		"state/NODE3/direct":                                    0,
		"redirected_io_reason/NODE2/refs":                       1,
		"redirected_io_reason/NODE2/other":                      1,
		"redirected_io_reason/NODE1/refs":                       0,
		"block_redirected_io_reason/NODE2/no_disk_connectivity": 0,
	} {
		got, ok := values[key]
		if !ok || got != want {
			t.Errorf("%s = %v (present %v), want %v", key, got, ok, want)
		}
	}

	// NODE3 has no reasons, so it must not claim "no reason".
	for key := range values {
		if strings.Contains(key, "reason/NODE3/") {
			t.Errorf("published %s without reasons", key)
		}
	}

	if _, ok := values["redirected_io_reason/NODE1/other"]; ok {
		t.Error("published other without unknown bits")
	}
}

func TestSharedVolumesStatesAccessDenied(t *testing.T) {
	c := New(&Config{CollectorsEnabled: []string{subCollectorSharedVolumes}})
	c.buildSharedVolumesDescriptors()

	var logged strings.Builder

	c.sharedVolumesLogger = slog.New(slog.NewTextHandler(&logged, nil))

	partitions := []clusapi.Partition{partitionFixture()}
	states := clusapi.SharedVolumeStates{AccessDenied: true}

	for range 2 {
		families, err := gatherPublished(t, func(ch chan<- prometheus.Metric) error {
			c.publishSharedVolumeCapacity(ch, partitions)
			c.publishSharedVolumeStates(ch, partitions, states)

			return nil
		})
		if err != nil {
			t.Fatalf("a denied state query must not fail the scrape: %v", err)
		}

		if _, ok := families["windows_mscluster_shared_volumes_total_bytes"]; !ok {
			t.Error("size metrics are missing")
		}

		if _, ok := families["windows_mscluster_shared_volumes_state"]; ok {
			t.Error("state metrics are published without a state")
		}
	}

	if got := strings.Count(logged.String(), "Grant-ClusterAccess"); got != 1 {
		t.Errorf("warning logged %d times, want once:\n%s", got, logged.String())
	}
}

func TestSharedVolumesStateFailureKeepsCapacity(t *testing.T) {
	cause := errors.New("state query failed")
	source := &partitionFixtureSource{partitions: []clusapi.Partition{partitionFixture()}, statesErr: cause}
	c := New(&Config{CollectorsEnabled: []string{subCollectorSharedVolumes}})
	c.sharedVolumesSource = source
	c.buildSharedVolumesDescriptors()

	families, err := gatherPublished(t, func(ch chan<- prometheus.Metric) error {
		return c.collectSharedVolumes(ch, time.Minute)
	})
	if !errors.Is(err, cause) {
		t.Fatalf("lost cause: %v", err)
	}

	for _, name := range []string{"info", "total_bytes", "free_bytes"} {
		if _, ok := families["windows_mscluster_shared_volumes_"+name]; !ok {
			t.Errorf("%s is missing after a failed state query", name)
		}
	}
}

func TestSharedVolumesStateTimeoutKeepsCapacity(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	source := &partitionFixtureSource{partitions: []clusapi.Partition{partitionFixture()}, statesRelease: release}
	c := New(&Config{CollectorsEnabled: []string{subCollectorSharedVolumes}})
	c.sharedVolumesSource = source
	c.buildSharedVolumesDescriptors()

	families, err := gatherPublished(t, func(ch chan<- prometheus.Metric) error {
		return c.collectSharedVolumes(ch, 200*time.Millisecond)
	})
	if err == nil {
		t.Fatal("a hanging state query must be reported")
	}

	if _, ok := families["windows_mscluster_shared_volumes_total_bytes"]; !ok {
		t.Error("total_bytes is missing after a hanging state query")
	}
}

// The scrape stops forwarding metrics at its deadline, before the state query
// times out, so capacity has to be sent while the state query still runs.
func TestSharedVolumesCapacityPrecedesStateQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		releaseStates := sync.OnceFunc(func() { close(release) })

		defer releaseStates()

		source := &partitionFixtureSource{
			partitions:    []clusapi.Partition{partitionFixture()},
			states:        clusapi.SharedVolumeStates{States: []clusapi.SharedVolumeState{{NodeName: "NODE1", State: clusapi.SharedVolumeStateActive}}},
			statesRelease: release,
		}
		c := New(&Config{CollectorsEnabled: []string{subCollectorSharedVolumes}})
		c.sharedVolumesSource = source
		c.buildSharedVolumesDescriptors()

		ch := make(chan prometheus.Metric, 100)
		done := make(chan error, 1)

		go func() { done <- c.collectSharedVolumes(ch, time.Second) }()

		// Waits until the state query blocks. The clock stands still until then, so
		// nothing has timed out yet.
		synctest.Wait()

		if len(ch) != 3 {
			t.Fatalf("%d metrics published before the state query returned, want 3", len(ch))
		}

		for _, name := range []string{"info", "total_bytes", "free_bytes"} {
			metric := <-ch
			if want := "windows_mscluster_shared_volumes_" + name; !strings.Contains(metric.Desc().String(), `"`+want+`"`) {
				t.Fatalf("got %s, want %s", metric.Desc(), want)
			}
		}

		if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a hanging state query must be reported as timeout: %v", err)
		}

		// The late result of the state query must not be published.
		releaseStates()
		synctest.Wait()

		if len(ch) != 0 {
			t.Fatalf("%d metrics published after the timeout", len(ch))
		}
	})
}
