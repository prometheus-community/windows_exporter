// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package apihook lets tests replace the results of functions that read from
// Windows, see the package apitest.
package apihook

import "sync/atomic"

// Hook replaces the functions that call [Call] or [Do].
type Hook interface {
	// Call handles one call of the function name with arg, see [CallArg]. dst is the *T that
	// receives the result. run calls the function and stores its result in
	// dst, also if it returns an error.
	Call(name, arg string, dst any, run func() error) error
}

//nolint:gochecknoglobals
var current atomic.Pointer[Hook]

// Set installs hook for the whole process. The returned function restores the
// previous hook. It is meant for tests, which must not run in parallel then.
func Set(hook Hook) func() {
	previous := current.Swap(&hook)

	return func() {
		current.Store(previous)
	}
}

// Call returns the result of fn or, while a hook is installed, the one of the
// hook. name identifies the function in a recording, e.g. "dhcpsapi.Load". T
// must survive a round trip through JSON.
//
//nolint:ireturn // T is the result type of fn.
func Call[T any](name string, fn func() (T, error)) (T, error) {
	return CallArg(name, "", fn)
}

// CallArg is [Call] for a function whose result depends on arg, e.g. a path or
// an ID. A replay returns the result recorded for the same arg, in whatever
// order the calls are made.
//
//nolint:ireturn // T is the result type of fn.
func CallArg[T any](name, arg string, fn func() (T, error)) (T, error) {
	hook := current.Load()
	if hook == nil {
		return fn()
	}

	var result T

	err := (*hook).Call(name, arg, &result, func() error {
		var err error

		result, err = fn()

		return err
	})

	return result, err
}

// Do is [Call] for a function that returns only an error.
func Do(name string, fn func() error) error {
	_, err := Call(name, func() (struct{}, error) { return struct{}{}, fn() })

	return err
}
