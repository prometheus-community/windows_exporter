// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package testacl changes the access rights of test files. It is separate from
// testutils, which the internal tests of a collector cannot import.
package testacl

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// DenyAll replaces the DACL of path with an empty, protected one, so it
// can no longer be read. As the owner, the test keeps the right to change the
// DACL, which the cleanup uses to restore access so the directory can be removed.
func DenyAll(t *testing.T, path string) {
	t.Helper()

	original, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)

	originalDACL, _, err := original.DACL()
	require.NoError(t, err)

	denyAll, err := windows.SecurityDescriptorFromString("D:P")
	require.NoError(t, err)

	denyAllDACL, _, err := denyAll.DACL()
	require.NoError(t, err)

	require.NoError(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, denyAllDACL, nil))

	t.Cleanup(func() {
		require.NoError(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, originalDACL, nil))
	})

	if _, err := os.ReadDir(path); err == nil {
		t.Skip("directory is still readable with an empty DACL, e.g. because the backup privilege is enabled")
	}
}
