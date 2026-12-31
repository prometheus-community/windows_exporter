// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package pdh

import (
	"errors"

	"github.com/prometheus-community/windows_exporter/internal/types"
)

var (
	ErrNoData                           = NewPdhError(NoData)
	ErrPerformanceCounterNotInitialized = errors.New("performance counter not initialized")
)

// Error represents error returned from Performance Counters API.
type Error struct {
	ErrorCode uint32
	errorText string
}

func (m *Error) Is(err error) bool {
	if err == nil {
		return false
	}

	if e, ok := errors.AsType[*Error](err); ok {
		return m.ErrorCode == e.ErrorCode
	}

	return false
}

func (m *Error) Error() string {
	return m.errorText
}

// RequireData replaces [ErrNoData] with [types.ErrNoDataUnexpected]. Use it for
// objects that have data on every host, so that a scrape without data fails.
// ErrNoData alone counts as success, because many objects can be empty.
func RequireData(err error) error {
	if errors.Is(err, ErrNoData) {
		return types.ErrNoDataUnexpected
	}

	return err
}

func NewPdhError(code uint32) error {
	return &Error{
		ErrorCode: code,
		errorText: FormatError(code),
	}
}
