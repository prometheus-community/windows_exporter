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

func TestSliceBuffer(t *testing.T) {
	t.Parallel()

	// Three uint32 values, the first one used as a header.
	buf := []uint32{2, 10, 20}

	for _, tc := range []struct {
		name   string
		offset uintptr
		count  uint32
		want   []uint32
		err    error
	}{
		{name: "all elements after the header", offset: 4, count: 2, want: []uint32{10, 20}},
		{name: "whole buffer", offset: 0, count: 3, want: []uint32{2, 10, 20}},
		{name: "no elements", offset: 4, count: 0},
		{name: "no elements at the end", offset: 12, count: 0},
		{name: "one element too many", offset: 4, count: 3, err: win32.ErrBufferTooSmall},
		{name: "offset past the end", offset: 16, count: 0, err: win32.ErrBufferTooSmall},
		// 4 * 0x40000000 is 0 in 32 bits.
		{name: "size overflows 32 bits", offset: 0, count: 0x40000000, err: win32.ErrBufferTooSmall},
		{name: "largest count", offset: 0, count: math.MaxUint32, err: win32.ErrBufferTooSmall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := win32.SliceBuffer[uint32](buf, tc.offset, tc.count)
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSliceBufferEmpty(t *testing.T) {
	t.Parallel()

	got, err := win32.SliceBuffer[uint32]([]byte(nil), 0, 0)
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = win32.SliceBuffer[uint32]([]byte(nil), 0, 1)
	require.ErrorIs(t, err, win32.ErrBufferTooSmall)
}

func TestSliceBufferPartialElement(t *testing.T) {
	t.Parallel()

	// Seven bytes hold one uint32, not two.
	buf := make([]byte, 7)

	got, err := win32.SliceBuffer[uint32](buf, 0, 1)
	require.NoError(t, err)
	require.Len(t, got, 1)

	_, err = win32.SliceBuffer[uint32](buf, 0, 2)
	require.ErrorIs(t, err, win32.ErrBufferTooSmall)
}
