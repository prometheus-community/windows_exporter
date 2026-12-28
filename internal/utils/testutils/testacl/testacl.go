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
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// DisableBackupPrivileges disables SeBackupPrivilege and SeRestorePrivilege. With them, Windows ignores the
// access rights of a directory when it is opened. Administrators hold them, usually disabled, but some shells,
// such as Git Bash, enable them. They stay disabled, because parallel tests share the token of the process.
func DisableBackupPrivileges(t *testing.T) {
	t.Helper()

	var token windows.Token

	require.NoError(t, windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES, &token))

	defer func() {
		require.NoError(t, token.Close())
	}()

	for _, privilege := range []string{"SeBackupPrivilege", "SeRestorePrivilege"} {
		name, err := windows.UTF16PtrFromString(privilege)
		require.NoError(t, err)

		// Without SE_PRIVILEGE_ENABLED in Attributes, the privilege is disabled.
		privileges := windows.Tokenprivileges{PrivilegeCount: 1}

		require.NoError(t, windows.LookupPrivilegeValue(nil, name, &privileges.Privileges[0].Luid))
		// This also succeeds if the token doesn't hold the privilege.
		require.NoError(t, windows.AdjustTokenPrivileges(token, false, &privileges, uint32(unsafe.Sizeof(privileges)), nil, nil))
	}
}

// DenyAll replaces the DACL of path with an empty, protected one, so it
// can no longer be read. As the owner, the test keeps the right to change the
// DACL, which the cleanup uses to restore access so the directory can be removed.
func DenyAll(t *testing.T, path string) {
	t.Helper()

	DisableBackupPrivileges(t)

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

	_, err = os.ReadDir(path)
	require.ErrorIs(t, err, os.ErrPermission)
}
