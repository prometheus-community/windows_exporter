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
	"golang.org/x/sys/windows"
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

func TestReadTable(t *testing.T) {
	t.Parallel()

	const rowSize = uint32(unsafe.Sizeof(MIB_TCPROW_OWNER_PID{}))

	// growingTable returns the query of a table that grows by the given number
	// of rows before each call.
	growingTable := func(rows, growth uint32) func(buf *byte, size *uint32) uintptr {
		return func(buf *byte, size *uint32) uintptr {
			rows += growth
			needed := 4 + rows*rowSize

			if buf == nil || *size < needed {
				*size = needed

				return uintptr(windows.ERROR_INSUFFICIENT_BUFFER)
			}

			binary.LittleEndian.PutUint32(unsafe.Slice(buf, *size), rows)

			return 0
		}
	}

	// Fits into the room of the first read.
	rows, err := readTable[MIB_TCPROW_OWNER_PID](growingTable(100, 50))
	require.NoError(t, err)
	require.Len(t, rows, 200)

	// Needs several reads.
	rows, err = readTable[MIB_TCPROW_OWNER_PID](growingTable(0, 500))
	require.NoError(t, err)
	require.NotEmpty(t, rows)

	_, err = readTable[MIB_TCPROW_OWNER_PID](func(_ *byte, size *uint32) uintptr {
		*size += 100

		return uintptr(windows.ERROR_INSUFFICIENT_BUFFER)
	})
	require.ErrorContains(t, err, "kept growing")

	_, err = readTable[MIB_TCPROW_OWNER_PID](func(*byte, *uint32) uintptr {
		return uintptr(windows.ERROR_NOT_SUPPORTED)
	})
	require.ErrorContains(t, err, "size query failed")
}
