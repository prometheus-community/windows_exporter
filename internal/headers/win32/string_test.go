// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package win32_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"github.com/stretchr/testify/require"
)

func TestUTF16ToStringUnpairedSurrogate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		input    []uint16
		expected string
	}{
		{name: "empty", input: []uint16{0}, expected: ""},
		{name: "pair", input: []uint16{'a', 0xD83D, 0xDE00, 0}, expected: "a\U0001F600"},
		{name: "high surrogate", input: []uint16{'a', 0xD83D, 'b', 0}, expected: "a\uFFFDb"},
		{name: "low surrogate", input: []uint16{'a', 0xDE00, 0}, expected: "a\uFFFD"},
	} {
		require.Equal(t, tc.expected, win32.UTF16ToString(tc.input), tc.name)
		require.Equal(t, tc.expected, win32.UTF16PtrToString(&tc.input[0]), tc.name)
	}
}
