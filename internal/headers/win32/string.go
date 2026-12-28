// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package win32

import (
	"strings"

	"golang.org/x/sys/windows"
)

// ValidString replaces invalid UTF-8 in s with U+FFFD.
//
// Windows doesn't check that names and command lines are valid UTF-16. Go
// decodes an unpaired surrogate to bytes that are not valid UTF-8, which
// client_golang rejects as label value. Use the unchanged string to pass a name
// back to Windows, and ValidString for the label.
func ValidString(s string) string {
	return strings.ToValidUTF8(s, "\uFFFD")
}

// UTF16ToString is windows.UTF16ToString with a result that is always valid
// UTF-8, see [ValidString].
func UTF16ToString(s []uint16) string {
	return ValidString(windows.UTF16ToString(s))
}

// UTF16PtrToString is windows.UTF16PtrToString with a result that is always
// valid UTF-8, see [ValidString].
func UTF16PtrToString(p *uint16) string {
	return ValidString(windows.UTF16PtrToString(p))
}
