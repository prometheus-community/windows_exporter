// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package os

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRegistryKeyExists(t *testing.T) {
	t.Parallel()

	exists, err := registryKeyExists(`SOFTWARE\Microsoft`)
	require.NoError(t, err)
	require.True(t, exists)

	exists, err = registryKeyExists(`SOFTWARE\Microsoft\windows_exporter\does not exist`)
	require.NoError(t, err)
	require.False(t, exists)
}
