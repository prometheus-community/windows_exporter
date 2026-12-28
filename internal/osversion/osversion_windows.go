// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package osversion

import (
	"fmt"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/windows"
)

// OSVersion is a wrapper for Windows version information
// https://msdn.microsoft.com/en-us/library/windows/desktop/ms724439(v=vs.85).aspx
type OSVersion struct {
	Version      uint32
	MajorVersion uint8
	MinorVersion uint8
	Build        uint16
}

//nolint:gochecknoglobals
var osv = sync.OnceValue(func() OSVersion {
	v := *windows.RtlGetVersion()

	return OSVersion{
		MajorVersion: uint8(v.MajorVersion),
		MinorVersion: uint8(v.MinorVersion),
		Build:        uint16(v.BuildNumber),
		// Fill version value so that existing clients don't break
		Version: v.BuildNumber<<16 | (v.MinorVersion << 8) | v.MajorVersion,
	}
})

// Get gets the operating system version on Windows.
// The calling application must be manifested to get the correct version information.
func Get() OSVersion {
	if version := replaced.Load(); version != nil {
		return *version
	}

	return osv()
}

//nolint:gochecknoglobals
var replaced atomic.Pointer[OSVersion]

// ReplaceBuild makes [Get] and [Build] report build for the whole process. It
// is meant for tests that replay data of another host. Do not call Windows
// functions whose structures depend on the build meanwhile. The returned
// function restores the previous version.
func ReplaceBuild(build uint16) func() {
	version := osv()
	version.Build = build
	version.Version = uint32(build)<<16 | version.Version&0xffff

	previous := replaced.Swap(&version)

	return func() {
		replaced.Store(previous)
	}
}

// Build gets the build-number on Windows
// The calling application must be manifested to get the correct version information.
func Build() uint16 {
	return Get().Build
}

// String returns the OSVersion formatted as a string. It implements the
// [fmt.Stringer] interface.
func (osv OSVersion) String() string {
	return fmt.Sprintf("%d.%d.%d", osv.MajorVersion, osv.MinorVersion, osv.Build)
}
