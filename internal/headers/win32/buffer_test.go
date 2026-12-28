// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

package win32_test

import (
	"math"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"github.com/stretchr/testify/require"
)

func TestCheckBuffer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		offset uintptr
		count  uint32
		err    error
	}{
		{name: "all elements after the header", offset: 4, count: 2},
		{name: "whole buffer", offset: 0, count: 3},
		{name: "no elements at the end", offset: 12, count: 0},
		{name: "one element too many", offset: 4, count: 3, err: win32.ErrBufferTooSmall},
		{name: "offset past the end", offset: 16, count: 0, err: win32.ErrBufferTooSmall},
		// 4 * 0x40000000 is 0 in 32 bits.
		{name: "size overflows 32 bits", offset: 0, count: 0x40000000, err: win32.ErrBufferTooSmall},
		{name: "largest count", offset: 0, count: math.MaxUint32, err: win32.ErrBufferTooSmall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// A buffer of 12 bytes with elements of 4 bytes.
			require.ErrorIs(t, win32.CheckBuffer(12, tc.offset, 4, tc.count), tc.err)
		})
	}
}

func TestSliceBuffer(t *testing.T) {
	t.Parallel()

	// Seven bytes hold three uint16 values, not four.
	buf := []byte{1, 1, 2, 2, 3, 3, 4}

	got, err := win32.SliceBuffer[uint16](buf, 3)
	require.NoError(t, err)
	require.Equal(t, []uint16{0x0101, 0x0202, 0x0303}, got)

	got, err = win32.SliceBuffer[uint16](buf, 0)
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = win32.SliceBuffer[uint16](buf, 4)
	require.ErrorIs(t, err, win32.ErrBufferTooSmall)
}

func TestSliceBufferEmpty(t *testing.T) {
	t.Parallel()

	got, err := win32.SliceBuffer[uint32](nil, 0)
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = win32.SliceBuffer[uint32](nil, 1)
	require.ErrorIs(t, err, win32.ErrBufferTooSmall)
}
