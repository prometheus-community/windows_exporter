// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package osversion

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOSVersionString(t *testing.T) {
	v := OSVersion{
		Version:      809042555,
		MajorVersion: 123,
		MinorVersion: 2,
		Build:        12345,
	}

	require.Equal(t, "the version is: 123.2.12345", fmt.Sprintf("the version is: %s", v))
}

//nolint:paralleltest // replaces the version for the whole process.
func TestReplaceBuild(t *testing.T) {
	original := Get()
	restore := ReplaceBuild(LTSC2019)

	require.Equal(t, uint16(LTSC2019), Build())
	require.Equal(t, original.MajorVersion, Get().MajorVersion)
	require.Equal(t, uint32(LTSC2019), Get().Version>>16)

	restoreNested := ReplaceBuild(LTSC2022)

	require.Equal(t, uint16(LTSC2022), Build())
	restoreNested()
	require.Equal(t, uint16(LTSC2019), Build())
	restore()
	require.Equal(t, original, Get())
}
