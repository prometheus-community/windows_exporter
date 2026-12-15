// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package clusapi

import (
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	fakeReadClusterHandle = 0x10
	fakeFullClusterHandle = 0x20
)

// fakeStateAPI answers the CSV state query by the cluster handle the resource
// was opened through: the read-only exporter handle or a fallback handle.
type fakeStateAPI struct {
	// result per cluster handle; a missing entry answers ERROR_ACCESS_DENIED.
	data map[uintptr][]byte
	errs map[uintptr]error

	openClusterErr  error
	clusterOpens    int
	clusterCloses   int
	resourceOpens   []uintptr
	resourceCloses  int
	lastAccess      uint32
	lastClusterOpen uint32
}

func (f *fakeStateAPI) api() *nativeAPI {
	return &nativeAPI{
		openClusterAccess: func(access uint32) (uintptr, error) {
			f.clusterOpens++
			f.lastClusterOpen = access

			if f.openClusterErr != nil {
				return 0, f.openClusterErr
			}

			return fakeFullClusterHandle, nil
		},
		closeCluster: func(uintptr) error {
			f.clusterCloses++

			return nil
		},
		openResourceAccess: func(cluster uintptr, _ objectName, access uint32) (uintptr, error) {
			f.resourceOpens = append(f.resourceOpens, cluster)
			f.lastAccess = access

			// The resource handle carries the cluster handle it came from.
			return cluster + 1, nil
		},
		closeResource: func(uintptr) error {
			f.resourceCloses++

			return nil
		},
		resourceControl: func(resource uintptr, code uint32, _ *controlScratch, _ time.Time) ([]byte, error) {
			if code != resourceStorageGetSharedVolumeStates {
				return nil, windows.ERROR_INVALID_FUNCTION
			}

			cluster := resource - 1
			if err, ok := f.errs[cluster]; ok {
				return nil, err
			}

			if data, ok := f.data[cluster]; ok {
				return data, nil
			}

			return nil, windows.ERROR_ACCESS_DENIED
		},
	}
}

func testStateCluster(f *fakeStateAPI) *Cluster {
	return &Cluster{api: f.api(), handle: fakeReadClusterHandle}
}

func testObjectName(t *testing.T, name string) objectName {
	t.Helper()

	units, err := windows.UTF16FromString(name)
	if err != nil {
		t.Fatal(err)
	}

	return objectName{units: units, name: name}
}

func testCSVPartitions() []Partition {
	return []Partition{{DeviceName: `\\?\Volume{d7b9b956-716f-457f-af57-56d0bf65daac}\`}}
}

func TestResourceStatesDirect(t *testing.T) {
	f := &fakeStateAPI{data: map[uintptr][]byte{
		fakeReadClusterHandle: testSharedVolumeValueList(testSharedVolumeState(sharedVolumeStateInfoExAlign, "NODE1", SharedVolumeStateActive, 0, 0)),
	}}

	states, err := testStateCluster(f).resourceStates(testObjectName(t, "CSV01"), testCSVPartitions(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	if len(states) != 1 || states[0].NodeName != "NODE1" || states[0].Resource != "CSV01" {
		t.Fatalf("states = %+v", states)
	}

	if f.lastAccess != maximumAllowed {
		t.Errorf("resource opened with access %#x, want MAXIMUM_ALLOWED", f.lastAccess)
	}

	if f.clusterOpens != 0 {
		t.Errorf("opened %d fallback cluster handles without need", f.clusterOpens)
	}

	if f.resourceCloses != len(f.resourceOpens) {
		t.Errorf("closed %d of %d resource handles", f.resourceCloses, len(f.resourceOpens))
	}
}

func TestResourceStatesFallbackClusterHandle(t *testing.T) {
	f := &fakeStateAPI{data: map[uintptr][]byte{
		fakeFullClusterHandle: testSharedVolumeValueList(testSharedVolumeState(sharedVolumeStateInfoExAlign, "NODE2", SharedVolumeStateActiveRedirected, 0x20, 0)),
	}}

	states, err := testStateCluster(f).resourceStates(testObjectName(t, "CSV01"), testCSVPartitions(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	if len(states) != 1 || states[0].RedirectedIOReason != 0x20 {
		t.Fatalf("states = %+v", states)
	}

	if f.clusterOpens != 1 || f.lastClusterOpen != maximumAllowed || f.clusterCloses != 1 {
		t.Errorf("fallback cluster handle: opens %d with %#x, closes %d", f.clusterOpens, f.lastClusterOpen, f.clusterCloses)
	}

	if len(f.resourceOpens) != 2 || f.resourceOpens[0] != fakeReadClusterHandle || f.resourceOpens[1] != fakeFullClusterHandle {
		t.Errorf("resource opened through %v, want the read handle, then the fallback", f.resourceOpens)
	}
}

func TestResourceStatesAccessDenied(t *testing.T) {
	for name, f := range map[string]*fakeStateAPI{
		"both handles denied":   {},
		"fallback open denied":  {openClusterErr: windows.ERROR_ACCESS_DENIED},
		"fallback open failing": {openClusterErr: windows.ERROR_CLUSTER_NODE_DOWN},
	} {
		t.Run(name, func(t *testing.T) {
			states, err := testStateCluster(f).resourceStates(testObjectName(t, "CSV01"), testCSVPartitions(), time.Time{})
			if !errors.Is(err, errStatesAccessDenied) {
				t.Fatalf("err = %v, want errStatesAccessDenied", err)
			}

			if states != nil {
				t.Errorf("states = %+v", states)
			}
		})
	}
}

func TestResourceStatesNoSharedVolume(t *testing.T) {
	for _, code := range []windows.Errno{windows.ERROR_INVALID_FUNCTION, windows.ERROR_NOT_SUPPORTED} {
		f := &fakeStateAPI{errs: map[uintptr]error{fakeReadClusterHandle: code}}

		states, err := testStateCluster(f).resourceStates(testObjectName(t, "ClusterPerformanceHistory"), testCSVPartitions(), time.Time{})
		if err != nil || states != nil {
			t.Errorf("%v: states = %+v, err = %v; want a skipped disk", code, states, err)
		}
	}
}

func TestResourceStatesOtherError(t *testing.T) {
	f := &fakeStateAPI{errs: map[uintptr]error{fakeReadClusterHandle: windows.ERROR_GEN_FAILURE}}
	cluster := testStateCluster(f)

	if _, err := cluster.resourceStates(testObjectName(t, "CSV01"), testCSVPartitions(), time.Time{}); !errors.Is(err, windows.ERROR_GEN_FAILURE) {
		t.Errorf("CSV: err = %v, want ERROR_GEN_FAILURE", err)
	}

	// A disk with a drive letter is no CSV, so its failure is not reported.
	if _, err := cluster.resourceStates(testObjectName(t, "Witness"), []Partition{{DeviceName: `Q:`}}, time.Time{}); err != nil {
		t.Errorf("witness: err = %v, want nil", err)
	}
}

func TestResourceStatesDeadline(t *testing.T) {
	f := &fakeStateAPI{}

	_, err := testStateCluster(f).resourceStates(testObjectName(t, "CSV01"), testCSVPartitions(), time.Now().Add(-time.Second))
	if err == nil {
		t.Fatal("expected a deadline error")
	}

	if len(f.resourceOpens) != 0 || f.clusterOpens != 0 {
		t.Errorf("opened handles after the deadline: resources %v, clusters %d", f.resourceOpens, f.clusterOpens)
	}
}
