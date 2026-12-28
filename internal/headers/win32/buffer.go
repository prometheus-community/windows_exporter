// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

package win32

import (
	"errors"
	"fmt"
	"unsafe"
)

// ErrBufferTooSmall reports a native call whose element count does not fit
// into the buffer that was passed to it.
var ErrBufferTooSmall = errors.New("element count exceeds the buffer")

// CheckBuffer returns [ErrBufferTooSmall] if count elements of elementSize
// bytes, starting at offset, do not fit into a buffer of bufferSize bytes.
func CheckBuffer(bufferSize int, offset, elementSize uintptr, count uint32) error {
	// Computed in 64 bits, because the product can overflow uintptr on 32-bit Windows.
	if required := uint64(offset) + uint64(count)*uint64(elementSize); required > uint64(bufferSize) {
		return fmt.Errorf("%w: %d elements of %d bytes at offset %d need %d bytes, the buffer has %d",
			ErrBufferTooSmall, count, elementSize, offset, required, bufferSize)
	}

	return nil
}

// SliceBuffer returns the count elements of type T that a native call wrote to
// the start of buf. The result shares the memory of buf.
//
// Use it instead of [unsafe.Slice] for a count returned by Windows:
// unsafe.Slice does not know the size of the buffer, so a wrong count would
// read past its end.
//
// Keep buf a []byte, not a []T, if T has pointers: Windows writes the strings
// behind the elements, and the garbage collector would read them as pointers.
func SliceBuffer[T any](buf []byte, count uint32) ([]T, error) {
	var element T

	if err := CheckBuffer(len(buf), 0, unsafe.Sizeof(element), count); err != nil {
		return nil, err
	}

	if count == 0 {
		return nil, nil
	}

	return unsafe.Slice((*T)(unsafe.Pointer(unsafe.SliceData(buf))), count), nil
}
