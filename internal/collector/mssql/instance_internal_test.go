// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package mssql

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"
)

// TestInstanceNameWithCustomInstanceID checks that the performance objects are
// looked up by the instance name when setup was given another instance ID.
func TestInstanceNameWithCustomInstanceID(t *testing.T) {
	const path = `Software\windows_exporter_test_mssql`

	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, key.Close())
		require.NoError(t, registry.DeleteKey(registry.CURRENT_USER, path))
	})

	require.NoError(t, key.SetStringValue("PatchLevel", "16.0.1000.6"))
	require.NoError(t, key.SetStringValue("Edition", "Developer Edition"))

	for _, tc := range []struct {
		name       string
		instanceID string
		object     string
	}{
		{name: "PROD", instanceID: "MSSQL16.PROD", object: "MSSQL$PROD:Databases"},
		{name: "PROD", instanceID: "MSSQL16.SQLPROD", object: "MSSQL$PROD:Databases"},
		{name: "MSSQLSERVER", instanceID: "MSSQL16.CUSTOM", object: "SQLServer:Databases"},
	} {
		t.Run(tc.name+" "+tc.instanceID, func(t *testing.T) {
			instance, err := readMssqlInstance(key, tc.name, tc.instanceID)
			require.NoError(t, err)
			require.Equal(t, tc.name, instance.name)
			require.Equal(t, tc.instanceID, instance.instanceID)
			require.Equal(t, serverVersion2022, instance.majorVersion)
			require.Equal(t, tc.object, New(nil).mssqlGetPerfObjectName(instance, "Databases"))
		})
	}
}

// TestReadInstancesSkipsBroken checks that the leftover of a failed uninstall
// does not disable the healthy instances.
func TestReadInstancesSkipsBroken(t *testing.T) {
	t.Parallel()

	read := func(name string) (mssqlInstance, error) {
		if name == "BROKEN" {
			return mssqlInstance{}, registry.ErrNotExist
		}

		return mssqlInstance{name: name}, nil
	}

	var logs bytes.Buffer

	c := New(nil)
	c.logger = slog.New(slog.NewTextHandler(&logs, nil))

	instances, err := c.readInstances([]string{"BROKEN", "PROD"}, read)
	require.NoError(t, err)
	require.Equal(t, []mssqlInstance{{name: "PROD"}}, instances)
	require.Contains(t, logs.String(), "instance BROKEN")

	_, err = c.readInstances([]string{"BROKEN"}, read)
	require.ErrorIs(t, err, registry.ErrNotExist)

	instances, err = c.readInstances(nil, read)
	require.NoError(t, err)
	require.Empty(t, instances)
}
