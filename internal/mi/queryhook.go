// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package mi

import (
	"errors"
	"sync/atomic"

	"golang.org/x/sys/windows"
)

// ErrQueryNotSupported is returned by the queries a [QueryHook] cannot
// replace while one is installed.
var ErrQueryNotSupported = errors.New("query is not supported by the installed query hook")

// QueryHook replaces the queries of every session. Tests install one with
// [SetQueryHook] to record or replay results, see the package mitest.
type QueryHook interface {
	// Query handles one [Session.QueryContext] call. dst is the *[]T that
	// receives the rows. run runs the query against Windows and appends its
	// rows to dst.
	Query(namespace, query string, dst any, run func() error) error
}

//nolint:gochecknoglobals
var queryHook atomic.Pointer[QueryHook]

// SetQueryHook makes [Session.Query] and [Session.QueryContext] of every
// session use hook. The other query functions pass native instances, which a
// hook cannot create, so they fail with [ErrQueryNotSupported] instead of
// reading from the host. The returned function restores the previous hook.
//
// SetQueryHook is meant for tests. It changes the whole process, so tests that
// use it must not run in parallel.
func SetQueryHook(hook QueryHook) func() {
	previous := queryHook.Swap(&hook)

	return func() {
		queryHook.Store(previous)
	}
}

// hookQuery passes a query to the installed hook. It returns false if there
// is none.
func hookQuery(namespaceName Namespace, queryExpression Query, dst any, run func() error) (bool, error) {
	hook := queryHook.Load()
	if hook == nil {
		return false, nil
	}

	return true, (*hook).Query(windows.UTF16PtrToString(namespaceName), windows.UTF16PtrToString(queryExpression), dst, run)
}
