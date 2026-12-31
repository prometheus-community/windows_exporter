// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows && (amd64 || arm64)

package ole

import (
	"reflect"
	"strconv"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Hook replaces the calls of COM interfaces, see the package oletest. The
// objects that a hook returns are its own: they have no vtable, so a call that
// misses the hook fails with [ErrNilObject] instead of reading Windows.
//
// The run functions make the native call. Their argument is the native
// interface that the called object stands for.
type Hook interface {
	// Create handles [Create]. typeName is the Go type of the interface.
	Create(class, typeName string, run func() (*Object, error)) (*Object, error)
	// Object handles a call that returns an interface. arg is the input of the
	// call, or "" if it has none.
	Object(o *Object, slot uintptr, arg, typeName string, run func(native *Object) (*Object, error)) (*Object, error)
	// Value handles a call that returns a value or only an error. dst points to
	// the value that run stores, or is nil. The value survives a round trip
	// through JSON.
	Value(o *Object, slot uintptr, arg string, dst any, run func(native *Object) error) error
	// Release handles [Object.Release].
	Release(o *Object, run func(native *Object))
}

//nolint:gochecknoglobals
var currentHook atomic.Pointer[Hook]

// SetHook installs hook for the whole process. The returned function restores
// the previous hook. It is meant for tests, which must not run in parallel
// then.
func SetHook(hook Hook) func() {
	previous := currentHook.Swap(&hook)

	return func() {
		currentHook.Store(previous)
	}
}

// hook returns the installed hook if o is one of its objects. A native object
// that was created before the hook, e.g. by a worker that outlived its test,
// has a vtable and keeps making native calls.
func (o *Object) hook() *Hook {
	hook := currentHook.Load()
	if hook == nil || o == nil || o.VTable != nil {
		return nil
	}

	return hook
}

// hookValue passes a call that returns a T to hook.
//
//nolint:ireturn // T is the result type of run.
func hookValue[T any](hook Hook, o *Object, slot uintptr, arg string, run func(native *Object) (T, error)) (T, error) {
	var value T

	err := hook.Value(o, slot, arg, &value, func(native *Object) error {
		var err error

		value, err = run(native)

		return err
	})

	return value, err
}

// hookObject passes a call that returns an interface to hook.
func hookObject[T nativeObject](hook Hook, o *Object, slot uintptr, arg string, run func(native *Object) (*T, error)) (*T, error) {
	object, err := hook.Object(o, slot, arg, reflect.TypeFor[T]().String(), func(native *Object) (*Object, error) {
		value, err := run(native)

		return (*Object)(unsafe.Pointer(value)), err
	})

	return (*T)(unsafe.Pointer(object)), err
}

func hookCreate[T nativeObject](hook Hook, class, iid windows.GUID) (*T, error) {
	object, err := hook.Create(class.String(), reflect.TypeFor[T]().String(), func() (*Object, error) {
		value, err := create[T](class, iid)

		return (*Object)(unsafe.Pointer(value)), err
	})

	return (*T)(unsafe.Pointer(object)), err
}

// scalarArg formats a native scalar argument for a [Hook].
func scalarArg(arg uintptr) string { return strconv.FormatUint(uint64(arg), 10) }
