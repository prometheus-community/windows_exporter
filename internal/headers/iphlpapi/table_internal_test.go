// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package iphlpapi

import (
	"encoding/binary"
	"testing"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"github.com/stretchr/testify/require"
)

func TestTableRows(t *testing.T) {
	t.Parallel()

	// A table with room for two rows.
	buf := make([]byte, 4+2*unsafe.Sizeof(MIB_TCPROW_OWNER_PID{}))

	binary.LittleEndian.PutUint32(buf, 2)

	rows, err := tableRows[MIB_TCPROW_OWNER_PID](buf)
	require.NoError(t, err)
	require.Len(t, rows, 2)

	binary.LittleEndian.PutUint32(buf, 3)

	_, err = tableRows[MIB_TCPROW_OWNER_PID](buf)
	require.ErrorIs(t, err, win32.ErrBufferTooSmall)

	// Too short for the number of rows.
	for _, buf := range [][]byte{nil, make([]byte, 3)} {
		_, err = tableRows[MIB_TCPROW_OWNER_PID](buf)
		require.ErrorIs(t, err, win32.ErrBufferTooSmall)
	}
}
