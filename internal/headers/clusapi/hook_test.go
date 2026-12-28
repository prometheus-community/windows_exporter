// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package clusapi

import (
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/headers/apihook"
	"github.com/stretchr/testify/require"
)

// nameHook collects the names of the calls and runs none of them.
type nameHook struct {
	names []string
}

func (h *nameHook) Call(name, _ string, _ any, _ func() error) error {
	h.names = append(h.names, name)

	return nil
}

// errorOf returns read without its value.
func errorOf[T any](read func(deadline time.Time) (T, error)) func(time.Time) error {
	return func(deadline time.Time) error {
		_, err := read(deadline)

		return err
	}
}

// TestHooks checks that every function that collectors call can be recorded.
//
//nolint:paralleltest // apihook.Set changes the whole process.
func TestHooks(t *testing.T) {
	hook := &nameHook{}
	t.Cleanup(apihook.Set(hook))

	cluster, err := Open()
	require.NoError(t, err)

	for _, call := range []func(time.Time) error{
		errorOf(cluster.Properties),
		errorOf(cluster.Networks),
		errorOf(cluster.Nodes),
		errorOf(cluster.NodeNames),
		errorOf(cluster.Groups),
		errorOf(cluster.Resources),
		errorOf(cluster.DiskPartitions),
		errorOf(cluster.SharedVolumeStates),
	} {
		require.NoError(t, call(time.Time{}))
	}

	require.NoError(t, cluster.Close())
	require.Equal(t, []string{
		"clusapi.Open", "clusapi.Properties", "clusapi.Networks", "clusapi.Nodes", "clusapi.NodeNames",
		"clusapi.Groups", "clusapi.Resources", "clusapi.DiskPartitions", "clusapi.SharedVolumeStates",
	}, hook.names)
}
